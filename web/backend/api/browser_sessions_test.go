package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/web/backend/browsersession"
	"github.com/sipeed/picoclaw/web/backend/middleware"
)

const testDashboardPassword = "dashboard-test-password"

const (
	edgeAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0"
	phoneAgent = "Mozilla/5.0 (Linux; Android 10; K) Chrome/140.0.0.0 Mobile Safari/537.36"
)

// authServer is the launcher's login behind the same check as in the real program.
type authServer struct {
	t       *testing.T
	home    string
	signIns *middleware.SignIns
	handler http.Handler
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()
	s := &authServer{t: t, home: t.TempDir()}
	s.restart()
	return s
}

func (s *authServer) restart() {
	s.signIns = &middleware.SignIns{Store: browsersession.Open(s.home)}
	mux := http.NewServeMux()
	RegisterLauncherAuthRoutes(mux, LauncherAuthRouteOpts{
		SignIns:       s.signIns,
		PasswordStore: &fakePasswordStore{initialized: true, password: testDashboardPassword},
	})
	s.handler = middleware.LauncherDashboardAuth(middleware.LauncherDashboardAuthConfig{SignIns: s.signIns}, mux)
}

type testBrowser struct {
	server  *authServer
	agent   string
	address string
	host    string
	cookies map[string]string
	// forwardedFor is set by a proxy or tunnel.
	forwardedFor string
}

func (s *authServer) here() *testBrowser {
	return &testBrowser{s, edgeAgent, "127.0.0.1:5000", "localhost:18800", map[string]string{}, ""}
}

func (s *authServer) phone(ip string) *testBrowser {
	return &testBrowser{s, phoneAgent, ip + ":5000", "192.168.1.13:18800", map[string]string{}, ""}
}

func (b *testBrowser) send(method, path, body string) *httptest.ResponseRecorder {
	b.server.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr, req.Host = b.address, b.host
	req.Header.Set("User-Agent", b.agent)
	req.Header.Set("Content-Type", "application/json")
	if b.forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", b.forwardedFor)
	}
	for name, value := range b.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	b.server.handler.ServeHTTP(rec, req)
	for _, cookie := range rec.Result().Cookies() {
		if cookie.MaxAge < 0 {
			delete(b.cookies, cookie.Name)
		} else {
			b.cookies[cookie.Name] = cookie.Value
		}
	}
	return rec
}

func (b *testBrowser) want(code int, method, path, body string) string {
	b.server.t.Helper()
	rec := b.send(method, path, body)
	if rec.Code != code {
		b.server.t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, code)
	}
	return rec.Body.String()
}

func (b *testBrowser) signIn() *testBrowser {
	b.server.t.Helper()
	b.want(http.StatusOK, http.MethodPost, "/api/auth/login", `{"password":"`+testDashboardPassword+`"}`)
	return b
}

func (b *testBrowser) list() browserSessionsJSON {
	b.server.t.Helper()
	var list browserSessionsJSON
	text := b.want(http.StatusOK, http.MethodGet, "/api/auth/sessions", "")
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		b.server.t.Fatal(err)
	}
	return list
}

func (b *testBrowser) id() string {
	b.server.t.Helper()
	for _, session := range b.list().Sessions {
		if session.Current {
			return session.ID
		}
	}
	b.server.t.Fatal("the browser does not find itself in the list")
	return ""
}

func (b *testBrowser) signedIn() bool {
	return strings.Contains(b.send(http.MethodGet, "/api/auth/status", "").Body.String(), `"authenticated":true`)
}

func TestTheSignOutButtonOnlySignsOutThisBrowser(t *testing.T) {
	server := newAuthServer(t)
	here, phone := server.here().signIn(), server.phone("192.168.1.20").signIn()
	old := here.cookies[middleware.LauncherDashboardCookieName]
	here.want(http.StatusOK, http.MethodPost, "/api/auth/logout", "{}")
	if here.cookies[middleware.LauncherDashboardCookieName] != "" {
		t.Error("the cookie was not deleted")
	}
	here.cookies[middleware.LauncherDashboardCookieName] = old
	if here.signedIn() || !phone.signedIn() {
		t.Errorf("signed in: here %v, phone %v", here.signedIn(), phone.signedIn())
	}
	server.restart()
	if here.signedIn() || !phone.signedIn() {
		t.Error("the restart changed that")
	}
}

