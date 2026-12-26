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
	if isOverContextBudget(nil, plain+10, messages, nil, 0) || !isOverContextBudget(marker, plain+10, messages, nil, 0) {
		t.Error("the budget does not count the marker")
	}
}
