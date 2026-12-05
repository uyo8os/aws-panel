package security

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/uyo8os/aws-panel/internal/auth/token"
	"github.com/uyo8os/aws-panel/internal/config"
)

func policy(t *testing.T) *Policy {
	t.Helper()
	cfg := config.Defaults()
	cfg.Auth.PublicURL = "http://127.0.0.1:2087"
	result, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func request() *app.RequestContext {
	c := app.NewContext(0)
	c.Request.SetRequestURI("http://127.0.0.1:2087/login")
	c.Request.Header.SetMethod("POST")
	return c
}
func TestOriginAndCSRF(t *testing.T) {
	p := policy(t)
	raw, _ := token.New()
	c := request()
	c.Request.Header.Set("Cookie", p.SessionCookie+"="+raw)
	c.Request.Header.Set("Origin", p.Origin)
	c.Request.Header.Set("X-CSRF-Token", token.CSRF(raw, "session"))
	if !p.CheckCSRF(c, false) {
		t.Fatal("valid CSRF rejected")
	}
	for _, origin := range []string{"http://127.0.0.1:2087.evil", "http://localhost:2087", "null", "http://127.0.0.1:2087/path"} {
		c.Request.Header.Set("Origin", origin)
		if p.CheckCSRF(c, false) {
			t.Fatalf("foreign or malformed origin accepted: %s", origin)
		}
	}
	c.Request.Header.Del("Origin")
	if p.CheckCSRF(c, false) {
		t.Fatal("missing origin accepted")
	}
	c.Request.Header.Set("Referer", p.Origin+"/profile")
	if !p.CheckCSRF(c, false) {
		t.Fatal("same-origin Referer fallback rejected")
	}
	c.Request.Header.Set("X-CSRF-Token", "wrong")
	if p.CheckCSRF(c, false) {
		t.Fatal("wrong CSRF accepted")
	}
	c.Request.Header.Set("X-CSRF-Token", token.CSRF(raw, "login"))
	if p.CheckCSRF(c, false) {
		t.Fatal("pre-login proof reused for authenticated write")
	}
}

func TestAutomaticIPv4Origin(t *testing.T) {
	p, err := New(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, host, origin string
		canonical, csrf    bool
	}{
		{"public IPv4", "203.0.113.25:2087", "http://203.0.113.25:2087", true, true},
		{"loopback", "127.0.0.1:2087", "http://127.0.0.1:2087", true, true},
		{"different IPv4", "203.0.113.25:2087", "http://203.0.113.26:2087", true, false},
		{"different scheme", "203.0.113.25:2087", "https://203.0.113.25:2087", true, false},
		{"different port", "203.0.113.25:2088", "http://203.0.113.25:2088", false, false},
		{"DNS hostname", "panel.example.com:2087", "http://panel.example.com:2087", false, false},
		{"wildcard address", "0.0.0.0:2087", "http://0.0.0.0:2087", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := request()
			c.Request.SetRequestURI("http://" + test.host + "/login")
			c.Request.Header.Set("Cookie", p.LoginCookie+"="+raw)
			c.Request.Header.Set("Origin", test.origin)
			c.Request.Header.Set("X-CSRF-Token", token.CSRF(raw, "login"))
			if p.Canonical(c) != test.canonical || p.CheckCSRF(c, true) != test.csrf {
				t.Fatal("unexpected Host or Origin validation outcome")
			}
		})
	}
}
func TestProxyHeadersAreScopedToTrustedPeers(t *testing.T) {
	p := policy(t)
	if got := p.ClientIP("127.0.0.1:1234", "8.8.8.8"); got != "127.0.0.1" {
		t.Fatal("untrusted forwarding header used")
	}
	cfg := config.Defaults()
	cfg.HTTP.TrustedProxies = []string{"10.0.0.0/24"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.ClientIP("10.0.0.1:1234", "8.8.8.8, 10.0.0.2"); got != "8.8.8.8" {
		t.Fatal("trusted chain incorrectly resolved")
	}
	if got := p.ClientIP("10.0.0.1:1234", "invalid, 10.0.0.2"); got != "10.0.0.1" {
		t.Fatal("malformed chain did not fall back to peer")
	}
	cfg.Auth.PublicURL = "https://panel.example.com"
	cfg.HTTP.TrustedProxies = nil
	p, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := request()
	c.Request.SetRequestURI("https://panel.example.com/login")
	c.Request.Header.Set("X-Forwarded-Proto", "https")
	if p.Canonical(c) {
		t.Fatal("spoofed HTTPS header accepted from untrusted peer")
	}
}
func TestCookieAttributes(t *testing.T) {
	cfg := config.Defaults()
	cfg.Auth.PublicURL = "https://panel.example.com"
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := request()
	raw, _ := token.New()
	p.SetSession(c, raw, time.Now().Add(time.Hour))
	headers := http.Header{}
	c.Response.Header.VisitAll(func(key, value []byte) { headers.Add(string(key), string(value)) })
	cookies := (&http.Response{Header: headers}).Cookies()
	var found bool
	for _, cookie := range cookies {
		if cookie.Name != p.SessionCookie {
			continue
		}
		found = true
		if !strings.HasPrefix(cookie.Name, "__Host-") || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" || cookie.SameSite != http.SameSiteLaxMode {
			t.Fatal("session cookie protections missing")
		}
	}
	if !found {
		t.Fatal("session cookie missing")
	}
}
