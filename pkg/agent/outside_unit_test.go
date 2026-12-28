package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

// flakyProvider calls a tool, then fails once with a broken connection.
type flakyProvider struct {
	mockProvider
	requests [][]providers.Message
}

func (p *flakyProvider) Chat(
	_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.requests = append(p.requests, messages)
	switch len(p.requests) {
	case 1:
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{ID: "call_1", Name: "echo_text", Arguments: map[string]any{"text": "x"}}}}, nil
	case 2:
		return nil, errors.New("connection reset by peer")
	}
	return &providers.LLMResponse{Content: "done"}, nil
}

func TestRetryDoesNotMarkTwice(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = t.TempDir()
	cfg.Agents.Defaults.ModelName = "test-model"
	cfg.Agents.Defaults.LLMRetryBackoffSecs = 1
	provider := &flakyProvider{}
	al := NewAgentLoop(cfg, bus.NewMessageBus(), provider)
	t.Cleanup(al.Close)
	al.RegisterTool(&echoTextTool{})
	if _, err := al.runAgentLoop(context.Background(), al.GetRegistry().GetDefaultAgent(), processOptions{
		SessionKey: "agent:main:retry", UserMessage: "hi", DefaultResponse: "x",
	}); err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != 3 {
		t.Fatalf("%d requests, want 3", len(provider.requests))
	}
	for i, request := range provider.requests[1:] {
		result := request[len(request)-1]
		if strings.Count(result.Content, "<untrusted_content>") != 1 || strings.Count(request[0].Content, outside.Rule) != 1 {
			t.Errorf("request %d: result %q", i+2, result.Content)
		}
	}
}

func TestBudgetCountsWhatTheMarkerAdds(t *testing.T) {
	messages := []providers.Message{
		{Role: "system", Content: "s"},
		{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "1", Name: "exec"}}},
		{Role: "tool", ToolCallID: "1", Content: "result"},
	}
	marker := &outside.Marker{}
	plain, marked := estimatePromptTokens(nil, messages, nil), estimatePromptTokens(marker, messages, nil)
	if marked < plain+280 {
		t.Errorf("tokens: %d without, %d with the marker", plain, marked)
	}
	if isOverContextBudget(countPlain, plain+10, messages, nil, 0) || !isOverContextBudget((&AgentInstance{Outside: marker}).promptTokens, plain+10, messages, nil, 0) {
		t.Error("the budget does not count the marker")
	}
}

type silentProvider struct {
	mockProvider
	prompts []string
}

func (p *silentProvider) Chat(
	_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.prompts = append(p.prompts, messages[0].Content)
	return nil, errors.New("no answer")
}

// When the model gives no summary, the old context manager uses the chat itself.
func TestLegacySummaryLeavesOutTextFromOutside(t *testing.T) {
	provider := &silentProvider{}
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = t.TempDir()
	al := NewAgentLoop(cfg, bus.NewMessageBus(), provider)
	t.Cleanup(al.Close)
	m := &legacyContextManager{al: al}
	file := "[Attached file: a.txt]\n----- BEGIN ATTACHMENT -----\nFILETEXT\n----- END ATTACHMENT -----"
	summary, err := m.summarizeBatch(context.Background(), &AgentInstance{Provider: provider}, []providers.Message{
		{Role: "user", Content: "Read this.\n\n" + file},
		{Role: "assistant", Content: "ANSWER"},
		{Role: "user", Content: protocoltypes.BackgroundResultText("spawn", "", "TASKTEXT")},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(summary, "FILETEXT") || strings.Contains(summary, "TASKTEXT") || !strings.Contains(summary, "Read this.") || !strings.Contains(summary, "ANSWER") {
		t.Errorf("summary = %q", summary)
	}
	if len(provider.prompts) == 0 || strings.Count(provider.prompts[0], outside.SummaryRule) != 1 {
		t.Errorf("prompts = %q", provider.prompts)
	}
}
