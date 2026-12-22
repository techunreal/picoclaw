package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/skills"
)

type fixedErrorTool struct{ result *ToolResult }

func (t *fixedErrorTool) Name() string               { return "fixed_error" }
func (t *fixedErrorTool) Description() string        { return "" }
func (t *fixedErrorTool) Parameters() map[string]any { return map[string]any{"type": "object"} }

func (t *fixedErrorTool) Execute(context.Context, map[string]any) *ToolResult { return t.result }

// Runs failing tools through the registry, exactly as the gateway does.
func TestFailedWebToolsDoNotLogQueries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.log")
	if err := logger.EnableFileLogging(path); err != nil {
		t.Fatal(err)
	}
	defer logger.DisableFileLogging()

	// Nothing listens on this proxy, so every request fails with its full URL.
	const deadProxy = "http://127.0.0.1:1"
	search, err := NewWebSearchTool(WebSearchToolOptions{
		SogouEnabled: true, BraveEnabled: true, BraveAPIKeys: []string{"key"}, Proxy: deadProxy,
	})
	if err != nil {
		t.Fatal(err)
	}
	fetch, err := NewWebFetchToolWithProxy(1000, deadProxy, "plaintext", 1<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	registries := skills.NewRegistryManager()
	registries.AddRegistry(skills.NewClawHubRegistry(skills.ClawHubConfig{Enabled: true, BaseURL: deadProxy}))

	registry := NewToolRegistry()
	registry.Register(search)
	registry.Register(fetch)
	registry.Register(NewFindSkillsTool(registries, nil))
	registry.Register(&fixedErrorTool{ErrorResult("could not open https://example.com/a?q=SECRETQUERY#x, sorry")})
	for tool, args := range map[string]map[string]any{
		"web_search":  {"query": "SECRETQUERY"},
		"web_fetch":   {"url": "https://example.com/?q=SECRETQUERY"},
		"find_skills": {"query": "SECRETQUERY"},
		"fixed_error": {},
	} {
		if result := registry.Execute(context.Background(), tool, args); !result.IsError {
			t.Errorf("%s: %+v, want an error", tool, result)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if strings.Contains(log, "SECRETQUERY") {
		t.Errorf("a query was logged:\n%s", log)
	}
	if got := strings.Count(log, "Tool execution failed"); got != 4 {
		t.Errorf("%d failures logged, want 4:\n%s", got, log)
	}
	if !strings.Contains(log, "could not open https://example.com/a") || !strings.Contains(log, "sorry") {
		t.Errorf("the useful part of the error was lost:\n%s", log)
	}
}
