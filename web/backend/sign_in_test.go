package main

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/web/backend/browsersession"
	"github.com/sipeed/picoclaw/web/backend/middleware"
)

// forgetCookies makes the client another browser.
func (l *testLauncher) forgetCookies() {
	l.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		l.t.Fatal(err)
	}
	l.client.Jar = jar
}

func (l *testLauncher) opened() []string {
	text, _ := os.ReadFile(filepath.Join(filepath.Dir(l.home), "opened.txt"))
	return strings.Fields(string(text))
}

// waitForOpened returns the address that was opened last. The page is there before.
func (l *testLauncher) waitForOpened(count int) string {
	l.t.Helper()
	for deadline := time.Now().Add(restartPatience); ; time.Sleep(20 * time.Millisecond) {
		opened := l.opened()
		if len(opened) == count {
			return opened[count-1]
		}
		if len(opened) > count || time.Now().After(deadline) {
			l.t.Fatalf("opened %v, want %d pages", opened, count)
		}
	}
}

// follow opens an address like the browser and returns where it ends.
func (l *testLauncher) follow(address string) string {
	l.t.Helper()
	// Cookies belong to one name, and the other requests use this one.
	resp, err := l.client.Get(strings.Replace(address, "//localhost:", "//127.0.0.1:", 1))
	if err != nil {
		l.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Request.URL.Path
}

func (l *testLauncher) signedIn(port int) bool {
	got, err := l.status(port)
	return err == nil && got.code == http.StatusOK
}

func TestAfterSigningOutEverywhereTheLauncherAsksForThePassword(t *testing.T) {
	port := freePort(t)
	l := newTestLauncher(t, port)
	open := func() string {
		t.Helper()
		before := len(l.opened())
		l.start(port)
		return l.waitForOpened(before + 1)
	}
	if address := open(); !strings.HasSuffix(address, "/launcher-setup") {
		t.Fatalf("the first start opens %s", address)
	}
	l.setPassword(port)
	l.stop()

	l.forgetCookies()
	link := open()
	if page := l.follow(link); page != "/" || !l.signedIn(port) {
		t.Fatalf("the launcher does not sign in its own browser: %s", page)
	}
	l.post(port, "/api/auth/sessions/sign-out-all", "", http.StatusOK)
	if page := l.follow(link); page != "/launcher-login" || l.signedIn(port) {
		t.Errorf("after signing out the link of this start leads to %s", page)
	}
	l.stop()

	if page := l.follow(open()); page != "/launcher-login" || l.signedIn(port) {
		t.Errorf("after closing and opening PicoClaw the browser gets %s", page)
	}
	l.signIn(port)
	l.stop()

	l.forgetCookies()
	if page := l.follow(open()); page != "/" || !l.signedIn(port) {
		t.Errorf("after signing in with the password again: %s", page)
	}
}

func TestUpdateFromTheSharedKey(t *testing.T) {
	port := freePort(t)
	l := startTestLauncher(t, port, "-port", strconv.Itoa(port))
	l.stop()
	// The folder as 0.1.69 leaves it.
	key := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	if err := os.Remove(filepath.Join(l.home, browsersession.FileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.home, browsersession.SharedKeyFileName), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}

	l.start(port, "-no-browser")
	l.forgetCookies()
	if l.signedIn(port) {
		t.Fatal("signed in without a cookie")
	}
	address, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d/", port))
	l.client.Jar.SetCookies(address, []*http.Cookie{{Name: middleware.LauncherDashboardCookieName, Value: key, Path: "/"}})
	if !l.signedIn(port) {
		t.Fatal("the update signed the browser out")
	}
	for _, cookie := range l.client.Jar.Cookies(address) {
		if cookie.Value == key {
			t.Error("the browser still has the shared key")
		}
	}
	before, _ := l.status(port)
	l.post(port, "/api/system/launcher/restart", "", http.StatusOK)
	l.waitForStatus(port, func(s restartStatus) bool { return s.code == http.StatusOK && s.Instance != before.Instance })
}
