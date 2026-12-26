package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

)

type fakeBrowserRunner struct {
	validateErr  error
	calls        [][]string
	output       string
	runErr       error
	allowedHosts map[string]bool
	refusal      string
}

func (f *fakeBrowserRunner) RefusalSince(string, time.Time) string { return f.refusal }

func (f *fakeBrowserRunner) NavigationHost(raw string) (string, error) {
	if f.validateErr != nil {
		return "", f.validateErr
	}
	if !strings.HasPrefix(raw, "https://") {
		return "", errors.New("invalid url")
	}
	rest := strings.TrimPrefix(raw, "https://")
	host := strings.SplitN(rest, "/", 2)[0]
	host = strings.SplitN(host, ":", 2)[0]
	if host == "evil.test" {
		return "", errors.New("invalid url")
	}
	return host, nil
}

func (f *fakeBrowserRunner) IsDomainAllowed(host string) bool {
	if f.allowedHosts == nil {
		return true
	}
	return f.allowedHosts[host]
}

func (f *fakeBrowserRunner) Run(ctx context.Context, session string, argv ...string) (string, error) {
	f.calls = append(f.calls, append([]string{session}, argv...))
	return f.output, f.runErr
}

func newTestBrowserTool(t *testing.T, runner *fakeBrowserRunner) *BrowserTool {
	t.Helper()
	return &BrowserTool{client: runner, workspace: t.TempDir()}
}

func TestBrowserTool_OpenAndSnapshot(t *testing.T) {
	runner := &fakeBrowserRunner{output: "- link \"Docs\" [ref=e1]"}
	tool := newTestBrowserTool(t, runner)

	result := tool.Execute(context.Background(), map[string]any{
		"action": "open",
		"url":    "https://example.com/",
	})
	if result.IsError {
		t.Fatalf("open error = %v", result.ForLLM)
	}

	result = tool.Execute(context.Background(), map[string]any{
		"action": "snapshot",
		"depth":  float64(4),
	})
	if result.IsError {
		t.Fatalf("snapshot error = %v", result.ForLLM)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(runner.calls))
	}
	snapshotArgs := strings.Join(runner.calls[1], " ")
	for _, want := range []string{"snapshot", "--compact", "-i", "--depth 4"} {
		if !strings.Contains(snapshotArgs, want) {
			t.Fatalf("snapshot args = %q, want %q", snapshotArgs, want)
		}
	}
}

func TestBrowserTool_RejectsDisallowedURL(t *testing.T) {
	runner := &fakeBrowserRunner{}
	tool := newTestBrowserTool(t, runner)

	result := tool.Execute(context.Background(), map[string]any{
		"action": "open",
		"url":    "http://evil.test/",
	})
	if !result.IsError {
		t.Fatal("expected allowlist error")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("browser ran despite validation error: %v", runner.calls)
	}
}

func TestBrowserTool_Actions(t *testing.T) {
	runner := &fakeBrowserRunner{}
	tool := newTestBrowserTool(t, runner)

	cases := []map[string]any{
		{"action": "click", "ref": "@e2"},
		{"action": "fill", "ref": "@e3", "text": "hello world"},
		{"action": "press", "key": "Enter"},
		{"action": "scroll", "direction": "down", "amount": float64(700)},
		{"action": "back"},
		{"action": "wait", "value": "500"},
		{"action": "close"},
	}
	for _, args := range cases {
		result := tool.Execute(context.Background(), args)
		if result.IsError {
			t.Fatalf("%v error = %v", args["action"], result.ForLLM)
		}
	}
	if len(runner.calls) != len(cases) {
		t.Fatalf("calls = %d, want %d", len(runner.calls), len(cases))
	}
	if got := strings.Join(runner.calls[3], " "); !strings.Contains(got, "scroll down 700") {
		t.Fatalf("scroll args = %q", got)
	}
}

func TestBrowserTool_RemoteChannels(t *testing.T) {
	runner := &fakeBrowserRunner{}
	tool := newTestBrowserTool(t, runner)
	remoteCtx := WithToolContext(context.Background(), "telegram", "chat-1")

	result := tool.Execute(remoteCtx, map[string]any{"action": "back"})
	if !result.IsError {
		t.Fatal("browser should be blocked for remote channels by default")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("browser ran for remote channel: %v", runner.calls)
	}

	tool.allowRemote = true
	if result := tool.Execute(remoteCtx, map[string]any{"action": "back"}); result.IsError {
		t.Fatalf("allowed remote action error = %v", result.ForLLM)
	}

	localCtx := WithToolContext(context.Background(), "pico", "pico-session")
	tool.allowRemote = false
	if result := tool.Execute(localCtx, map[string]any{"action": "back"}); result.IsError {
		t.Fatalf("local WebUI action error = %v", result.ForLLM)
	}
}

