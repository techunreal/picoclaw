package outside_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/auth"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/anthropic_messages"
	"github.com/sipeed/picoclaw/pkg/providers/azure"
	"github.com/sipeed/picoclaw/pkg/tools"
)

const recordFile = "PICOCLAW_TEST_RECORD"

// The test program also stands in for the command line programs of two providers: it
// writes down what it was given.
func TestMain(m *testing.M) {
	if path := os.Getenv(recordFile); path != "" && !strings.HasSuffix(strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"), ".test") {
		input, _ := io.ReadAll(os.Stdin)
		data, _ := json.Marshal(append(os.Args[1:], string(input)))
		_ = os.WriteFile(path, data, 0o600)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

type recordingTransport struct{ bodies []string }

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	r.bodies = append(r.bodies, string(body))
	return &http.Response{
		StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"enough"}}`)),
		Header: http.Header{"Content-Type": {"application/json"}}, Request: req,
	}, nil
}

// Providers read the system message in different ways: some only its parts, some only its
// content. The rule has to be in every request exactly once.
func TestEveryProviderSendsTheRuleOnce(t *testing.T) {
	t.Setenv("PICOCLAW_HOME", t.TempDir())
	if err := auth.SetCredential("google-antigravity", &auth.AuthCredential{
		AccessToken: "token", ProjectID: "project", Provider: "google-antigravity", AuthMethod: "oauth", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	transport := &recordingTransport{}
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })

	programs := t.TempDir()
	record := filepath.Join(t.TempDir(), "record")
	for _, name := range []string{"claude", "codex"} {
		copyProgram(t, filepath.Join(programs, name))
	}
	t.Setenv("PATH", programs+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(recordFile, record)

	block := func(text string) providers.ContentBlock { return providers.ContentBlock{Type: "text", Text: text} }
	withParts := []providers.Message{
		{Role: "system", Content: "STATIC\n\n---\n\nTIME", SystemParts: []providers.ContentBlock{block("STATIC"), block("TIME")}},
		{Role: "user", Content: "hi"},
	}
	for name, provider := range map[string]providers.LLMProvider{
		"openai_compat":      providers.NewHTTPProvider("key", "http://model.test/v1", ""),
		"gemini":             providers.NewGeminiProvider("key", "http://model.test/v1beta", "", "", 0, nil, nil),
		"anthropic":          providers.NewClaudeProviderWithBaseURL("key", "http://model.test"),
		"anthropic_messages": anthropicmessages.NewProvider("key", "http://model.test", ""),
		"azure":              azure.NewProvider("key", "http://model.test", "", ""),
		"codex":              providers.NewCodexProvider("key", "account"),
		"antigravity":        providers.NewAntigravityProvider(),
		"claude-cli":         providers.NewClaudeCliProvider(t.TempDir()),
		"codex-cli":          providers.NewCodexCliProvider(t.TempDir()),
	} {
		for when, messages := range map[string][]providers.Message{"system message": withParts, "none": withParts[1:]} {
			transport.bodies = nil
			_ = os.Remove(record)
			_, err := provider.Chat(context.Background(), (&outside.Marker{}).Mark(messages), nil, "gpt-5", map[string]any{"max_tokens": 100})
			if err == nil {
				t.Errorf("%s: the test answer was accepted", name)
			}
			sent := transport.bodies
			if data, readErr := os.ReadFile(record); readErr == nil {
				sent = append(sent, string(data))
			}
			if len(sent) == 0 {
				t.Errorf("%s, %s: nothing was sent: %v", name, when, err)
				continue
			}
			var request any
			if err := json.Unmarshal([]byte(sent[0]), &request); err != nil {
				t.Errorf("%s: %v: %.200s", name, err, sent[0])
				continue
			}
			text := allText(request)
			if got := strings.Count(text, outside.Rule); got != 1 {
				t.Errorf("%s, %s: the request has the rule %d times: %.300s", name, when, got, text)
			}
			if when != "none" && !(strings.Index(text, outside.Rule) < strings.Index(text, "TIME")) {
				t.Errorf("%s: the rule is not before the part that changes", name)
			}
		}
	}
}

// The marker cannot import the tools whose results it leaves alone.
func TestToolSearchIsNotWrapped(t *testing.T) {
	for _, name := range []string{tools.RegexSearchToolName, tools.BM25SearchToolName} {
		marked := (&outside.Marker{}).Mark([]providers.Message{
			{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "1", Name: name}}},
			{Role: "tool", ToolCallID: "1", Content: "Found 1 tools"},
		})
		if got := marked[len(marked)-1].Content; got != "Found 1 tools" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func allText(value any) string {
	switch value := value.(type) {
	case string:
		return value + "\n"
	case []any:
		var all strings.Builder
		for _, item := range value {
			all.WriteString(allText(item))
		}
		return all.String()
	case map[string]any:
		var all strings.Builder
		for _, item := range value {
			all.WriteString(allText(item))
		}
		return all.String()
	}
	return ""
}

func copyProgram(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath(path); err != nil {
		t.Fatal(err)
	}
}
