package middleware

import (
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/sipeed/picoclaw/web/backend/browsersession"
)

const (
	// LauncherDashboardCookieName is the HttpOnly cookie that signs a browser in.
	LauncherDashboardCookieName = "picoclaw_launcher_auth"
	// LauncherBrowserCookieName is the HttpOnly cookie that recognizes a browser after it
	// has signed out, so that it keeps the name the user gave it. It gives no access.
	LauncherBrowserCookieName = "picoclaw_browser"
)

// SignIns connects the browser sessions with the requests of the launcher.
type SignIns struct {
	Store *browsersession.Store
	// SecureCookie sets the Secure flag of the cookies. If nil,
	// DefaultLauncherDashboardSecureCookie is used.
	SecureCookie func(*http.Request) bool
	// TrustedProxyCIDRs may tell the address of the browser with X-Forwarded-For.
	TrustedProxyCIDRs []string
}

// Authenticate checks the cookies of a request and renews them when it is time to. It
// has to run before the answer is written.
func (s *SignIns) Authenticate(w http.ResponseWriter, r *http.Request) (browsersession.Session, bool) {
	// The answer to a WebSocket request goes through the gateway; leave its cookies alone.
	canSetCookies := r.Header.Get("Upgrade") == ""
	session, keys, ok := s.Store.Check(cookieKeys(r), s.client(r), canSetCookies)
	if ok {
		s.setCookies(w, r, keys)
	}
	return session, ok
}

// SignIn signs a browser in after the password was right.
func (s *SignIns) SignIn(w http.ResponseWriter, r *http.Request) browsersession.Session {
	session, keys := s.Store.SignIn(cookieKeys(r), s.client(r))
	s.setCookies(w, r, keys)
	return session
}

// SignInAutomatically signs in the browser that the launcher opened itself. The result
// is false when the user has signed out on this computer.
func (s *SignIns) SignInAutomatically(w http.ResponseWriter, r *http.Request) bool {
	_, keys, ok := s.Store.SignInAutomatically(cookieKeys(r), s.client(r))
	if ok {
		s.setCookies(w, r, keys)
	}
	return ok
}

// ForgetSession deletes the cookie that signs the browser in.
func (s *SignIns) ForgetSession(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, r, LauncherDashboardCookieName, "", -1)
}

func (s *SignIns) setCookies(w http.ResponseWriter, r *http.Request, keys browsersession.Keys) {
	maxAge := int(browsersession.MaxUnused.Seconds())
	if keys.Session != "" {
		s.setCookie(w, r, LauncherDashboardCookieName, keys.Session, maxAge)
	}
	if keys.Browser != "" {
		s.setCookie(w, r, LauncherBrowserCookieName, keys.Browser, maxAge)
	}
}

func (s *SignIns) setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	secure := s.SecureCookie
	if secure == nil {
		secure = DefaultLauncherDashboardSecureCookie
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure(r),
	})
}

func cookieKeys(r *http.Request) browsersession.Keys {
	var keys browsersession.Keys
	if cookie, err := r.Cookie(LauncherDashboardCookieName); err == nil {
		keys.Session = cookie.Value
	}
	if cookie, err := r.Cookie(LauncherBrowserCookieName); err == nil {
		keys.Browser = cookie.Value
	}
	return keys
}

func (s *SignIns) client(r *http.Request) browsersession.Client {
	ip := clientIPFromRemoteAddr(r.RemoteAddr)
	if proxies, err := parseCIDRNets(s.TrustedProxyCIDRs); err == nil && ip != nil && containsIP(proxies, ip) {
		ip = clientIPFromXForwardedFor(r.Header.Get("X-Forwarded-For"), proxies, ip)
	}
	shown := ""
	if ip != nil {
		shown = ip.String()
	}
	return browsersession.NewClient(r, shown, fromThisComputer(r))
}

// fromThisComputer reports whether the browser runs on the computer of the launcher. A
// proxy or tunnel on this computer sends the requests of others from here too, so
// anything that looks like one does not count.
func fromThisComputer(r *http.Request) bool {
	for _, header := range []string{
		"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Via",
	} {
		if r.Header.Get(header) != "" {
			return false
		}
	}
	peer := clientIPFromRemoteAddr(r.RemoteAddr)
	if peer == nil {
		return false
	}
	var own net.IP
	if address, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		own = clientIPFromRemoteAddr(address.String())
	}
	if !peer.IsLoopback() && !peer.Equal(own) {
		return false
	}

	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.Equal(own)
	}
	if host == "localhost" {
		return true
	}
	name, err := os.Hostname()
	return err == nil && strings.TrimSuffix(host, ".local") == strings.ToLower(name)
}
