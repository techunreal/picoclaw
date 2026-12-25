package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func originRequest(method, url string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(method, url, strings.NewReader("{}"))
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	return r
}

func TestOwnPageOnly(t *testing.T) {
	const local = "http://localhost:18800/api/config"
	const phone = "http://192.168.1.20:18800/api/config"
	proxied := "http://127.0.0.1:18800/api/config"
	type headers = map[string]string
	for _, test := range []struct {
		name    string
		url     string
		headers headers
		allowed bool
	}{
		{"localhost", local, headers{"Origin": "http://localhost:18800", "Sec-Fetch-Site": "same-origin"}, true},
		{"127.0.0.1", "http://127.0.0.1:18800/api/config", headers{"Origin": "http://127.0.0.1:18800", "Sec-Fetch-Site": "same-origin"}, true},
		{"IPv6 loopback", "http://[::1]:18800/api/config", headers{"Origin": "http://[::1]:18800"}, true},
		// Plain HTTP in the local network: browsers send no Sec-Fetch headers there.
		{"phone", phone, headers{"Origin": "http://192.168.1.20:18800"}, true},
		{"computer name", "http://Sarpers-PC:18800/api/config", headers{"Origin": "http://sarpers-pc:18800"}, true},
		{"IPv6 in the local network", "http://[fd00::5]:18800/api/config", headers{"Origin": "http://[fd00::5]:18800"}, true},
		{"port 80", "http://192.168.1.20/api/config", headers{"Origin": "http://192.168.1.20"}, true},
		{"port 80 in Host only", "http://192.168.1.20:80/api/config", headers{"Origin": "http://192.168.1.20"}, true},
		{"script", local, nil, true},
		{"typed address", local, headers{"Sec-Fetch-Site": "none"}, true},
		// Reverse proxies.
		{"proxy that keeps Host", "http://claw.example/api/config", headers{"Origin": "https://claw.example"}, true},
		{"proxy with X-Forwarded-Host", proxied, headers{"Origin": "https://claw.example", "X-Forwarded-Host": "claw.example"}, true},
		{"proxy with a port", proxied, headers{"Origin": "https://claw.example:8443", "X-Forwarded-Host": "claw.example", "X-Forwarded-Port": "8443"}, true},
		{"proxy with Forwarded", proxied, headers{"Origin": "https://claw.example", "Forwarded": `for=1.2.3.4;host="claw.example"`}, true},
		{"HTTPS proxy that changes Host", proxied, headers{"Origin": "https://claw.example", "Sec-Fetch-Site": "same-origin"}, true},

		{"another port", local, headers{"Origin": "http://localhost:3000", "Sec-Fetch-Site": "same-site"}, false},
		{"another port without Origin", local, headers{"Sec-Fetch-Site": "same-site"}, false},
		{"another port, old browser", local, headers{"Origin": "http://localhost:3000"}, false},
		{"another port in the local network", phone, headers{"Origin": "http://192.168.1.20:8080"}, false},
		{"another device", phone, headers{"Origin": "http://192.168.1.30:18800"}, false},
		{"another loopback name", local, headers{"Origin": "http://127.0.0.1:18800", "Sec-Fetch-Site": "cross-site"}, false},
		{"another site", local, headers{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, false},
		{"another site, phone", phone, headers{"Origin": "https://evil.example"}, false},
		{"address as a prefix", phone, headers{"Origin": "http://192.168.1.20:18800.evil.example"}, false},
		{"address as the user", phone, headers{"Origin": "http://192.168.1.20:18800@evil.example"}, false},
		{"sandboxed page", local, headers{"Origin": "null"}, false},
		{"sandboxed page, phone", phone, headers{"Origin": "null"}, false},
		{"file", local, headers{"Origin": "file://"}, false},
		{"proxy, another site", proxied, headers{"Origin": "https://evil.example", "X-Forwarded-Host": "claw.example"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			reached := false
			handler := OwnPageOnly(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
				reached = false
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, originRequest(method, test.url, test.headers))
				if reached != test.allowed {
					t.Errorf("%s allowed = %v, want %v", method, reached, test.allowed)
				}
				if !test.allowed && (rec.Code != http.StatusForbidden || rec.Header().Get(RefusedHeader) == "" ||
					!strings.Contains(rec.Body.String(), "not from its own page")) {
					t.Errorf("%s answer = %d %s", method, rec.Code, rec.Body)
				}
			}
			// Reading is not changed: other pages cannot see the answer anyway.
			reached = false
			handler.ServeHTTP(httptest.NewRecorder(), originRequest(http.MethodGet, test.url, test.headers))
			if !reached {
				t.Error("GET is refused")
			}
		})
	}
}

func TestOwnPageOnlyPaths(t *testing.T) {
	foreign := map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}
	for _, test := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodPost, "/api/auth/login", false},
		{http.MethodPost, "/api/auth/logout", false},
		{http.MethodPost, "/api/auth/setup", false},
		{http.MethodPost, "/api/cron/jobs", false},
		{http.MethodPost, "/x/../api/config", false},
		// GET that saves credentials.
		{http.MethodGet, "/api/weixin/flows/abc", false},
		{http.MethodGet, "/api/wecom/flows/abc", false},
		{http.MethodHead, "/api/wecom/flows/abc", false},
		// Other sites send the browser here after a login.
		{http.MethodGet, "/oauth/callback?state=x&code=y", true},
		{http.MethodGet, "/api/oauth/flows/abc", true},
		{http.MethodGet, "/", true},
		{http.MethodOptions, "/api/config", true},
	} {
		reached := false
		OwnPageOnly(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })).
			ServeHTTP(httptest.NewRecorder(), originRequest(test.method, "http://localhost:18800"+test.path, foreign))
		if reached != test.allowed {
			t.Errorf("%s %s allowed = %v, want %v", test.method, test.path, reached, test.allowed)
		}
	}
	own := map[string]string{"Sec-Fetch-Site": "same-origin"}
	reached := false
	OwnPageOnly(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })).
		ServeHTTP(httptest.NewRecorder(), originRequest(http.MethodGet, "http://localhost:18800/api/weixin/flows/abc", own))
	if !reached {
		t.Error("PicoClaw's own page cannot wait for the scanned code")
	}
}
