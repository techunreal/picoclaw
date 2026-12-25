package middleware

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sipeed/picoclaw/web/backend/browsersession"
)

const patience = 30 * time.Second

// signInServer is the launcher's stack with a chat behind the same kind of proxy, a
// request that never ends on its own and one that does not look at its context.
type signInServer struct {
	*httptest.Server
	signIns *SignIns
	home    string
	started chan string
	release chan struct{}
}

func newSignInServer(t *testing.T, prepare func(home string)) *signInServer {
	t.Helper()
	s := &signInServer{home: t.TempDir(), started: make(chan string, 10), release: make(chan struct{})}
	if prepare != nil {
		prepare(s.home)
	}
	s.signIns = &SignIns{Store: browsersession.Open(s.home)}

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			kind, text, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(kind, text); err != nil {
				return
			}
		}
	}))
	t.Cleanup(gateway.Close)
	target, _ := url.Parse(gateway.URL)

	mux := http.NewServeMux()
	mux.Handle("/pico/ws", &httputil.ReverseProxy{
		Rewrite:  func(r *httputil.ProxyRequest) { r.SetURL(target) },
		ErrorLog: nil,
	})
	mux.HandleFunc("/api/waits", func(_ http.ResponseWriter, r *http.Request) {
		s.started <- "waits"
		<-r.Context().Done()
	})
	mux.HandleFunc("/api/stubborn", func(w http.ResponseWriter, _ *http.Request) {
		s.started <- "stubborn"
		<-s.release
		_, _ = w.Write([]byte(strings.Repeat("secret ", 10000)))
	})
	mux.HandleFunc("/api/ok", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("/api/sign-out-all", func(w http.ResponseWriter, r *http.Request) {
		caller, _ := browsersession.CallerOf(r.Context())
		_ = s.signIns.Store.SignOutAll(caller)
		_, _ = w.Write([]byte("done"))
	})
	s.Server = httptest.NewServer(Recoverer(Logger(LauncherDashboardAuth(
		LauncherDashboardAuthConfig{SignIns: s.signIns}, mux))))
	t.Cleanup(s.Close)
	return s
}

type browser struct {
	t      *testing.T
	server *signInServer
	client *http.Client
	agent  string
	id     string
}

func (s *signInServer) browser(t *testing.T, agent string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{t: t, server: s, agent: agent, client: &http.Client{Jar: jar, Timeout: patience}}
}

func (b *browser) signIn() *browser {
	b.t.Helper()
	session, keys := b.server.signIns.Store.SignIn(browsersession.Keys{}, browsersession.Client{Browser: b.agent})
	b.id = session.ID
	b.setCookie(keys.Session)
	return b
}

func (b *browser) setCookie(key string) {
	address, _ := url.Parse(b.server.URL)
	b.client.Jar.SetCookies(address, []*http.Cookie{{Name: LauncherDashboardCookieName, Value: key, Path: "/"}})
}

func (b *browser) get(path string) (int, string, error) {
	req, _ := http.NewRequest(http.MethodGet, b.server.URL+path, nil)
	req.Header.Set("User-Agent", b.agent)
	resp, err := b.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(text), err
}

func (b *browser) chat() *websocket.Conn {
	b.t.Helper()
	dialer := websocket.Dialer{Jar: b.client.Jar}
	conn, resp, err := dialer.Dial("ws"+strings.TrimPrefix(b.server.URL, "http")+"/pico/ws", nil)
	if err != nil {
		b.t.Fatal(err)
	}
	resp.Body.Close()
	b.t.Cleanup(func() { conn.Close() })
	return conn
}

func echo(conn *websocket.Conn) error {
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(patience))
	_, _, err := conn.ReadMessage()
	return err
}

// waitForEnd returns nil once the other side has closed the connection.
func waitForEnd(conn *websocket.Conn) error {
	_ = conn.SetReadDeadline(time.Now().Add(patience))
	for {
		_, _, err := conn.ReadMessage()
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			return fmt.Errorf("still open: %w", err)
		}
		if err != nil {
			return nil
		}
	}
}

func TestSigningOutEndsWhatTheBrowserHasOpen(t *testing.T) {
	server := newSignInServer(t, nil)
	out, stays := server.browser(t, "out").signIn(), server.browser(t, "stays").signIn()
	outChat, staysChat := out.chat(), stays.chat()
	for _, conn := range []*websocket.Conn{outChat, staysChat} {
		if err := echo(conn); err != nil {
			t.Fatal(err)
		}
	}
	type result struct {
		path, text string
		err        error
	}
	results := make(chan result, 2)
	for _, path := range []string{"/api/waits", "/api/stubborn"} {
		go func() {
			_, text, err := out.get(path)
			results <- result{path, text, err}
		}()
	}
	<-server.started
	<-server.started

	if err := server.signIns.Store.SignOut(out.id, browsersession.Caller{}); err != nil {
		t.Fatal(err)
	}
	if err := waitForEnd(outChat); err != nil {
		t.Errorf("the chat of the browser that was signed out: %v", err)
	}
	close(server.release)
	for range 2 {
		if got := <-results; strings.Contains(got.text, "secret") {
			t.Errorf("%s was still answered: %d bytes, %v", got.path, len(got.text), got.err)
		}
	}
	if code, _, err := out.get("/api/ok"); code != http.StatusUnauthorized {
		t.Errorf("next request: %d, %v", code, err)
	}
	if err := echo(staysChat); err != nil {
		t.Errorf("the chat of the other browser ended: %v", err)
	}
	if code, text, err := stays.get("/api/ok"); code != http.StatusOK || text != "ok" {
		t.Errorf("the other browser: %d %q %v", code, text, err)
	}
}

