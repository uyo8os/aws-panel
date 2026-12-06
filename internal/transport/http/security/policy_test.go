package security

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/network"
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

type proxyTestConn struct {
	network.Conn
	peer net.Addr
}

func (c proxyTestConn) RemoteAddr() net.Addr { return c.peer }

func TestAutomaticIPv4ProxyOrigin(t *testing.T) {
	cfg := config.Defaults()
	// Older installations wrote an explicit empty proxy list.
	cfg.HTTP.TrustedProxies = []string{}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	const host = "203.0.113.25"
	const origin = "http://" + host
	for _, tc := range []struct {
		name, host, origin, peer, proto string
		canonical, csrf                 bool
	}{
		{"default proxy port", host, origin, "127.0.0.1", "http", true, true},
		{"explicit default proxy port", host + ":80", origin, "127.0.0.1", "http", true, true},
		{"custom proxy port", host + ":8080", origin + ":8080", "127.0.0.1", "http", true, true},
		{"different browser origin", host, origin + ":2087", "127.0.0.1", "http", true, false},
		{"untrusted peer", host, origin, "192.0.2.10", "http", false, false},
		{"missing forwarded scheme", host, origin, "127.0.0.1", "", false, false},
		{"invalid forwarded scheme", host, origin, "127.0.0.1", "http, https", false, false},
		{"untrusted HTTPS header", "panel.example.com", "https://panel.example.com", "192.0.2.10", "https", false, false},
		{"DNS name over HTTP", "panel.example.com", "http://panel.example.com", "127.0.0.1", "http", false, false},
		{"invalid host port", host + ":0", origin + ":0", "127.0.0.1", "http", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := request()
			c.SetConn(proxyTestConn{peer: &net.TCPAddr{IP: net.ParseIP(tc.peer), Port: 50000}})
			c.Request.SetRequestURI("http://" + tc.host + "/login")
			c.Request.Header.Set("X-Forwarded-Proto", tc.proto)
			c.Request.Header.Set("Cookie", p.LoginCookie+"="+raw)
			c.Request.Header.Set("Origin", tc.origin)
			c.Request.Header.Set("X-CSRF-Token", token.CSRF(raw, "login"))
			if got := p.Canonical(c); got != tc.canonical {
				t.Errorf("Canonical = %t, want %t", got, tc.canonical)
			}
			if got := p.CheckCSRF(c, true); got != tc.csrf {
				t.Errorf("CheckCSRF = %t, want %t", got, tc.csrf)
			}
		})
	}
}

func TestAutomaticHTTPSProxySession(t *testing.T) {
	p, err := New(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	const host, origin = "panel.example.com:8443", "https://panel.example.com:8443"
	c := request()
	c.SetConn(proxyTestConn{peer: &net.TCPAddr{IP: net.IPv6loopback, Port: 50000}})
	c.Request.SetRequestURI("http://" + host + "/login")
	c.Request.Header.Set("X-Forwarded-Proto", "https")
	c.Request.Header.Set("Origin", origin)
	if got := p.requestOrigin(c); got != origin {
		t.Fatalf("request origin = %q, want %q", got, origin)
	}
	csrf, err := p.LoginCSRF(c)
	if err != nil {
		t.Fatal(err)
	}
	login := responseCookie(c, secureLoginCookie)
	if login == nil || !login.Secure || !login.HttpOnly || login.SameSite != http.SameSiteStrictMode {
		t.Fatal("automatic HTTPS login cookie protections missing")
	}
	c.Request.Header.Set("Cookie", login.Name+"="+login.Value)
	c.Request.Header.Set("X-CSRF-Token", csrf)
	if !p.CheckCSRF(c, true) {
		t.Fatal("valid HTTPS login origin rejected")
	}
	c.Request.Header.Set("Origin", "https://panel.example.com")
	if p.CheckCSRF(c, true) {
		t.Fatal("different HTTPS login origin accepted")
	}
	raw, err := token.New()
	if err != nil {
		t.Fatal(err)
	}
	p.SetSession(c, raw, time.Now().Add(time.Hour))
	session := responseCookie(c, secureSessionCookie)
	if session == nil || !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.Path != "/" || session.Domain != "" {
		t.Fatal("automatic HTTPS session cookie protections missing")
	}
	c.Request.Header.Set("Cookie", p.SessionCookie+"="+raw)
	if p.SessionToken(c) != "" {
		t.Fatal("HTTP session cookie accepted on automatic HTTPS")
	}
	c.Request.Header.Set("Cookie", session.Name+"="+session.Value)
	c.Request.Header.Set("Origin", origin)
	c.Request.Header.Set("X-CSRF-Token", token.CSRF(raw, "session"))
	if p.SessionToken(c) != raw || !p.CheckCSRF(c, false) {
		t.Fatal("automatic HTTPS session rejected")
	}
	c.Response.Reset()
	p.ClearSession(c)
	if cleared := responseCookie(c, session.Name); cleared == nil || !cleared.Secure || cleared.MaxAge >= 0 {
		t.Fatal("automatic HTTPS logout must expire the secure session cookie")
	}
}

func TestProxyHeadersAreScopedToTrustedPeers(t *testing.T) {
	p := policy(t)
	if got := p.ClientIP("192.0.2.10:1234", "8.8.8.8"); got != "192.0.2.10" {
		t.Fatal("untrusted forwarding header used")
	}
	if got := p.ClientIP("127.0.0.1:1234", "8.8.8.8"); got != "8.8.8.8" {
		t.Fatal("default loopback proxy header ignored")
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
	if got := p.ClientIP("127.0.0.1:1234", "8.8.8.8"); got != "127.0.0.1" {
		t.Fatal("explicit proxy list must replace the loopback defaults")
	}
	cfg.Auth.PublicURL = "https://panel.example.com"
	cfg.HTTP.TrustedProxies = nil
	p, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := request()
	c.SetConn(proxyTestConn{peer: &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 50000}})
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
	cookie := responseCookie(c, p.SessionCookie)
	if cookie == nil || !strings.HasPrefix(cookie.Name, "__Host-") || !cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.Domain != "" || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("session cookie protections missing")
	}
}

func responseCookie(c *app.RequestContext, name string) *http.Cookie {
	headers := http.Header{}
	c.Response.Header.VisitAll(func(key, value []byte) { headers.Add(string(key), string(value)) })
	for _, cookie := range (&http.Response{Header: headers}).Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}