func TestSigningOutWithoutASignInChangesNothing(t *testing.T) {
	server := newAuthServer(t)
	here := server.here().signIn()
	server.phone("192.168.1.20").want(http.StatusOK, http.MethodPost, "/api/auth/logout", "{}")
	if list := here.list(); len(list.Sessions) != 1 || !list.AutoSignIn {
		t.Errorf("list = %+v", list)
	}
}

func TestTheListOfBrowsers(t *testing.T) {
	server := newAuthServer(t)
	here, phone := server.here().signIn(), server.phone("192.168.1.20").signIn()
	list := phone.list()
	if len(list.Sessions) != 2 || list.OlderSignInsUntil != nil || !list.AutoSignIn {
		t.Fatalf("list = %+v", list)
	}
	for _, session := range list.Sessions {
		want := browserSessionJSON{Current: true}
		want.Browser, want.System, want.Device, want.IP = "Chrome", "Android", "phone", "192.168.1.20"
		if !session.Current {
			want.Current, want.ThisComputer = false, true
			want.Browser, want.System, want.Device, want.IP = "Edge", "Windows", "computer", "127.0.0.1"
		}
		want.ID, want.CreatedAt, want.LastUsedAt = session.ID, session.CreatedAt, session.LastUsedAt
		if session != want || session.CreatedAt.IsZero() {
			t.Errorf("entry = %+v, want %+v", session, want)
		}
	}

	name := phone.want(http.StatusOK, http.MethodPatch, "/api/auth/sessions/"+here.id(), `{"name":"<b>PC</b>"}`)
	if !strings.Contains(name, `\u003cb\u003ePC`) {
		t.Errorf("name = %s", name)
	}
	stored, err := os.ReadFile(filepath.Join(server.home, browsersession.FileName))
	if err != nil {
		t.Fatal(err)
	}
	answers := phone.want(http.StatusOK, http.MethodGet, "/api/auth/sessions", "") + name
	for _, field := range []string{"session_hash", "browser_hash", "hash"} {
		if strings.Contains(answers, field) {
			t.Errorf("the answers have a field %q", field)
		}
	}
	for _, b := range []*testBrowser{here, phone} {
		for cookie, key := range b.cookies {
			if strings.Contains(answers, key) || strings.Contains(string(stored), key) {
				t.Errorf("the key in %s is in an answer or in the file", cookie)
			}
		}
	}

	phone.want(http.StatusBadRequest, http.MethodPatch, "/api/auth/sessions/"+here.id(), `{"name":"`+strings.Repeat("x", 41)+`"}`)
	phone.want(http.StatusNotFound, http.MethodPatch, "/api/auth/sessions/unknown", `{"name":"x"}`)
	phone.want(http.StatusNotFound, http.MethodDelete, "/api/auth/sessions/unknown", "")
	stranger := server.phone("192.168.1.66")
	for _, request := range [][2]string{
		{http.MethodGet, "/api/auth/sessions"},
		{http.MethodPatch, "/api/auth/sessions/" + here.id()},
		{http.MethodDelete, "/api/auth/sessions/" + here.id()},
		{http.MethodPost, "/api/auth/sessions/sign-out-others"},
		{http.MethodPost, "/api/auth/sessions/sign-out-all"},
	} {
		stranger.want(http.StatusUnauthorized, request[0], request[1], `{"name":"x"}`)
	}
	if len(here.list().Sessions) != 2 {
		t.Error("a stranger changed the list")
	}
}