func TestTheRequestThatSignsOutIsAnswered(t *testing.T) {
	server := newSignInServer(t, nil)
	me := server.browser(t, "me").signIn()
	chat := me.chat()
	if err := echo(chat); err != nil {
		t.Fatal(err)
	}
	if code, text, err := me.get("/api/sign-out-all"); code != http.StatusOK || text != "done" {
		t.Errorf("answer: %d %q %v", code, text, err)
	}
	if err := waitForEnd(chat); err != nil {
		t.Error(err)
	}
}

// The check and the start of a request are two steps.
func TestSigningOutWhileRequestsArrive(t *testing.T) {
	server := newSignInServer(t, nil)
	for range 20 {
		b := server.browser(t, "b").signIn()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if code, _, err := b.get("/api/waits"); code == http.StatusOK && err == nil {
					return // ended by the sign-out before anything was written
				}
			})
		}
		go func() {
			for range server.started {
			}
		}()
		_ = server.signIns.Store.SignOut(b.id, browsersession.Caller{})
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(patience / 2):
			t.Fatal("a request goes on without a sign-in")
		}
	}
}

func writeSharedKey(t *testing.T, home string) string {
	t.Helper()
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	if err := os.WriteFile(filepath.Join(home, browsersession.SharedKeyFileName), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAPageFromBeforeTheUpdateGetsOneSignIn(t *testing.T) {
	var key string
	server := newSignInServer(t, func(home string) { key = writeSharedKey(t, home) })
	const agent = "Mozilla/5.0 (Linux; Android 10; K) Chrome/140.0.0.0 Mobile Safari/537.36"
	b := server.browser(t, agent)
	b.setCookie(key)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			<-start
			if code, _, err := b.get("/api/ok"); code != http.StatusOK {
				t.Errorf("%d, %v", code, err)
			}
		})
	}
	close(start)
	wg.Wait()
	if list := server.signIns.Store.List().Sessions; len(list) != 1 {
		t.Errorf("%d entries for one browser", len(list))
	}
	address, _ := url.Parse(server.URL)
	names := map[string]string{}
	for _, cookie := range b.client.Jar.Cookies(address) {
		names[cookie.Name] = cookie.Value
	}
	if names[LauncherDashboardCookieName] == key || names[LauncherBrowserCookieName] == "" {
		t.Errorf("cookies after the exchange: %v", names)
	}
}

// Only the browser that PicoClaw opened may use the link, and not after a sign-out.
func TestTheLinkOfThisStartEndsWithTheSignOut(t *testing.T) {
	signIns := newTestSignIns(t)
	link := mustLocalAutoLogin(t, time.Hour)
	signIns.Store.OnAutoSignInOff(link.Revoke)
	h := LauncherDashboardAuth(LauncherDashboardAuthConfig{SignIns: signIns, LocalAutoLogin: link},
		http.NotFoundHandler())
	open := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, link.URLPath(), nil))
		return rec.Header().Get("Location")
	}
	session, _ := signIns.Store.SignIn(browsersession.Keys{}, browsersession.Client{ThisComputer: true})
	if err := signIns.Store.SignOutAll(browsersession.NewCaller(session)); err != nil {
		t.Fatal(err)
	}
	// Signing in here switches it on for the next start, not for the old link.
	signIns.Store.SignIn(browsersession.Keys{}, browsersession.Client{ThisComputer: true})
	if got := open(); got != "/launcher-login" {
		t.Errorf("after signing in again the old link leads to %s", got)
	}
}

func TestFromThisComputer(t *testing.T) {
	const own = "192.168.1.13"
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	for label, test := range map[string]struct {
		peer, host string
		header     string
		want       bool
	}{
		"localhost":               {"127.0.0.1", "localhost:18800", "", true},
		"IPv6":                    {"::1", "[::1]:18800", "", true},
		"own address":             {own, own + ":18800", "", true},
		"own name":                {own, strings.ToUpper(name) + ".local:18800", "", true},
		"phone":                   {"192.168.1.20", own + ":18800", "", false},
		"proxy on this computer":  {"127.0.0.1", "localhost:18800", "X-Forwarded-For", false},
		"tunnel on this computer": {"127.0.0.1", "pico.example.com", "", false},
		"claims to be localhost":  {"192.168.1.20", "localhost:18800", "", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey,
			net.Addr(&net.TCPAddr{IP: net.ParseIP(own), Port: 18800})))
		r.RemoteAddr, r.Host = net.JoinHostPort(test.peer, "50000"), test.host
		if test.header != "" {
			r.Header.Set(test.header, "192.168.1.20")
		}
		if got := fromThisComputer(r); got != test.want {
			t.Errorf("%s: %v, want %v", label, got, test.want)
		}
	}
}

func TestTheListShowsTheAddressBehindATrustedProxy(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "192.168.1.20")
	if got := (&SignIns{}).client(r).IP; got != "10.0.0.1" {
		t.Errorf("a proxy that nobody trusts was believed: %s", got)
	}
	if got := (&SignIns{TrustedProxyCIDRs: []string{"10.0.0.0/8"}}).client(r).IP; got != "192.168.1.20" {
		t.Errorf("address = %s", got)
	}
}
