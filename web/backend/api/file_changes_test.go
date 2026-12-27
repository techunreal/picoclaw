package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestChatShowsChangesBelowTheirAnswer(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	dir := sessionsTestDir(t, configPath)
	store, err := memory.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := legacyPicoSessionPrefix + "changes"
	start := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }
	for i, msg := range []providers.Message{
		{Role: "user", Content: "one"},
		{Role: "assistant", Content: "1"},
		{Role: "user", Content: "two"},
		{Role: "user", Content: "two, more"},
		{Role: "assistant", Content: "2"},
		{Role: "user", Content: "three"}, // the answer failed
		{Role: "user", Content: "four"},
		{Role: "assistant", Content: "4"},
	} {
		created := at(10 * i)
		msg.CreatedAt = &created
		if err := store.AddFullMessage(t.Context(), key, msg); err != nil {
			t.Fatal(err)
		}
	}
	var changes []agentfiles.Change
	for id, ended := range map[string]time.Time{
		"a": at(11), "b": at(40), "c": at(52), "running": {}, "before the chat": at(-5),
	} {
		changes = append(changes, agentfiles.Change{
			ID: id, Path: "memory/MEMORY.md", At: at(75), Answer: agentfiles.Answer{EndedAt: ended},
		})
	}
	data, _ := json.Marshal(map[string]any{"changes": changes})
	if err := os.WriteFile(agentfiles.ChangesPath(dir, sanitizeSessionKey(key)), data, 0o600); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions/changes", nil))
	var detail struct{ Messages []sessionChatMessage }
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	var got []string
	for _, msg := range detail.Messages {
		for _, change := range msg.FileChanges {
			got = append(got, fmt.Sprintf("%s: %s", msg.Content, change.ID))
		}
	}
	if want := "one: a|two, more: b|three: c|four: running"; strings.Join(got, "|") != want {
		t.Errorf("changes = %q, want %q", strings.Join(got, "|"), want)
	}

	// The list of chats is as before, and undoing needs the gateway.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	var list []sessionListItem
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Errorf("chats = %s, %v", rec.Body, err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sessions/changes/changes/a/undo", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("undo without a gateway = %d %s", rec.Code, rec.Body)
	}
}
