package seahorse

import (
	"context"
	"testing"
)

// =============================================================================
// Bug 2: SearchMessages cannot find Part-based messages
// - FTS5 indexes empty content, LIKE queries empty content
// =============================================================================

func TestSearchMessagesFindsPartBasedMessages(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	conv, _ := s.GetOrCreateConversation(ctx, "agent:search-parts")
	convID := conv.ConversationID

	// Add a plain message (searchable)
	s.AddMessage(ctx, convID, "user", "list the files please", 5)

	// Add a Part-based message (tool_use) — currently NOT searchable
	parts := []MessagePart{
		{Type: "tool_use", Name: "bash", Arguments: `{"command":"grep -r TODO ."}`, ToolCallID: "call_1"},
	}
	s.AddMessageWithParts(ctx, convID, "assistant", parts, 10)

	// Add a Part-based message (tool_result) — currently NOT searchable
	resultParts := []MessagePart{
		{Type: "tool_result", Text: "main.go:42: TODO fix this bug", ToolCallID: "call_1"},
	}
	s.AddMessageWithParts(ctx, convID, "tool", resultParts, 10)

	// Search for "grep" — should find the tool_use message
	results, err := s.SearchMessages(ctx, SearchInput{Pattern: "grep"})
	if err != nil {
		t.Fatalf("SearchMessages: %v", err)
	}
	if len(results) == 0 {
		t.Error("SearchMessages: 'grep' not found — Part-based messages are invisible to search")
	}

	// Search for "TODO fix" — should find the tool_result message
	results2, err := s.SearchMessages(ctx, SearchInput{Pattern: "TODO fix"})
	if err != nil {
		t.Fatalf("SearchMessages: %v", err)
	}
	if len(results2) == 0 {
		t.Error("SearchMessages: 'TODO fix' not found — tool_result messages are invisible to search")
	}
}
