package security

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/network"
	"github.com/uyo8os/aws-panel/internal/auth"
	"github.com/uyo8os/aws-panel/internal/auth/token"
	"github.com/uyo8os/aws-panel/internal/config"
	"github.com/uyo8os/aws-panel/pkg/httpx"
)

const (
	secureSessionCookie = "__Host-aws-panel-session"
	secureLoginCookie   = "__Host-aws-panel-login"
)

type Policy struct {
	Origin        string
	Host          string
	Secure        bool
	SessionCookie string
	LoginCookie   string
	SessionTTL    time.Duration
	LoginWindow   time.Duration
	directIPPort  uint16
	trusted       []netip.Prefix
}

func New(cfg config.Config) (*Policy, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	p := &Policy{
		SessionCookie: secureSessionCookie, LoginCookie: secureLoginCookie,
		SessionTTL: cfg.Auth.SessionTTL, LoginWindow: cfg.Auth.LoginWindow}
	var cookieScope string
	if cfg.Auth.PublicURL == config.PublicURLAuto {
		_, portText, _ := net.SplitHostPort(cfg.HTTP.Address)
		port, _ := strconv.ParseUint(portText, 10, 16)
		p.directIPPort = uint16(port)
		cookieScope = "http://0.0.0.0:" + strconv.FormatUint(port, 10)
	} else {
		origin, _ := url.Parse(cfg.Auth.PublicURL)
		p.Host = canonicalHost(origin.Scheme, origin.Host)
		p.Origin = canonicalOrigin(origin)
		p.Secure = origin.Scheme == "https"
		cookieScope = p.Origin
	}
	if !p.Secure {
		sum := sha256.Sum256([]byte(cookieScope))
		suffix := hex.EncodeToString(sum[:4])
		p.SessionCookie = "aws_panel_session_dev_" + suffix
		p.LoginCookie = "aws_panel_login_dev_" + suffix
	}
	trustedProxies := cfg.HTTP.TrustedProxies
	if len(trustedProxies) == 0 {
		trustedProxies = []string{"127.0.0.1", "::1"}
	}
	for _, value := range trustedProxies {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			address, _ := netip.ParseAddr(value)
			prefix = netip.PrefixFrom(address, address.BitLen())
		}
		p.trusted = append(p.trusted, prefix.Masked())
	}
	return p, nil
}

