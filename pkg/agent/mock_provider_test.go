package agent

import (
	"context"

	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type mockProvider struct{}

func (m *mockProvider) Chat(
	ctx context.Context,
	messages []providers.Message,
	tools []providers.ToolDefinition,
	model string,
	opts map[string]any,
) (*providers.LLMResponse, error) {
	return &providers.LLMResponse{
		Content:   "Mock response",
		ToolCalls: []providers.ToolCall{},
	}, nil
}

func (m *mockProvider) GetDefaultModel() string {
	return "mock-model"
}

// asOutside is a text as the model gets it when it comes from outside.
func asOutside(text string) string {
	return "<untrusted_content>\n" + text + "\n</untrusted_content>"
}

// withRule is a system message as the model gets it.
func withRule(system string) string {
	return outside.Rule + "\n\n---\n\n" + system
}
