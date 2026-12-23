package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/memory"
	ppid "github.com/sipeed/picoclaw/pkg/pid"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/seahorse"
	"github.com/sipeed/picoclaw/pkg/session"
)

const deletedWord = "QXWJQKXWQJ"

// deletionEnv is a home folder with main and research, whose chats share the database
// of main.
type deletionEnv struct {
	t          *testing.T
	home       string
	configPath string
	mux        *http.ServeMux
}

func newDeletionEnv(t *testing.T) *deletionEnv {
	t.Helper()
	resetGatewayTestState(t)
	gateway.mu.Lock()
	previousCmd, previousPID := gateway.cmd, gateway.pidData
	gateway.cmd, gateway.pidData = nil, nil
	gateway.mu.Unlock()
	t.Cleanup(func() {
		gateway.mu.Lock()
		defer gateway.mu.Unlock()
		gateway.cmd, gateway.pidData = previousCmd, previousPID
	})
	home := os.Getenv("PICOCLAW_HOME")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(home, "workspace")
	cfg.Agents.List = []config.AgentConfig{{ID: "main", Default: true}, {ID: "research"}}
	configPath := filepath.Join(home, "config.json")
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	return &deletionEnv{t: t, home: home, configPath: configPath, mux: mux}
}

func (e *deletionEnv) sessionsDir(agentID string) string {
	if agentID == "main" {
		return filepath.Join(e.home, "workspace", "sessions")
	}
	return filepath.Join(e.home, "agents", agentID, "sessions")
}

func chatKey(agentID, chatID string) string {
	return session.BuildOpaqueSessionKey("test:" + agentID + ":" + chatID)
}

