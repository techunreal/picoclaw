package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/web/backend/dashboardauth"
	"github.com/sipeed/picoclaw/web/backend/launcherconfig"
)

// The restart tests run this test program as a real launcher: own folder, own ports,
// no gateway, no browser and no tray icon.
const (
	envTestLauncher = "PICOCLAW_TEST_LAUNCHER"
	restartPatience = 90 * time.Second
)

func TestMain(m *testing.M) {
	if folder := os.Getenv(envTestLauncher); folder != "" {
		_ = os.WriteFile(filepath.Join(folder, fmt.Sprintf("launcher-%d.pid", os.Getpid())), nil, 0o600)
		openURL = func(url string) error {
			file, err := os.OpenFile(filepath.Join(folder, "opened.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			defer file.Close()
			_, err = fmt.Fprintln(file, url)
			return err
		}
		go func() {
			for {
				if _, err := os.Stat(filepath.Join(folder, "stop")); err == nil {
					os.Exit(0)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}()
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type testLauncher struct {
	t      *testing.T
	home   string
	client *http.Client
	first  *exec.Cmd
}

const testLauncherPassword = "only-for-this-test"

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startTestLauncher starts a launcher whose folder is known only from PICOCLAW_HOME.
//
// Without -port the port comes from the saved launcher settings.
func startTestLauncher(t *testing.T, port int, args ...string) *testLauncher {
	t.Helper()
	l := newTestLauncher(t, port)
	l.start(port, append([]string{"-no-browser"}, args...)...)
	l.setPassword(port)
	l.signIn(port)
	return l
}

func newTestLauncher(t *testing.T, port int) *testLauncher {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	l := &testLauncher{
		t: t, home: filepath.Join(folder, "home"),
		client: &http.Client{Jar: jar, Timeout: restartPatience, Transport: &http.Transport{DisableKeepAlives: true}},
	}
	if err = os.Mkdir(l.home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err = config.SaveConfig(filepath.Join(l.home, "config.json"), config.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	l.savePort(port)
	t.Cleanup(func() {
		l.stop()
		if t.Failed() {
			text, _ := os.ReadFile(filepath.Join(folder, "output.txt"))
			t.Logf("launcher: %s", text)
		}
	})
	return l
}

func (l *testLauncher) start(port int, args ...string) {
	t, folder := l.t, filepath.Dir(l.home)
	t.Helper()
	_ = os.Remove(filepath.Join(folder, "stop"))
	l.first = exec.Command(os.Args[0], append([]string{"-console"}, args...)...)
	l.first.Dir = folder
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "PICOCLAW_") {
			l.first.Env = append(l.first.Env, entry)
		}
	}
	l.first.Env = append(l.first.Env, envTestLauncher+"="+folder, config.EnvHome+"="+l.home)
	// A file and no pipe: the next launcher can inherit it, and Wait would then wait
	// for that one too.
	output, err := os.OpenFile(filepath.Join(folder, "output.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	l.first.Stdout, l.first.Stderr = output, output
	hideTestWindow(l.first)
	if err = l.first.Start(); err != nil {
		t.Fatal(err)
	}
	l.waitForPage(port)
}

// stop ends every launcher that used the folder.
func (l *testLauncher) stop() {
	folder := filepath.Dir(l.home)
	_ = os.WriteFile(filepath.Join(folder, "stop"), nil, 0o600)
	if l.first != nil {
		_ = l.first.Wait()
	}
	pids, _ := filepath.Glob(filepath.Join(folder, "launcher-*.pid"))
	for _, name := range pids {
		pid, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(name), "launcher-"), ".pid"))
		waitUntilGone(l.t, pid)
		_ = os.Remove(name)
	}
}

func (l *testLauncher) setPassword(port int) {
	l.t.Helper()
	l.post(port, "/api/auth/setup",
		fmt.Sprintf(`{"password":%q,"confirm":%q}`, testLauncherPassword, testLauncherPassword), http.StatusOK)
}

func (l *testLauncher) signIn(port int) {
	l.t.Helper()
	l.post(port, "/api/auth/login", fmt.Sprintf(`{"password":%q}`, testLauncherPassword), http.StatusOK)
}

func waitUntilGone(t *testing.T, pid int) {
	t.Helper()
	process, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	defer process.Release()
	if runtime.GOOS == "windows" {
		_, _ = process.Wait()
		return
	}
	for deadline := time.Now().Add(restartPatience); process.Signal(syscall.Signal(0)) == nil; {
		if time.Now().After(deadline) {
			t.Errorf("launcher %d still runs", pid)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (l *testLauncher) waitForPage(port int) {
	l.t.Helper()
	for deadline := time.Now().Add(restartPatience); ; time.Sleep(50 * time.Millisecond) {
		resp, err := l.client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/auth/status", port))
		if err == nil {
			resp.Body.Close()
			return
		}
		if time.Now().After(deadline) {
			l.t.Fatalf("no launcher on port %d: %v", port, err)
		}
	}
}

func (l *testLauncher) post(port int, path, body string, want int) string {
	l.t.Helper()
	resp, err := l.client.Post(fmt.Sprintf("http://127.0.0.1:%d%s", port, path), "application/json", strings.NewReader(body))
	if err != nil {
		l.t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		l.t.Fatalf("POST %s: %d %s", path, resp.StatusCode, answer)
	}
	return string(answer)
}

type restartStatus struct {
	Instance   string `json:"instance"`
	Restarting bool   `json:"restarting"`
	Error      string `json:"error"`
	code       int
}

func (l *testLauncher) status(port int) (restartStatus, error) {
	var got restartStatus
	resp, err := l.client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/system/launcher/restart", port))
	if err != nil {
		return got, err
	}
	defer resp.Body.Close()
	got.code = resp.StatusCode
	return got, json.NewDecoder(resp.Body).Decode(&got)
}

// waitForStatus is what the page does: it asks until the answer it needs is there.
func (l *testLauncher) waitForStatus(port int, done func(restartStatus) bool) restartStatus {
	l.t.Helper()
	for deadline := time.Now().Add(restartPatience); ; time.Sleep(50 * time.Millisecond) {
		got, err := l.status(port)
		if err == nil && done(got) {
			return got
		}
		if time.Now().After(deadline) {
			l.t.Fatalf("still %+v, %v", got, err)
		}
	}
}

func (l *testLauncher) savePort(port int) {
	l.t.Helper()
	cfg := launcherconfig.Default()
	cfg.Port = port
	if err := launcherconfig.Save(launcherconfig.PathForAppConfig(filepath.Join(l.home, "config.json")), cfg); err != nil {
		l.t.Fatal(err)
	}
}

func (l *testLauncher) pids() int {
	names, _ := filepath.Glob(filepath.Join(filepath.Dir(l.home), "launcher-*.pid"))
	return len(names)
}

func TestRestartKeepsPortAndFolder(t *testing.T) {
	port := freePort(t)
	l := startTestLauncher(t, port, "-port", strconv.Itoa(port))
	l.savePort(freePort(t)) // the option is stronger than the saved port
	before, err := l.status(port)
	if err != nil {
		t.Fatal(err)
	}
	if answer := l.post(port, "/api/system/launcher/restart", "", http.StatusOK); !strings.Contains(answer, before.Instance) ||
		!strings.Contains(answer, fmt.Sprintf(`"port":%d`, port)) {
		t.Errorf("answer = %s", answer)
	}
	// The cookie is only valid with the list of sign-ins in the same folder.
	after := l.waitForStatus(port, func(s restartStatus) bool { return s.Instance != "" && s.Instance != before.Instance })
	if after.code != http.StatusOK || after.Restarting || after.Error != "" {
		t.Errorf("after = %+v", after)
	}
	if err := l.first.Wait(); err != nil {
		t.Errorf("the old launcher ended with %v", err)
	}
	if n := l.pids(); n != 2 {
		t.Errorf("%d launchers used the folder, want 2", n)
	}
}

// The page that asked for the restart is still open and goes on by itself. The second
// restart gives the launcher of the first one time to open a page.
func TestRestartOpensNoOtherPage(t *testing.T) {
	port := freePort(t)
	l := newTestLauncher(t, port)
	l.start(port)
	l.setPassword(port)
	for range 2 {
		l.signIn(port)
		before, err := l.status(port)
		if err != nil {
			t.Fatal(err)
		}
		l.post(port, "/api/system/launcher/restart", "", http.StatusOK)
		l.waitForStatus(port, func(s restartStatus) bool { return s.Instance != "" && s.Instance != before.Instance })
	}
	if opened := l.opened(); len(opened) != 1 {
		t.Errorf("one start and two restarts opened %d pages: %v", len(opened), opened)
	}
	l.stop()
	l.start(port)
	l.waitForOpened(2)
}

func TestRestartMovesToTheSavedPort(t *testing.T) {
	port, next := freePort(t), freePort(t)
	l := startTestLauncher(t, port)
	l.savePort(next)
	before, _ := l.status(port)
	answer := l.post(port, "/api/system/launcher/restart", "", http.StatusOK)
	if !strings.Contains(answer, fmt.Sprintf(`"port":%d`, next)) || !strings.Contains(answer, `"this_computer_only":true`) {
		t.Errorf("answer = %s", answer)
	}
	l.waitForStatus(next, func(s restartStatus) bool { return s.code == http.StatusOK && s.Instance != before.Instance })
}

// A port that another program uses is noticed before anything is closed.
func TestRestartToAPortInUse(t *testing.T) {
	port := freePort(t)
	l := startTestLauncher(t, port)
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	l.savePort(other.Addr().(*net.TCPAddr).Port)
	before, _ := l.status(port)
	answer := l.post(port, "/api/system/launcher/restart", "", http.StatusInternalServerError)
	if !strings.Contains(answer, "keeps running") || !strings.Contains(answer, "is used by another program") {
		t.Errorf("answer = %s", answer)
	}
	after, err := l.status(port)
	if err != nil || after.Instance != before.Instance || after.Restarting || after.Error == "" {
		t.Errorf("after = %+v, %v", after, err)
	}
}

// The new launcher fails when the old one has already closed its page.
func TestOldLauncherComesBack(t *testing.T) {
	port := freePort(t)
	l := startTestLauncher(t, port, "-port", strconv.Itoa(port))
	before, _ := l.status(port)
	// An old launcher token has to become the password, and the table for it is broken.
	settings := launcherconfig.PathForAppConfig(filepath.Join(l.home, "config.json"))
	good, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(good), "{", `{"launcher_token": "old-token",`, 1)
	if err = os.WriteFile(settings, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(l.home, dashboardauth.DBFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"ALTER TABLE dashboard_credentials RENAME TO kept", "CREATE TABLE dashboard_credentials (broken TEXT)",
	} {
		if _, err = db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	l.post(port, "/api/system/launcher/restart", "", http.StatusOK)
	after := l.waitForStatus(port, func(s restartStatus) bool { return s.Error != "" })
	if after.Instance != before.Instance || after.Restarting || !strings.Contains(after.Error, "Failed to migrate legacy launcher token") {
		t.Errorf("after = %+v", after)
	}
	// The button works again once the reason is gone.
	for _, statement := range []string{
		"DROP TABLE dashboard_credentials", "ALTER TABLE kept RENAME TO dashboard_credentials",
	} {
		if _, err = db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(settings, good, 0o600); err != nil {
		t.Fatal(err)
	}
	l.post(port, "/api/system/launcher/restart", "", http.StatusOK)
	l.waitForPageOfAnotherLauncher(port)
}

func (l *testLauncher) waitForPageOfAnotherLauncher(port int) {
	l.t.Helper()
	if err := l.first.Wait(); err != nil {
		l.t.Errorf("the old launcher ended with %v", err)
	}
	l.waitForPage(port)
}

// The whole launcher, opened like on a phone: plain HTTP and an address in the local
// network, so there is an Origin but no Sec-Fetch header. It really listens only on
// this computer, because Windows asks about the firewall for every new test program.
func TestLauncherInTheLocalNetwork(t *testing.T) {
	port := freePort(t)
	l := startTestLauncher(t, port, "-port", strconv.Itoa(port))
	const host = "192.168.1.20"
	send := func(origin, path, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = fmt.Sprintf("%s:%d", host, port)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		resp, err := l.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		text, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(text)
	}
	// With no-referrer, browsers send "Origin: null" for some requests of the own page.
	page, err := l.client.Get(fmt.Sprintf("http://127.0.0.1:%d/launcher-login", port))
	if err != nil {
		t.Fatal(err)
	}
	page.Body.Close()
	if got := page.Header.Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("Referrer-Policy = %q", got)
	}
	if code, _ := send("null", "/api/pico/setup", ""); code != http.StatusForbidden {
		t.Errorf("Origin null: %d", code)
	}
	own := fmt.Sprintf("http://%s:%d", host, port)
	if code, text := send(own, "/api/auth/login", `{"password":"only-for-this-test"}`); code != http.StatusOK {
		t.Fatalf("login: %d %s", code, text)
	}
	if code, text := send(own, "/api/pico/setup", ""); code != http.StatusOK {
		t.Errorf("own page: %d %s", code, text)
	}
	foreign := fmt.Sprintf("http://%s:%d", host, port+1)
	if code, text := send(foreign, "/api/pico/setup", ""); code != http.StatusForbidden || !strings.Contains(text, foreign) {
		t.Errorf("a page on another port: %d %s", code, text)
	}
}
