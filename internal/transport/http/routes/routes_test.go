package routes

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol"
	"github.com/uyo8os/aws-panel/internal/auth"
	"github.com/uyo8os/aws-panel/internal/auth/token"
	"github.com/uyo8os/aws-panel/internal/config"
	dc "github.com/uyo8os/aws-panel/internal/module/dashboard/contract"
	"github.com/uyo8os/aws-panel/internal/module/identity"
	identitycontract "github.com/uyo8os/aws-panel/internal/module/identity/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail"
	lightsailcontract "github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	operationscontract "github.com/uyo8os/aws-panel/internal/module/operations/contract"
	"github.com/uyo8os/aws-panel/internal/module/platform/contract"
	"github.com/uyo8os/aws-panel/internal/transport/http/security"
	"github.com/uyo8os/aws-panel/web"
)

type dashboardStub struct{ err error }

func (d dashboardStub) Read(context.Context, int64, dc.Query) (dc.Overview, error) {
	return dc.Overview{}, d.err
}
func (dashboardStub) Refresh(context.Context, int64, dc.RefreshRequest, auth.RequestMeta) (dc.Refresh, error) {
	return dc.Refresh{}, dc.ErrNoConnection
}

type platformStub struct{ fail bool }

func (s *platformStub) LoadRuntime(context.Context) (contract.Runtime, error) {
	return contract.Runtime{Name: "AWS Panel"}, nil
}
func (s *platformStub) RecordHeartbeat(context.Context) error { return nil }
func (s *platformStub) ListAudit(context.Context, int64) (*contract.AuditList, error) {
	return &contract.AuditList{}, nil
}
func (s *platformStub) Status(context.Context) (*contract.SystemStatus, error) {
	if s.fail {
		return nil, errors.New("secret-marker must never reach a response")
	}
	return &contract.SystemStatus{Name: "AWS Panel", Timezone: "Asia/Shanghai", ServerTime: time.Now()}, nil
}

type identityStub struct {
	identity.Service
	raw, role string
}

type lightsailLifecycleStub struct {
	lightsail.Service
	preview    lightsailcontract.LifecyclePreview
	prepared   lightsailcontract.LifecycleRequest
	submission string
}

func (s *lightsailLifecycleStub) PrepareLifecycle(_ context.Context, _ int64, req lightsailcontract.LifecycleRequest) (lightsailcontract.LifecyclePreview, error) {
	s.prepared = req
	return s.preview, nil
}

func (s *lightsailLifecycleStub) LifecyclePlan(context.Context, int64, string) (lightsailcontract.LifecyclePreview, error) {
	return s.preview, nil
}

func (s *lightsailLifecycleStub) SubmitLifecycle(_ context.Context, _ int64, _, key string, _ auth.RequestMeta) (operationscontract.Job, error) {
	s.submission = key
	return operationscontract.Job{ID: "test-job"}, nil
}

