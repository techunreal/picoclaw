// PicoClaw - Ultra-lightweight personal AI agent
// License: MIT
//
// Copyright (c) 2026 PicoClaw contributors

package agent

import (
	"fmt"

	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tokenizer"
)

// contextBudgetError reports that the prompt does not fit the context of the model, not even
// with a summary. The turn fails instead of sending a prompt without its history.
type contextBudgetError struct {
	ContextWindow int
	MaxTokens     int
	PromptTokens  int
}

func newContextBudgetError(contextWindow, maxTokens, promptTokens int) *contextBudgetError {
	return &contextBudgetError{
		ContextWindow: contextWindow,
		MaxTokens:     maxTokens,
		PromptTokens:  promptTokens,
	}
}

func (e *contextBudgetError) Error() string {
	return fmt.Sprintf(
		"Context window exceeded: the prompt needs about %d tokens but the model window is %d "+
			"(max_tokens reserves %d), and there is nothing left to summarize. "+
			"Start a new chat, raise this model's context window, or lower its max_tokens override.",
		e.PromptTokens,
		e.ContextWindow,
		e.MaxTokens,
	)
}

// EstimateMessageTokens estimates the token count for a single message.
// Delegates to the shared tokenizer package for consistency across agent and seahorse.
func EstimateMessageTokens(msg providers.Message) int {
	return tokenizer.EstimateMessageTokens(msg)
}

// EstimateToolDefsTokens estimates the total token cost of tool definitions
// as they appear in the LLM request. Delegates to the shared tokenizer package.
func EstimateToolDefsTokens(defs []providers.ToolDefinition) int {
	return tokenizer.EstimateToolDefsTokens(defs)
}

// estimatePromptTokens returns the estimated prompt size in tokens, including
// tool definitions and what marker adds, but excluding the output reservation.
func estimatePromptTokens(
	marker *outside.Marker,
	messages []providers.Message,
	toolDefs []providers.ToolDefinition,
) int {
	msgTokens := 0
	for _, m := range withSentInfo(marker.Mark(messages)) {
		msgTokens += EstimateMessageTokens(m)
	}
	return msgTokens + EstimateToolDefsTokens(toolDefs)
}

// promptTokens counts a prompt as the model of the agent does.
func (a *AgentInstance) promptTokens(messages []providers.Message, toolDefs []providers.ToolDefinition) int {
	return a.tokens(estimatePromptTokens(a.Outside, messages, toolDefs))
}