func canonicalHost(scheme, host string) string {
	host = strings.ToLower(host)
	u, err := url.Parse(scheme + "://" + host)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	port := u.Port()
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		return strings.ToLower(u.Hostname())
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}
func canonicalOrigin(u *url.URL) string { return u.Scheme + "://" + canonicalHost(u.Scheme, u.Host) }
func address(value string) (netip.Addr, bool) {
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(value))
	return ip.Unmap().WithZone(""), err == nil
}
func (p *Policy) isTrusted(ip netip.Addr) bool {
	for _, prefix := range p.trusted {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
func (p *Policy) ClientIP(remote, forwarded string) string {
	ip, ok := address(remote)
	if !ok {
		return ""
	}
	if !p.isTrusted(ip) {
		return ip.String()
	}
	peer := ip
	parts := strings.Split(forwarded, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate, valid := address(parts[i])
		if !valid {
			return peer.String()
		}
		ip = candidate
		if !p.isTrusted(ip) {
			break
		}
	}
	return ip.String()
}
func (p *Policy) SecureRequest(c *app.RequestContext) bool {
	if conn, ok := c.GetConn().(network.ConnTLSer); ok && conn.ConnectionState().HandshakeComplete {
		return true
	}
	return p.forwardedProtoIs(c, "https")
}

func (p *Policy) forwardedProtoIs(c *app.RequestContext, scheme string) bool {
	peer, ok := address(c.RemoteAddr().String())
	return ok && p.isTrusted(peer) && strings.EqualFold(strings.TrimSpace(string(c.GetHeader("X-Forwarded-Proto"))), scheme)
}

func (p *Policy) requestOrigin(c *app.RequestContext) string {
	host := string(c.Request.Host())
	if p.directIPPort != 0 {
		if p.SecureRequest(c) {
			if canonical := canonicalHost("https", host); canonical != "" {
				return "https://" + canonical
			}
			return ""
		}
		if !strings.Contains(host, ":") {
			host += ":80"
		}
		endpoint, err := netip.ParseAddrPort(host)
		if err != nil || !endpoint.Addr().Is4() || endpoint.Addr().IsUnspecified() || endpoint.Port() == 0 {
			return ""
		}
		if endpoint.Port() != p.directIPPort && !p.forwardedProtoIs(c, "http") {
			return ""
		}
		return "http://" + canonicalHost("http", endpoint.String())
	}
	scheme := "http"
	if p.Secure {
		scheme = "https"
	}
	if canonicalHost(scheme, host) != p.Host || (p.Secure && !p.SecureRequest(c)) {
		return ""
	}
	return p.Origin
}

func (p *Policy) Canonical(c *app.RequestContext) bool { return p.requestOrigin(c) != "" }

func (p *Policy) SameOrigin(c *app.RequestContext) bool {
	expected := p.requestOrigin(c)
	if expected == "" {
		return false
	}
	value := string(c.GetHeader("Origin"))
	originHeader := value != ""
	if value == "" {
		value = string(c.GetHeader("Referer"))
	}
	u, err := url.Parse(value)
	return err == nil && u.User == nil && u.Host != "" && (!originHeader || (u.Path == "" && u.RawQuery == "" && u.Fragment == "")) && canonicalOrigin(u) == expected
}
func (p *Policy) requestCookies(c *app.RequestContext) (session, login string, secure bool) {
	if p.directIPPort != 0 && p.SecureRequest(c) {
		return secureSessionCookie, secureLoginCookie, true
	}
	return p.SessionCookie, p.LoginCookie, p.Secure
}

func (p *Policy) SessionToken(c *app.RequestContext) string {
	session, _, _ := p.requestCookies(c)
	return string(c.Cookie(session))
}

func (p *Policy) LoginCSRF(c *app.RequestContext) (string, error) {
	_, login, secure := p.requestCookies(c)
	raw := string(c.Cookie(login))
	if !token.Valid(raw) {
		var err error
		raw, err = token.New()
		if err != nil {
			return "", err
		}
		setCookie(c, login, raw, time.Now().Add(time.Hour), http.SameSiteStrictMode, secure)
	}
	return token.CSRF(raw, "login"), nil
}
func (p *Policy) CheckCSRF(c *app.RequestContext, login bool) bool {
	if !p.SameOrigin(c) {
		return false
	}
	sessionName, loginName, _ := p.requestCookies(c)
	name, purpose := sessionName, "session"
	if login {
		name, purpose = loginName, "login"
	}
	provided := string(c.GetHeader("X-CSRF-Token"))
	if provided == "" {
		provided = c.PostForm("_csrf")
	}
	return token.VerifyCSRF(string(c.Cookie(name)), purpose, provided)
}
func (p *Policy) SetSession(c *app.RequestContext, raw string, expires time.Time) {
	session, login, secure := p.requestCookies(c)
	setCookie(c, session, raw, expires, http.SameSiteLaxMode, secure)
	clearCookie(c, login, http.SameSiteStrictMode, secure)
}
func (p *Policy) ClearSession(c *app.RequestContext) {
	session, _, secure := p.requestCookies(c)
	clearCookie(c, session, http.SameSiteLaxMode, secure)
}
func setCookie(c *app.RequestContext, name, value string, expires time.Time, sameSite http.SameSite, secure bool) {
	cookie := http.Cookie{Name: name, Value: value, Path: "/", Secure: secure, HttpOnly: true, SameSite: sameSite,
		Expires: expires, MaxAge: int(time.Until(expires).Seconds())}
	c.Response.Header.Add("Set-Cookie", cookie.String())
}
func clearCookie(c *app.RequestContext, name string, sameSite http.SameSite, secure bool) {
	cookie := http.Cookie{Name: name, Value: "", Path: "/", Secure: secure, HttpOnly: true, SameSite: sameSite,
		Expires: time.Unix(1, 0), MaxAge: -1}
	c.Response.Header.Add("Set-Cookie", cookie.String())
}

func Metadata(p *Policy) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		requestID, _ := c.Get(httpx.RequestIDKey)
		id, _ := requestID.(string)
		ip := p.ClientIP(c.RemoteAddr().String(), string(c.GetHeader("X-Forwarded-For")))
		c.Next(auth.WithMeta(ctx, auth.RequestMeta{RequestID: id, ClientIP: ip}))
	}
}