func TestSigningOutFromTheList(t *testing.T) {
	const others, all = "/api/auth/sessions/sign-out-others", "/api/auth/sessions/sign-out-all"
	for name, test := range map[string]struct {
		request func(here, phone, second *testBrowser) *httptest.ResponseRecorder
		want    [3]bool // here, phone, second phone
		auto    bool
	}{
		"one": {func(_, p, s *testBrowser) *httptest.ResponseRecorder {
			return p.send(http.MethodDelete, "/api/auth/sessions/"+s.id(), "")
		}, [3]bool{true, true, false}, true},
		"itself": {func(_, p, _ *testBrowser) *httptest.ResponseRecorder {
			return p.send(http.MethodDelete, "/api/auth/sessions/"+p.id(), "")
		}, [3]bool{true, false, true}, true},
		"this computer": {func(h, p, _ *testBrowser) *httptest.ResponseRecorder {
			return p.send(http.MethodDelete, "/api/auth/sessions/"+h.id(), "")
		}, [3]bool{false, true, true}, false},
		"others": {func(_, p, _ *testBrowser) *httptest.ResponseRecorder {
			return p.send(http.MethodPost, others, "")
		}, [3]bool{false, true, false}, false},
		"all": {func(h, _, _ *testBrowser) *httptest.ResponseRecorder {
			return h.send(http.MethodPost, all, "")
		}, [3]bool{}, false},
		"password changed on a phone": {func(_, p, _ *testBrowser) *httptest.ResponseRecorder {
			return p.send(http.MethodPost, "/api/auth/setup", `{"password":"new-password","confirm":"new-password"}`)
		}, [3]bool{false, true, false}, false},
		"password changed here": {func(h, _, _ *testBrowser) *httptest.ResponseRecorder {
			return h.send(http.MethodPost, "/api/auth/setup", `{"password":"new-password","confirm":"new-password"}`)
		}, [3]bool{true, false, false}, true},
	} {
		t.Run(name, func(t *testing.T) {
			server := newAuthServer(t)
			b := [3]*testBrowser{server.here().signIn(), server.phone("192.168.1.20").signIn(), server.phone("192.168.1.21").signIn()}
			if rec := test.request(b[0], b[1], b[2]); rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			for _, when := range []string{"now", "after a restart"} {
				for index, want := range test.want {
					if got := b[index].signedIn(); got != want {
						t.Errorf("%s, browser %d is signed in: %v", when, index, got)
					}
				}
				if got := server.signIns.Store.AutoSignIn(); got != test.auto {
					t.Errorf("%s, signs in on its own: %v", when, got)
				}
				server.restart()
			}
		})
	}
}

