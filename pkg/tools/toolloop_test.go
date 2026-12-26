package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type loopProvider struct{ requests [][]providers.Message }

func (p *loopProvider) GetDefaultModel() string { return "m" }

func (p *loopProvider) Chat(
	_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.requests = append(p.requests, messages)
	if len(p.requests) > 2 {
		return &providers.LLMResponse{Content: "done"}, nil
	}
	return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
		ID: "call_0", Name: "read_file", Arguments: map[string]any{"path": "note.txt"},
	}}}, nil
}

func TestToolLoopMarksOutsideContent(t *testing.T) {
	workspace := t.TempDir()
	writeLoopFile(t, filepath.Join(workspace, "note.txt"))
	registry := NewToolRegistry()
	registry.Register(NewReadFileBytesTool(workspace, true, 1000))
	provider := &loopProvider{}
	if _, err := RunToolLoop(context.Background(), ToolLoopConfig{
		Provider: provider, Model: "m", Tools: registry, MaxIterations: 5, Outside: &outside.Marker{ReadBase: workspace},
	}, []providers.Message{{Role: "system", Content: "You are a subagent."}, {Role: "user", Content: "read it"}}, "cli", "x"); err != nil {
		t.Fatal(err)
	}
	last := provider.requests[len(provider.requests)-1]
	if strings.Count(last[0].Content, outside.Rule) != 1 {
		t.Errorf("system message = %q", last[0].Content)
	}
	results := 0
	for _, msg := range last {
		if msg.Role != "tool" {
			continue
		}
		results++
		if strings.Count(msg.Content, "<untrusted_content>") != 1 || !strings.Contains(msg.Content, "FILECONTENT\n</untrusted_content>") {
			t.Errorf("result = %q", msg.Content)
		}
	}
	if results != 2 {
		t.Errorf("the last request has %d results, want 2", results)
	}
}

func writeLoopFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("FILECONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
}