func (s *identityStub) Authenticate(_ context.Context, raw string) (identitycontract.Session, error) {
	if raw != s.raw {
		return identitycontract.Session{}, identitycontract.ErrUnauthenticated
	}
	return identitycontract.Session{Member: identitycontract.Member{ID: 1, Username: "testadmin", DisplayName: "测试成员", Role: s.role, Active: true}, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (s *identityStub) Login(ctx context.Context, _ identitycontract.LoginRequest, _ auth.RequestMeta) (identitycontract.LoginGrant, error) {
	session, err := s.Authenticate(ctx, s.raw)
	return identitycontract.LoginGrant{Token: s.raw, Session: session}, err
}

func testDependencies(t *testing.T, fail bool) (Dependencies, *identityStub) {
	t.Helper()
	renderer, err := web.NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Auth.PublicURL = "http://127.0.0.1:" + config.DefaultHTTPPort
	policy, err := security.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := token.New()
	authenticator := &identityStub{raw: raw, role: identitycontract.RoleAdmin}
	return Dependencies{Dashboard: dashboardStub{}, Platform: &platformStub{fail: fail}, Identity: authenticator, Policy: policy, Renderer: renderer, Ready: func(context.Context) bool { return !fail }}, authenticator
}

func TestLoginThroughPublicIPv4(t *testing.T) {
	deps, _ := testDependencies(t, false)
	policy, err := security.New(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	deps.Policy = policy
	h := server.New()
	Register(h, deps)
	const origin = "http://203.0.113.25:2087"
	csrf := ut.PerformRequest(h.Engine, "GET", origin+"/api/v1/auth/csrf", nil)
	var result struct {
		Data struct {
			Token string `json:"csrf_token"`
		} `json:"data"`
	}
	if csrf.Code != 200 || json.Unmarshal(csrf.Body.Bytes(), &result) != nil || result.Data.Token == "" {
		t.Fatalf("pre-login CSRF request failed: %d", csrf.Code)
	}
	var cookie protocol.Cookie
	cookie.SetKey(policy.LoginCookie)
	if !csrf.Header().Cookie(&cookie) {
		t.Fatal("pre-login cookie missing")
	}
	const payload = `{"username":"testadmin","password":"test-password"}`
	login := ut.PerformRequest(h.Engine, "POST", origin+"/api/v1/auth/login", &ut.Body{Body: strings.NewReader(payload), Len: len(payload)},
		ut.Header{Key: "Content-Type", Value: "application/json"}, ut.Header{Key: "Origin", Value: origin},
		ut.Header{Key: "Cookie", Value: policy.LoginCookie + "=" + string(cookie.Value())}, ut.Header{Key: "X-CSRF-Token", Value: result.Data.Token})
	cookie.Reset()
	cookie.SetKey(policy.SessionCookie)
	if login.Code != 200 || !login.Header().Cookie(&cookie) {
		t.Fatalf("login failed: %d", login.Code)
	}
	session := ut.PerformRequest(h.Engine, "GET", origin+"/api/v1/auth/session", nil,
		ut.Header{Key: "Cookie", Value: policy.SessionCookie + "=" + string(cookie.Value())})
	if session.Code != 200 {
		t.Fatalf("session request failed: %d", session.Code)
	}
}
func authenticatedHeaders(deps Dependencies, stub *identityStub) []ut.Header {
	return []ut.Header{
		{Key: "Cookie", Value: deps.Policy.SessionCookie + "=" + stub.raw},
		{Key: "Origin", Value: deps.Policy.Origin},
		{Key: "X-CSRF-Token", Value: token.CSRF(stub.raw, "session")},
	}
}

func TestAPIRoutesMatchSwagger(t *testing.T) {
	deps, _ := testDependencies(t, false)
	h := server.New()
	Register(h, deps)
	var specification struct {
		BasePath string                                `json:"basePath"`
		Paths    map[string]map[string]json.RawMessage `json:"paths"`
	}
	body, err := os.ReadFile("../../../../api/generated/swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &specification); err != nil {
		t.Fatal(err)
	}
	actual := make(map[string]bool)
	for _, route := range h.Routes() {
		if strings.HasPrefix(route.Path, "/api/") {
			parts := strings.Split(route.Path, "/")
			for i, part := range parts {
				if strings.HasPrefix(part, ":") {
					parts[i] = "{" + part[1:] + "}"
				}
			}
			actual[route.Method+" "+strings.Join(parts, "/")] = true
		}
	}
	for path, methods := range specification.Paths {
		for method := range methods {
			key := strings.ToUpper(method) + " " + specification.BasePath + path
			if !actual[key] {
				t.Errorf("documented route is missing: %s", key)
			}
			delete(actual, key)
		}
	}
	for key := range actual {
		t.Errorf("API route lacks a contract: %s", key)
	}
}

func TestFailureResponsesAndReadiness(t *testing.T) {
	deps, stub := testDependencies(t, true)
	h := server.New()
	Register(h, deps)
	for _, path := range []string{"/api/v1/system", "/partials/system-status", "/health/ready"} {
		response := ut.PerformRequest(h.Engine, "GET", deps.Policy.Origin+path, nil, authenticatedHeaders(deps, stub)...)
		if response.Code != 503 {
			t.Errorf("%s: got status %d", path, response.Code)
		}
		if strings.Contains(response.Body.String(), "secret-marker") {
			t.Fatal("internal error leaked")
		}
	}
	if response := ut.PerformRequest(h.Engine, "GET", "/health/live", nil); response.Code != 200 {
		t.Fatal("liveness depends on dependencies")
	}
}

func TestPrivateAPIRoutesRequireAuthentication(t *testing.T) {
	deps, _ := testDependencies(t, false)
	h := server.New()
	Register(h, deps)
	for _, route := range h.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") || route.Path == "/api/v1/auth/csrf" || route.Path == "/api/v1/auth/login" {
			continue
		}
		path := strings.ReplaceAll(route.Path, ":id", "1")
		response := ut.PerformRequest(h.Engine, route.Method, deps.Policy.Origin+path, nil, ut.Header{Key: "HX-Request", Value: "true"}, ut.Header{Key: "X-Role", Value: "admin"})
		if response.Code != 401 {
			t.Errorf("%s %s bypassed session gate: %d", route.Method, path, response.Code)
		}
		if response.Header().Get("HX-Redirect") != "/login" {
			t.Error("expired htmx session must redirect the whole page")
		}
	}
}
func TestViewerCannotManageMembersOrReadAudit(t *testing.T) {
	deps, stub := testDependencies(t, false)
	stub.role = identitycontract.RoleViewer
	h := server.New()
	Register(h, deps)
	for _, route := range []struct{ method, path string }{{"GET", "/api/v1/members"}, {"POST", "/api/v1/members"}, {"PATCH", "/api/v1/members/1"}, {"GET", "/api/v1/audit"}} {
		response := ut.PerformRequest(h.Engine, route.method, deps.Policy.Origin+route.path, nil, authenticatedHeaders(deps, stub)...)
		if response.Code != 403 {
			t.Errorf("%s: viewer permission was not denied: %d", route.path, response.Code)
		}
	}
	response := ut.PerformRequest(h.Engine, "GET", deps.Policy.Origin+"/", nil, authenticatedHeaders(deps, stub)...)
	if response.Code != 200 || strings.Contains(response.Body.String(), `href="/members"`) {
		t.Fatal("viewer dashboard must omit member administration")
	}
}

func TestLightsailLifecyclePreviewAndSubmission(t *testing.T) {
	deps, identity := testDependencies(t, false)
	target := lightsailcontract.LifecycleRequest{ConnectionID: "test-connection", Region: "ap-northeast-1", Name: "Debian-1", ARN: "arn:aws:lightsail:ap-northeast-1:123456789012:Instance/example", Action: lightsailcontract.TerminateInstance}
	service := &lightsailLifecycleStub{preview: lightsailcontract.LifecyclePreview{ID: "test-plan", Target: target, AWSAccountID: "123456789012", State: "running", ExpiresAt: time.Now().Add(time.Minute), CanSubmit: true}}
	deps.Lightsail = service
	h := server.New()
	Register(h, deps)
	const plansPath = "/lightsail/instance-plans"
	query := url.Values{"connection_id": {target.ConnectionID}, "region": {target.Region}, "instance_name": {target.Name}, "instance_arn": {target.ARN}, "action": {string(target.Action)}}
	prepareURL := deps.Policy.Origin + plansPath + "?" + query.Encode()
	withoutCSRF := ut.PerformRequest(h.Engine, "POST", prepareURL, nil, ut.Header{Key: "Cookie", Value: deps.Policy.SessionCookie + "=" + identity.raw})
	if withoutCSRF.Code != 403 || service.prepared.Name != "" {
		t.Fatalf("missing CSRF token allowed a plan request: %d", withoutCSRF.Code)
	}
	response := ut.PerformRequest(h.Engine, "POST", prepareURL, nil, authenticatedHeaders(deps, identity)...)
	if response.Code != 303 || response.Header().Get("Location") != plansPath+"/test-plan" || service.prepared != target || service.submission != "" {
		t.Fatalf("instance action must prepare the selected target first: %d", response.Code)
	}
	previewURL := deps.Policy.Origin + plansPath + "/test-plan"
	response = ut.PerformRequest(h.Engine, "GET", previewURL, nil, authenticatedHeaders(deps, identity)...)
	for _, want := range []string{"Lightsail 实例操作预览", "Debian-1", "终止会永久删除此实例", "确认终止实例"} {
		if response.Code != 200 || !strings.Contains(response.Body.String(), want) {
			t.Errorf("preview missing %q (status %d)", want, response.Code)
		}
	}
	response = ut.PerformRequest(h.Engine, "POST", previewURL+"/submit", nil, authenticatedHeaders(deps, identity)...)
	if response.Code != 303 || response.Header().Get("Location") != "/jobs/test-job" || service.submission != "test-plan" {
		t.Fatalf("confirmation did not submit the expected plan: %d", response.Code)
	}
	service.preview.CanSubmit = false
	response = ut.PerformRequest(h.Engine, "GET", previewURL, nil, authenticatedHeaders(deps, identity)...)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "disabled>确认终止实例") {
		t.Fatalf("preview mode must disable the confirmation button: %d", response.Code)
	}
}