func TestSigningOutBeforeTheOldCookieWasExchanged(t *testing.T) {
	server := newAuthServer(t)
	key := strings.Repeat("A", 43)
	if err := os.WriteFile(filepath.Join(server.home, browsersession.SharedKeyFileName), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	server.restart()
	phone, tablet := server.phone("192.168.1.20"), server.phone("192.168.1.21")
	phone.cookies[middleware.LauncherDashboardCookieName] = key
	tablet.cookies[middleware.LauncherDashboardCookieName] = key
	phone.want(http.StatusOK, http.MethodPost, "/api/auth/logout", "{}")
	if len(phone.cookies) != 0 && phone.cookies[middleware.LauncherDashboardCookieName] != "" {
		t.Errorf("cookies = %v", phone.cookies)
	}
	if !tablet.signedIn() {
		t.Error("the other browser was signed out")
	}
	list := tablet.list()
	if len(list.Sessions) != 1 || list.OlderSignInsUntil == nil {
		t.Errorf("list = %+v", list)
	}
}

// slowPasswordStore stops between the check of a password and its answer.
type slowPasswordStore struct {
	fakePasswordStore
	checked chan struct{}
	answer  chan struct{}
}

func (s *slowPasswordStore) VerifyPassword(ctx context.Context, plain string) (bool, error) {
	ok, err := s.fakePasswordStore.VerifyPassword(ctx, plain)
	s.checked <- struct{}{}
	<-s.answer
	return ok, err
}

func TestASignInWithTheOldPasswordDoesNotOutliveTheChange(t *testing.T) {
	server := newAuthServer(t)
	here := server.here().signIn()
	store := &slowPasswordStore{
		fakePasswordStore: fakePasswordStore{initialized: true, password: testDashboardPassword},
		checked:           make(chan struct{}), answer: make(chan struct{}),
	}
	mux := http.NewServeMux()
	RegisterLauncherAuthRoutes(mux, LauncherAuthRouteOpts{SignIns: server.signIns, PasswordStore: store})
	server.handler = middleware.LauncherDashboardAuth(middleware.LauncherDashboardAuthConfig{SignIns: server.signIns}, mux)

	stranger := server.phone("192.168.1.66")
	signedIn := make(chan int, 1)
	go func() {
		signedIn <- stranger.send(http.MethodPost, "/api/auth/login", `{"password":"`+testDashboardPassword+`"}`).Code
	}()
	<-store.checked
	changed := make(chan int, 1)
	go func() {
		changed <- here.send(http.MethodPost, "/api/auth/setup", `{"password":"new-password","confirm":"new-password"}`).Code
	}()
	// The change either finishes now, which is the bug, or waits for the sign-in.
	select {
	case code := <-changed:
		changed <- code
	case <-time.After(300 * time.Millisecond):
	}
	close(store.answer)
	if first, second := <-signedIn, <-changed; first != http.StatusOK || second != http.StatusOK {
		t.Fatalf("sign-in %d, change %d", first, second)
	}
	if stranger.signedIn() {
		t.Error("the old password still signs in")
	}
	if !here.signedIn() {
		t.Error("the browser that changed the password was signed out")
	}
}

// The list keeps in mind that a browser was used here once. Where the page is open right
// now is something else.
func TestTheListTellsWhereItIsLookedAt(t *testing.T) {
	server := newAuthServer(t)
	here, phone := server.here().signIn(), server.phone("192.168.1.20").signIn()
	if !here.list().OpenOnThisComputer {
		t.Error("the page on this computer is taken for one on another device")
	}
	if phone.list().OpenOnThisComputer {
		t.Error("the page on the phone is taken for one on this computer")
	}
	here.forwardedFor = "192.168.1.30"
	list := here.list()
	if list.OpenOnThisComputer {
		t.Error("the page is open somewhere else now")
	}
	for _, session := range list.Sessions {
		if session.Current && !session.ThisComputer {
			t.Error("the browser was used here before")
		}
	}
}

// The page warns before "Sign out all others" exactly when it switches the automatic
// sign-in off.
func TestTheListTellsWhetherTheOthersIncludeThisComputer(t *testing.T) {
	for name, test := range map[string]struct {
		prepare func(home string)
		caller  func(*authServer) *testBrowser
		want    bool
	}{
		"only a phone besides this computer": {
			caller: func(s *authServer) *testBrowser { s.phone("192.168.1.20").signIn(); return s.here().signIn() },
		},
		"on a phone, nobody signed in here": {
			caller: func(s *authServer) *testBrowser { return s.phone("192.168.1.20").signIn() },
			want:   true,
		},
		"on a phone": {
			caller: func(s *authServer) *testBrowser { s.here().signIn(); return s.phone("192.168.1.20").signIn() },
			want:   true,
		},
		"sign-ins from before the update": {
			prepare: func(home string) {
				key := strings.Repeat("A", 43)
				if err := os.WriteFile(filepath.Join(home, browsersession.SharedKeyFileName), []byte(key), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			caller: func(s *authServer) *testBrowser { return s.here().signIn() },
			want:   true,
		},
		"another browser on this computer": {
			caller: func(s *authServer) *testBrowser { s.here().signIn(); return s.here().signIn() },
			want:   true,
		},
		"used here before, now somewhere else": {
			caller: func(s *authServer) *testBrowser {
				browser := s.here().signIn()
				browser.forwardedFor = "192.168.1.30"
				return browser
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := newAuthServer(t)
			if test.prepare != nil {
				test.prepare(server.home)
				server.restart()
			}
			caller := test.caller(server)
			list := caller.list()
			if !list.AutoSignIn {
				t.Fatal("the automatic sign-in is already off")
			}
			if list.OthersIncludeThisComputer != test.want {
				t.Errorf("the page is told %v, want %v", list.OthersIncludeThisComputer, test.want)
			}
			caller.want(http.StatusOK, http.MethodPost, "/api/auth/sessions/sign-out-others", "")
			if off := !caller.list().AutoSignIn; off != test.want {
				t.Errorf("switched off: %v, want %v", off, test.want)
			}
		})
	}
}
