package integrationtools

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/logger"
)

// captureLog returns a function that reads everything logged so far, at every level.
func captureLog(t *testing.T) func() string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gateway.log")
	level := logger.GetLevel()
	logger.SetLevel(logger.DEBUG)
	if err := logger.EnableFileLogging(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		logger.DisableFileLogging()
		logger.SetLevel(level)
	})
	return func() string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func textResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: req,
	}
}

func allSearchProviders(client *http.Client) map[string]SearchProvider {
	keys := NewAPIKeyPool([]string{"key"})
	return map[string]SearchProvider{
		"sogou":        &SogouSearchProvider{client: client},
		"duckduckgo":   &DuckDuckGoSearchProvider{client: client},
		"gemini":       &GeminiSearchProvider{apiKey: "key", model: "m", client: client},
		"brave":        &BraveSearchProvider{keyPool: keys, client: client},
		"tavily":       &TavilySearchProvider{keyPool: keys, client: client},
		"kagi":         &KagiSearchProvider{keyPool: keys, client: client},
		"perplexity":   &PerplexitySearchProvider{keyPool: keys, client: client},
		"searxng":      &SearXNGSearchProvider{baseURL: "http://searx.test", client: client},
		"glm_search":   &GLMSearchProvider{apiKey: "key", baseURL: "http://glm.test", client: client},
		"baidu_search": &BaiduSearchProvider{apiKey: "key", baseURL: "http://baidu.test", client: client},
	}
}

func TestSearchFailuresDoNotLogTheQuery(t *testing.T) {
	const query = "SECRETQUERY about something"
	failures := map[string]struct {
		respond roundTripFunc
		wantLog string
	}{
		"connection error": {func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection was closed")}
		}, "connection was closed"},
		"error that repeats the URL": {func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("bad address " + req.URL.String() + " SECRETQUERY")
		}, "request failed"},
		"status with the query in the body": {func(req *http.Request) (*http.Response, error) {
			return textResponse(req, 500, `{"error":"cannot search SECRETQUERY"}`), nil
		}, "500"},
		"unreadable answer": {func(req *http.Request) (*http.Response, error) {
			return textResponse(req, 200, `SECRETQUERY`), nil
		}, ""},
		"empty answer": {func(req *http.Request) (*http.Response, error) {
			return textResponse(req, 200, `{"query":{"original":"SECRETQUERY"}}`), nil
		}, ""},
	}
	names := allSearchProviders(nil)
	if len(names) != len(knownWebSearchProviders) {
		t.Fatalf("%d providers tested, %d exist", len(names), len(knownWebSearchProviders))
	}
	for failure, tc := range failures {
		for name := range names {
			t.Run(failure+"/"+name, func(t *testing.T) {
				resetDDGForTest(t)
				readLog := captureLog(t)
				candidates := []searchCandidate{{
					name: name, maxResults: 5,
					provider: allSearchProviders(&http.Client{Transport: tc.respond})[name],
				}}
				tool := &WebSearchTool{candidateResolver: func(string) []searchCandidate { return candidates }}
				result := tool.Execute(context.Background(), map[string]any{"query": query})
				if !result.IsError {
					t.Fatalf("result = %+v, want an error", result)
				}
				log := readLog()
				if strings.Contains(log, "SECRETQUERY") {
					t.Errorf("the query was logged:\n%s", log)
				}
				if !strings.Contains(log, tc.wantLog) || !strings.Contains(log, name) {
					t.Errorf("the log does not explain the failure (%q, %q):\n%s", name, tc.wantLog, log)
				}
				// The registry logs this text for a failed tool.
				if result.LogError == "" || strings.Contains(result.LogError, "SECRETQUERY") {
					t.Errorf("LogError = %q, want a text without the query", result.LogError)
				}
			})
		}
	}
}

func TestWebFetchFailuresDoNotLogTheURL(t *testing.T) {
	for name, tc := range map[string]struct {
		url     string
		respond roundTripFunc
	}{
		"connection error": {"https://example.com/find?q=SECRETQUERY", func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection was closed")}
		}},
		"invalid URL": {"https://example.com/%zz?q=SECRETQUERY", nil},
		"challenge, then connection error": {
			"https://example.com/find?q=SECRETQUERY",
			func(req *http.Request) (*http.Response, error) {
				if !strings.HasPrefix(req.UserAgent(), "Mozilla") {
					return nil, errors.New("closed " + req.URL.String())
				}
				resp := textResponse(req, 403, "")
				resp.Header.Set("Cf-Mitigated", "challenge")
				return resp, nil
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			readLog := captureLog(t)
			tool, err := NewWebFetchTool(1000, "plaintext", 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			tool.client = &http.Client{Transport: tc.respond}
			result := tool.Execute(context.Background(), map[string]any{"url": tc.url})
			if !result.IsError || result.LogError == "" {
				t.Fatalf("result = %+v, want an error with LogError", result)
			}
			if text := readLog() + result.LogError; strings.Contains(text, "SECRETQUERY") {
				t.Errorf("the URL was logged:\n%s", text)
			}
		})
	}
}
