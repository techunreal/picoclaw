package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/web/backend/relaunch"
)

type fakeSuccessor struct{ result chan error }

func (f fakeSuccessor) HandOver() error { return <-f.result }

func restartRequest(t *testing.T, mux *http.ServeMux, method string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, "/api/system/launcher/restart", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return rec.Code, body
}

func TestRestartIsRefusedWithoutControl(t *testing.T) {
	h := NewHandler(filepath.Join(t.TempDir(), "config.json"))
	mux := http.NewServeMux()
	h.registerLauncherConfigRoutes(mux)
	if code, _ := restartRequest(t, mux, http.MethodPost); code != http.StatusNotImplemented {
		t.Fatalf("status = %d", code)
	}
}

func TestRestartSteps(t *testing.T) {
	t.Setenv("PICOCLAW_HOME", t.TempDir())
	h := NewHandler(filepath.Join(t.TempDir(), "config.json"))
	h.restart.retryDelay = time.Millisecond
	mux := http.NewServeMux()
	h.registerLauncherConfigRoutes(mux)

	events := make(chan string, 20)
	reopenErrors := 2
	h.SetLauncherControl(LauncherControl{
		Release: func() { events <- "release" },
		Reopen: func() error {
			if reopenErrors--; reopenErrors >= 0 {
				return errors.New("port still busy")
			}
			events <- "reopen"
			return nil
		},
	})
	h.restart.exit = func() { events <- "exit" }

	// The new launcher does not get ready: nothing is closed.
	h.restart.start = func(int, bool) (launcherSuccessor, relaunch.Plan, error) {
		return nil, relaunch.Plan{}, errors.New("bad settings")
	}
	code, body := restartRequest(t, mux, http.MethodPost)
	if code != http.StatusInternalServerError || !strings.Contains(body["error"].(string), "keeps running: bad settings") {
		t.Fatalf("status = %d, %v", code, body)
	}
	if len(events) != 0 {
		t.Fatalf("the page was closed: %s", <-events)
	}

	// It fails after the page was closed: the page comes back with the reason.
	successor := fakeSuccessor{make(chan error)}
	h.restart.start = func(int, bool) (launcherSuccessor, relaunch.Plan, error) {
		return successor, relaunch.Plan{Port: 18802}, nil
	}
	code, started := restartRequest(t, mux, http.MethodPost)
	if code != http.StatusOK || started["port"] != 18802.0 || started["instance"] != h.restart.instance {
		t.Fatalf("status = %d, %v", code, started)
	}
	if event := <-events; event != "release" {
		t.Fatalf("event = %q", event)
	}
	if code, _ = restartRequest(t, mux, http.MethodPost); code != http.StatusConflict {
		t.Fatalf("second click: %d", code)
	}
	if _, body = restartRequest(t, mux, http.MethodGet); body["restarting"] != true {
		t.Fatalf("status = %v", body)
	}
	successor.result <- errors.New("no page")
	if event := <-events; event != "reopen" {
		t.Fatalf("event = %q", event)
	}
	for body["restarting"] == true {
		time.Sleep(time.Millisecond)
		_, body = restartRequest(t, mux, http.MethodGet)
	}
	if body["error"] != "no page" || body["instance"] != started["instance"] {
		t.Fatalf("status = %v", body)
	}

	// It works: this launcher ends.
	if code, _ = restartRequest(t, mux, http.MethodPost); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	successor.result <- nil
	if first, second := <-events, <-events; first != "release" || second != "exit" {
		t.Fatalf("events = %q, %q", first, second)
	}
}