// addSession stores a session in the files of its agent and in the shared database.
func (e *deletionEnv) addSession(agentID, key string, scope *session.SessionScope, text string) {
	e.t.Helper()
	store, err := memory.NewJSONLStore(e.sessionsDir(agentID))
	if err != nil {
		e.t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.AddFullMessage(ctx, key, providers.Message{Role: "user", Content: text}); err != nil {
		e.t.Fatal(err)
	}
	if scope != nil {
		raw, _ := json.Marshal(scope)
		if err := store.UpsertSessionMeta(ctx, key, raw, []string{"agent:" + agentID + ":main"}); err != nil {
			e.t.Fatal(err)
		}
	}
	e.addToDatabase(key, text)
}

func (e *deletionEnv) addToDatabase(key, text string) {
	e.t.Helper()
	engine, err := seahorse.NewEngine(seahorse.Config{
		DBPath: filepath.Join(e.sessionsDir("main"), seahorse.DatabaseFile),
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	defer engine.Close()
	if _, err := engine.Ingest(context.Background(), key, []seahorse.Message{{Role: "user", Content: text}}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *deletionEnv) addChat(agentID, chatID, text string) string {
	key := chatKey(agentID, chatID)
	e.addSession(agentID, key, &session.SessionScope{
		Version: session.ScopeVersionV1, AgentID: agentID, Channel: "pico",
		Dimensions: []string{"chat"}, Values: map[string]string{"chat": "direct:pico:" + chatID},
	}, text)
	return key
}

func (e *deletionEnv) request(method, path string, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

// filesWith lists the files below the home folder that contain text.
func (e *deletionEnv) filesWith(text string) []string {
	e.t.Helper()
	var found []string
	err := filepath.WalkDir(e.home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte(text)) {
			rel, _ := filepath.Rel(e.home, path)
			found = append(found, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return found
}

// fakeGateway makes the launcher believe that a gateway runs.
func (e *deletionEnv) fakeGateway(handler http.HandlerFunc) {
	e.t.Helper()
	server := httptest.NewServer(handler)
	e.t.Cleanup(server.Close)
	address, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(address.Port())
	cfg, err := config.LoadConfig(e.configPath)
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.Gateway.Host, cfg.Gateway.Port = "127.0.0.1", port
	if err := config.SaveConfig(e.configPath, cfg); err != nil {
		e.t.Fatal(err)
	}
	gatewayProcessMatcher = func(int) (bool, bool) { return true, true }
	writeTestPidFile(e.t, ppid.PidFileData{PID: os.Getpid(), Token: "token", Host: "127.0.0.1", Port: port})
}

func TestDeleteChatRemovesItsTextEverywhere(t *testing.T) {
	e := newDeletionEnv(t)
	e.addChat("main", "kept", "ordinary words")
	e.addChat("research", "other", "ordinary words")
	// Two agents answered in this chat.
	e.addChat("main", "gone", deletedWord+" main")
	e.addChat("research", "gone", deletedWord+" research")
	// Files and database records of older versions.
	e.addSession("main", legacyPicoSessionPrefix+"gone", nil, deletedWord+" legacy")
	legacy := filepath.Join(e.sessionsDir("main"), sanitizeSessionKey(legacyPicoSessionPrefix+"gone")+".json.migrated")
	if err := os.WriteFile(legacy, []byte(`{"key":"`+legacyPicoSessionPrefix+`gone","messages":[{"content":"`+deletedWord+`"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Every chat lists the main session as an alias, but it belongs to none of them.
	e.addToDatabase("agent:main:main", "shared words")

	if rec := e.request(http.MethodDelete, "/api/sessions/gone", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if found := e.filesWith(deletedWord); len(found) > 0 {
		t.Errorf("deleted text is still in %v", found)
	}
	for text, want := range map[string]int{"ordinary words": 3, "shared words": 1} {
		if found := e.filesWith(text); len(found) != want {
			t.Errorf("%q is in %v, want %d files", text, found, want)
		}
	}
	if rec := e.request(http.MethodDelete, "/api/sessions/gone", ""); rec.Code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", rec.Code)
	}
}

func TestDeleteChatAsksTheGatewayFirst(t *testing.T) {
	e := newDeletionEnv(t)
	key := e.addChat("main", "gone", deletedWord)
	before := len(e.filesWith(deletedWord))
	busy := true
	var asked []string
	e.fakeGateway(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sessions/forget" || r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var request struct{ Keys []string }
		_ = json.NewDecoder(r.Body).Decode(&request)
		asked = request.Keys
		if busy {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "still_running", "error": "still busy"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	rec := e.request(http.MethodDelete, "/api/sessions/gone", "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "still busy") {
		t.Errorf("answer = %d %s, want the refusal of the gateway", rec.Code, rec.Body)
	}
	if got := len(e.filesWith(deletedWord)); got != before {
		t.Errorf("the text is in %d files after a refusal, want %d", got, before)
	}
	if len(asked) != 1 || asked[0] != key {
		t.Errorf("asked for %v, want %s", asked, key)
	}
	busy = false
	if rec := e.request(http.MethodDelete, "/api/sessions/gone", ""); rec.Code != http.StatusNoContent {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
	if found := e.filesWith(deletedWord); len(found) > 0 {
		t.Errorf("deleted text is still in %v", found)
	}
}

func TestDeleteChatWaitsForAStartingGateway(t *testing.T) {
	e := newDeletionEnv(t)
	e.addChat("main", "gone", deletedWord)
	writeTestPidFile(t, ppid.PidFileData{PID: os.Getpid(), Token: "token", Host: "127.0.0.1", Port: 1})
	gatewayProcessMatcher = func(int) (bool, bool) { return false, false }
	gatewayHealthGet = func(string, time.Duration) (*http.Response, error) { return nil, os.ErrDeadlineExceeded }
	if rec := e.request(http.MethodDelete, "/api/sessions/gone", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d: %s", rec.Code, rec.Body)
	}
	if len(e.filesWith(deletedWord)) == 0 {
		t.Error("the chat was deleted although the gateway may still hold it")
	}
}
