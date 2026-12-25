package middleware

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/sipeed/picoclaw/pkg/logger"
)

// RefusedHeader marks an answer to a request that came from another page, so that
// PicoClaw's own page can show the reason wherever it happens.
const RefusedHeader = "X-Picoclaw-Refused"

// ForeignOrigin returns where a request comes from when it was not sent by
// PicoClaw's own page, and "" when it was or when it does not come from a browser.
//
// Another port of the same computer is another page, although cookies are sent
// there too. How the cases differ:
//   - Browsers say so themselves with Sec-Fetch-Site, but only over HTTPS and on
//     localhost. Pages cannot change it, and it is right behind every proxy.
//   - Over plain HTTP in the local network there is only Origin. It has to name the
//     address that the browser opened: Host, or X-Forwarded-Host behind a proxy.
//     Pages cannot set these without a permission that PicoClaw never gives.
//   - Scripts and programs send neither.
func ForeignOrigin(r *http.Request) string {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	switch site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site {
	case "same-origin", "none":
		return ""
	case "":
		if origin == "" || IsOwnOrigin(r, origin) {
			return ""
		}
	default:
		if origin == "" {
			return "another page (" + site + ")"
		}
	}
	return origin
}

// IsOwnOrigin reports whether origin is the address under which the browser opened
// PicoClaw. Whether that was HTTP or HTTPS does not matter: a proxy does not always
// tell, and one port cannot serve both.
func IsOwnOrigin(r *http.Request, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	own := []string{r.Host}
	if forwarded := ForwardedHost(r); forwarded != "" {
		own = append(own, forwarded)
		if _, _, err := net.SplitHostPort(forwarded); err != nil {
			if port := ForwardedPort(r); port != "" {
				own = append(own, net.JoinHostPort(strings.Trim(forwarded, "[]"), port))
			}
		}
	}
	want := hostWithPort(u.Host, u.Scheme)
	for _, host := range own {
		if host != "" && hostWithPort(host, u.Scheme) == want {
			return true
		}
	}
	return false
}

func hostWithPort(host, scheme string) string {
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = strings.Trim(host, "[]"), ""
	}
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(strings.TrimSuffix(strings.ToLower(name), "."), port)
}

// OwnPageOnly refuses requests that change something and come from another page.
// The session cookie alone does not stop them: browsers send it from every port of
// the same computer.
func OwnPageOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if changesState(r) {
			if from := ForeignOrigin(r); from != "" {
				RefuseForeign(w, r, from, foreignRequestText(from))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func changesState(r *http.Request) bool {
	p := canonicalAuthPath(r.URL.Path)
	if p != "/api" && !strings.HasPrefix(p, "/api/") {
		// Notably /oauth/callback, which other sites have to open. It is protected
		// by the state value of the login.
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		// These two save the credentials and restart the gateway as soon as the code
		// was scanned.
		return strings.HasPrefix(p, "/api/weixin/flows/") || strings.HasPrefix(p, "/api/wecom/flows/")
	case http.MethodOptions:
		return false
	}
	return true
}

func foreignRequestText(from string) string {
	return fmt.Sprintf("PicoClaw refused this request because it came from %s and not from its own page. "+
		"If you opened PicoClaw through a reverse proxy, the proxy has to pass on the Host header "+
		"or set X-Forwarded-Host.", from)
}

// RefuseForeign answers with a text for the user and writes the reason to the log.
func RefuseForeign(w http.ResponseWriter, r *http.Request, from, text string) {
	logger.WarnCF("web", "Refused a request from another page", map[string]any{
		"from":           from,
		"host":           r.Host,
		"forwarded_host": ForwardedHost(r),
		"sec_fetch_site": r.Header.Get("Sec-Fetch-Site"),
		"method":         r.Method,
		"path":           r.URL.Path,
		"client":         r.RemoteAddr,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(RefusedHeader, "origin")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": "foreign_origin", "error": text})
}

// ForwardedHost returns the client-visible host from reverse-proxy / tunnel headers
// (e.g. VS Code port forwarding, nginx). Empty if unset.
func ForwardedHost(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if raw == "" {
		raw = ForwardedParam(r, "host")
	}
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	return raw
}

// ForwardedParam returns a value of the first Forwarded header element (RFC 7239).
func ForwardedParam(r *http.Request, key string) string {
	v := strings.TrimSpace(r.Header.Get("Forwarded"))
	if v == "" {
		return ""
	}
	first := strings.TrimSpace(strings.Split(v, ",")[0])
	for _, part := range strings.Split(first, ";") {
		part = strings.TrimSpace(part)
		low := strings.ToLower(part)
		if !strings.HasPrefix(low, key+"=") {
			continue
		}
		val := strings.TrimSpace(part[strings.IndexByte(part, '=')+1:])
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		return val
	}
	return ""
}

// ForwardedPort returns the first X-Forwarded-Port value, or empty.
func ForwardedPort(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("X-Forwarded-Port"))
	if raw == "" {
		return ""
	}
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	return raw
}
