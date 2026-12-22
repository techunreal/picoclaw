package integrationtools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/logger"
)

// searchOutcomes returns "provider outcome" for every logged search result.
func searchOutcomes(t *testing.T, log string) []string {
	t.Helper()
	var outcomes []string
	for line := range strings.Lines(log) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if entry["message"] != "Search result" {
			continue
		}
		outcomes = append(outcomes, entry["provider"].(string)+" "+entry["outcome"].(string))
		for _, field := range []string{"level", "component", "provider", "outcome", "time", "caller", "message"} {
			delete(entry, field)
		}
		if len(entry) > 0 {
			t.Errorf("unexpected fields in the log line: %v", entry)
		}
	}
	return outcomes
}

func TestSearchOutcomesAreLoggedAtWarnLevel(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		readLog := captureLog(t)
		logger.SetLevel(logger.WARN)
		server := &fakeDDG{respond: func(n int) (int, string) {
			switch n {
			case 1:
				return http.StatusOK, ddgFixture
			case 2:
				return http.StatusOK, "<html></html>"
			default:
				return http.StatusAccepted, ""
			}
		}}
		tool, _ := newDDGTestTool(server)
		for _, query := range []string{"SECRET one", "SECRET one", "SECRET two", "SECRET three", "SECRET four"} {
			searchFor(t.Context(), tool, query)
		}
		log := readLog()
		want := []string{
			"duckduckgo success",
			"duckduckgo cache",
			"duckduckgo empty", "fallback fallback",
			"duckduckgo blocked", "fallback fallback",
			// No request was sent here, so it must not count as another block.
			"duckduckgo cooldown", "fallback fallback",
		}
		if got := searchOutcomes(t, log); !slices.Equal(got, want) {
			t.Errorf("outcomes = %q, want %q", got, want)
		}
		if strings.Contains(log, "SECRET") {
			t.Errorf("a query was logged:\n%s", log)
		}
	})
}

func TestSearchOutcomesForOtherFailures(t *testing.T) {
	ddgBubble(t, func(t *testing.T) {
		readLog := captureLog(t)
		logger.SetLevel(logger.WARN)
		candidates := []searchCandidate{
			{name: "busy", provider: &stubSearchProvider{err: errSearchProviderBusy}, maxResults: 5},
			{name: "broken", provider: &stubSearchProvider{err: errors.New("SECRET")}, maxResults: 5},
		}
		tool := &WebSearchTool{candidateResolver: func(string) []searchCandidate { return candidates }}
		searchFor(t.Context(), tool, "SECRET")

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		searchFor(ctx, tool, "SECRET")
		if got, want := searchOutcomes(t, readLog()), []string{"busy busy", "broken error", "busy canceled"}; !slices.Equal(got, want) {
			t.Errorf("outcomes = %q, want %q", got, want)
		}
	})
}