func TestBrowserTool_DomainApproval(t *testing.T) {
	runner := &fakeBrowserRunner{allowedHosts: map[string]bool{}}
	tool := newTestBrowserTool(t, runner)
	var once, always []string
	tool.allowTemp = func(host string, _ time.Duration) { once = append(once, host) }
	tool.allowAlways = func(host string) { always = append(always, host) }
	open := map[string]any{"action": "open", "url": "https://example.com/"}

	for name, test := range map[string]struct {
		answer       WebsiteAnswer
		once, always int
	}{
		"once":   {once: 1},
		"always": {answer: WebsiteAnswer{Always: true}, always: 1},
		"denied": {answer: WebsiteAnswer{Refusal: "NO"}},
	} {
		once, always = nil, nil
		var asked []string
		ctx := WithWebsiteQuestion(context.Background(), func(host string) WebsiteAnswer {
			asked = append(asked, host)
			return test.answer
		})
		result := tool.Execute(ctx, open)
		if result.IsError != (test.answer.Refusal != "") || result.IsError && result.ForLLM != "NO" {
			t.Errorf("%s: result = %q", name, result.ForLLM)
		}
		if len(asked) != 1 || asked[0] != "example.com" || len(once) != test.once || len(always) != test.always {
			t.Errorf("%s: asked %v, once %v, always %v", name, asked, once, always)
		}
	}
	if result := tool.Execute(context.Background(), open); !result.IsError {
		t.Error("a website was opened although nobody could be asked")
	}
}

func TestBrowserTool_PermissionPolicy(t *testing.T) {
	runner := &fakeBrowserRunner{allowedHosts: map[string]bool{}}
	tool := newTestBrowserTool(t, runner)
	ctx := WithWebsiteQuestion(context.Background(), func(host string) WebsiteAnswer {
		t.Errorf("it asked about %s", host)
		return WebsiteAnswer{Refusal: "NO"}
	})
	tool.allowTemp = func(host string, ttl time.Duration) {}
	tool.allowAlways = func(host string) {}

	tool.unknownPolicy = "deny"
	if result := tool.Execute(ctx, map[string]any{
		"action": "open",
		"url":    "https://example.com/",
	}); !result.IsError {
		t.Fatal("deny policy should reject unlisted site")
	}

	tool.unknownPolicy = "allow"
	if result := tool.Execute(ctx, map[string]any{
		"action": "open",
		"url":    "https://example.com/",
	}); result.IsError {
		t.Fatalf("allow policy open error = %v", result.ForLLM)
	}
}

func TestBrowserTool_ValidatesRefs(t *testing.T) {
	runner := &fakeBrowserRunner{}
	tool := newTestBrowserTool(t, runner)

	for _, args := range []map[string]any{
		{"action": "click"},
		{"action": "click", "ref": "javascript:alert(1)"},
		{"action": "fill", "ref": "@e", "text": "x"},
	} {
		if result := tool.Execute(context.Background(), args); !result.IsError {
			t.Fatalf("args %v should fail", args)
		}
	}
	if len(runner.calls) != 0 {
		t.Fatalf("unexpected browser calls: %v", runner.calls)
	}
}

func TestBrowserTool_ScreenshotPathStaysInWorkspace(t *testing.T) {
	runner := &fakeBrowserRunner{}
	tool := newTestBrowserTool(t, runner)

	result := tool.Execute(context.Background(), map[string]any{
		"action":   "screenshot",
		"filename": `..\..\evil.png`,
	})
	if result.IsError {
		t.Fatalf("screenshot error = %v", result.ForLLM)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(runner.calls))
	}
	path := runner.calls[0][len(runner.calls[0])-1]
	if !strings.HasPrefix(path, tool.workspace) {
		t.Fatalf("screenshot path = %q, want inside workspace %q", path, tool.workspace)
	}
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		t.Fatalf("screenshot dir missing: %v", err)
	}
	if strings.Contains(path, "..") {
		t.Fatalf("screenshot path still contains traversal: %q", path)
	}
}

func TestBrowserTool_UnknownAction(t *testing.T) {
	tool := newTestBrowserTool(t, &fakeBrowserRunner{})
	result := tool.Execute(context.Background(), map[string]any{"action": "eval"})
	if !result.IsError {
		t.Fatal("eval should not be exposed")
	}
}

func TestBrowserTool_LocalNetwork(t *testing.T) {
	runner := &fakeBrowserRunner{allowedHosts: map[string]bool{"192.168.1.60": true}}
	tool := newTestBrowserTool(t, runner)
	tool.unknownPolicy = "allow"
	open := func(host string) *ToolResult {
		return tool.Execute(context.Background(), map[string]any{"action": "open", "url": "https://" + host + "/"})
	}
	// "All sites" stops at the door, without asking and without opening the browser.
	if result := open("192.168.1.50"); !result.IsError || !strings.Contains(result.ForLLM, "Allowed domains") {
		t.Errorf("not listed: %s", result.ForLLM)
	}
	if len(runner.calls) != 0 {
		t.Errorf("the browser was opened: %v", runner.calls)
	}
	if result := open("192.168.1.60"); result.IsError {
		t.Errorf("listed: %s", result.ForLLM)
	}
	// What the proxy refused is said in words, not as a connection error.
	runner.refusal = "example.com leads to an address in the local network."
	runner.runErr = errors.New("net::ERR_TUNNEL_CONNECTION_FAILED")
	if result := open("example.com"); !result.IsError || result.ForLLM != runner.refusal {
		t.Errorf("refused by the proxy: %s", result.ForLLM)
	}
}