func TestAboutPageAndUpdatePermissions(t *testing.T) {
	deps, stub := testDependencies(t, false)
	deps.Version = "1.2.3"
	h := server.New()
	Register(h, deps)
	for _, role := range []string{identitycontract.RoleAdmin, identitycontract.RoleViewer} {
		stub.role = role
		response := ut.PerformRequest(h.Engine, "GET", deps.Policy.Origin+"/about", nil, authenticatedHeaders(deps, stub)...)
		if response.Code != 200 {
			t.Fatalf("about page for %s returned %d", role, response.Code)
		}
		body := response.Body.String()
		for _, expected := range []string{`href="/about" aria-current="page"`, "<code>v1.2.3</code>", `hx-post="/about/check-update"`, "检查更新"} {
			if !strings.Contains(body, expected) {
				t.Errorf("about page for %s missing %q", role, expected)
			}
		}
		if role == identitycontract.RoleAdmin {
			audit, about := strings.Index(body, `href="/audit"`), strings.Index(body, `href="/about"`)
			if audit < 0 || about <= audit {
				t.Error("about link must follow audit")
			}
		}
	}
	updatePath := deps.Policy.Origin + "/about/check-update"
	guest := ut.PerformRequest(h.Engine, "POST", updatePath, nil, ut.Header{Key: "HX-Request", Value: "true"})
	if guest.Code != 401 || guest.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("anonymous update check returned %d", guest.Code)
	}
	withoutToken := ut.PerformRequest(h.Engine, "POST", updatePath, nil, ut.Header{Key: "Cookie", Value: deps.Policy.SessionCookie + "=" + stub.raw}, ut.Header{Key: "Origin", Value: deps.Policy.Origin})
	if withoutToken.Code != 403 || !strings.Contains(withoutToken.Body.String(), "请求验证失败") {
		t.Fatalf("update check without CSRF token returned %d", withoutToken.Code)
	}
}

func TestDashboardPartialFailureKeepsPreviousDOM(t *testing.T) {
	deps, stub := testDependencies(t, false)
	deps.Dashboard = dashboardStub{err: dc.ErrUnavailable}
	h := server.New()
	Register(h, deps)
	response := ut.PerformRequest(h.Engine, "GET", deps.Policy.Origin+"/partials/dashboard", nil, authenticatedHeaders(deps, stub)...)
	if response.Code != 503 || response.Header().Get("HX-Reswap") != "none" || response.Header().Get("HX-Trigger") != "dashboard:error" || response.Body.Len() != 0 {
		t.Fatal("partial failure would erase the dashboard", response.Code, response.Header())
	}
}
