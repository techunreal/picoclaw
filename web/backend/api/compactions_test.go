package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/seahorse"
)

func TestChatShowsSummariesWhereTheyWereMade(t *testing.T) {
	configPath, cleanup := setupOAuthTestEnv(t)
	defer cleanup()
	dir := sessionsTestDir(t, configPath)
	store, err := memory.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := legacyPicoSessionPrefix + "long"
	start := time.Now().Add(-time.Hour).Truncate(time.Second)
	at := func(seconds float64) time.Time { return start.Add(time.Duration(seconds * float64(time.Second))) }
	var stored []seahorse.Message
	for i, content := range []string{"one", "1", "two", "2", "three", "3"} {
		role := []string{"user", "assistant"}[i%2]
		created := at(10*float64(i) + 0.7)
		if err := store.AddFullMessage(t.Context(), key, providers.Message{Role: role, Content: content, CreatedAt: &created}); err != nil {
			t.Fatal(err)
		}
		stored = append(stored, seahorse.Message{Role: role, Content: content, TokenCount: 1, CreatedAt: created})
	}
	engine, err := seahorse.NewEngine(seahorse.Config{DBPath: filepath.Join(dir, seahorse.DatabaseFile)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Ingest(t.Context(), key, stored); err != nil {
		t.Fatal(err)
	}
	// The first one was made in the second in which the user asked, before the answer.
	for i, seconds := range []float64{20.9, 45} {
		if _, err := engine.Summarize(t.Context(), key, seahorse.SummaryInput{
			ID: fmt.Sprintf("s%d", i), CreatedAt: at(seconds), Positions: []int{i}, Content: fmt.Sprintf("text %d", i),
			TokensBefore: 43000, TokensAfter: 17000, LeftOut: i,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	// The old context manager keeps its summaries with the chat.
	if err := store.AddCompaction(t.Context(), key, memory.Compaction{
		ID: "old", CreatedAt: at(55), Summary: "text old", Ranges: [][2]int{{0, 1}}, TokensBefore: 9, TokensAfter: 5,
	}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions/long", nil))
	var detail struct{ Messages []sessionChatMessage }
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	var got []string
	for _, msg := range detail.Messages {
		for _, c := range msg.Compactions {
			got = append(got, fmt.Sprintf("%s: %s %s %d %d %d", msg.Content, c.ID, c.Summary, c.TokensBefore, c.TokensAfter, c.LeftOut))
		}
	}
	want := "two: s0 text 0 43000 17000 0|three: s1 text 1 43000 17000 1|3: old text old 9 5 0"
	if strings.Join(got, "|") != want {
		t.Errorf("summaries = %q, want %q", strings.Join(got, "|"), want)
	}
}
