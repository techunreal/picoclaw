package seahorse

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

// =============================================================================
// Bug 1: formatMessagesForSummary ignores Parts
// - formatMessagesForSummary only reads m.Content, empty for Part-based messages
// - truncateSummary has same issue
// =============================================================================

func TestFormatMessagesForSummaryIncludesParts(t *testing.T) {
	ts := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)

	messages := []Message{
		{ID: 1, Role: "user", Content: "hello world", CreatedAt: ts},
		{
			ID:      2,
			Role:    "assistant",
			Content: "", // empty — real content is in Parts
			Parts: []MessagePart{
				{Type: "text", Text: "I will run a command"},
				{Type: "tool_use", Name: "bash", Arguments: `{"command":"ls -la"}`, ToolCallID: "call_1"},
			},
			CreatedAt: ts.Add(time.Minute),
		},
		{
			ID:      3,
			Role:    "tool",
			Content: "", // empty — real content is in Parts
			Parts: []MessagePart{
				{Type: "tool_result", Text: "file1.txt\nfile2.txt", ToolCallID: "call_1"},
			},
			CreatedAt: ts.Add(2 * time.Minute),
		},
	}

	result := formatMessagesForSummary(messages)

	// Must contain the plain text message
	if !contains(result, "hello world") {
		t.Error("formatMessagesForSummary: missing plain text content")
	}

	// Must contain tool_use info (not blank)
	if !contains(result, "bash") || !contains(result, "ls -la") {
		t.Errorf("formatMessagesForSummary: tool_use info missing from Parts.\nGot:\n%s", result)
	}

	// Must contain tool_result info (not blank)
	if !contains(result, "file1.txt") {
		t.Errorf("formatMessagesForSummary: tool_result text missing from Parts.\nGot:\n%s", result)
	}
}

func TestTruncateSummaryIncludesParts(t *testing.T) {
	messages := []Message{
		{ID: 1, Role: "user", Content: "run the tests", CreatedAt: time.Now()},
		{
			ID:      2,
			Role:    "assistant",
			Content: "", // empty
			Parts: []MessagePart{
				{Type: "tool_use", Name: "bash", Arguments: `{"command":"go test ./..."}`, ToolCallID: "call_1"},
			},
			CreatedAt: time.Now(),
		},
		{
			ID:      3,
			Role:    "tool",
			Content: "", // empty
			Parts: []MessagePart{
				{Type: "tool_result", Text: "PASS\nok  3.2s", ToolCallID: "call_1"},
			},
			CreatedAt: time.Now(),
		},
	}

	result := truncateSummary(messages)

	// Must contain plain text
	if !contains(result, "run the tests") {
		t.Error("truncateSummary: missing plain text content")
	}

	// Must contain tool info from Parts (not blank)
	if !contains(result, "bash") || !contains(result, "go test") {
		t.Errorf("truncateSummary: tool_use info missing from Parts.\nGot:\n%s", result)
	}

	// The summary goes into the system prompt, so text from outside must not be in it.
	if contains(result, "PASS") || !contains(result, "Tool result: "+outside.Omitted) {
		t.Errorf("truncateSummary has the text of a tool result.\nGot:\n%s", result)
	}
}

func TestTruncateSummaryLeavesOutTextFromOutside(t *testing.T) {
	file := "[Attached file: a.txt]\n----- BEGIN ATTACHMENT -----\nFILETEXT\n----- END ATTACHMENT -----"
	result := truncateSummary([]Message{
		{Role: "user", Content: "Read this.\n\n" + file},
		{Role: "user", Content: protocoltypes.BackgroundResultText("spawn", "", "TASKTEXT")},
		{Role: "user", Content: protocoltypes.SubTurnResultPrefix + "AGENTTEXT"},
		{Role: "tool", Content: "OLDTOOLTEXT"}, // stored without parts
		{Role: "user", Parts: []MessagePart{{Type: "text", Text: "Look.\n\n" + file}, {Type: "media", MediaURI: "data:image/png;base64,AAAA"}}},
		{Role: "assistant", Content: "ANSWER"},
	})
	for _, text := range []string{"FILETEXT", "a.txt", "TASKTEXT", "AGENTTEXT", "OLDTOOLTEXT"} {
		if contains(result, text) {
			t.Errorf("%s is in the summary:\n%s", text, result)
		}
	}
	for _, text := range []string{"Read this.", "Look.", "ANSWER"} {
		if !contains(result, text) {
			t.Errorf("%s is not in the summary:\n%s", text, result)
		}
	}
}

func TestTruncatedSummariesAreCutBetweenLetters(t *testing.T) {
	text := "a" + strings.Repeat("ğ", 3000)
	for name, result := range map[string]string{
		"messages":  truncateSummary([]Message{{Role: "user", Content: text}}),
		"summaries": truncateCondensedSummaries([]Summary{{Content: text}}),
	} {
		if !utf8.ValidString(result) || len(result) > 2100 || len(result) < 2040 {
			t.Errorf("%s: %d bytes, valid = %v", name, len(result), utf8.ValidString(result))
		}
	}
}

func TestSummaryPromptsSayWhatOutsideTextIs(t *testing.T) {
	for name, prompt := range map[string]string{
		"normal": buildLeafSummaryPrompt("x", "", 100), "short": buildAggressiveLeafSummaryPrompt("x", "", 100),
		"condensed": buildCondensedSummaryPrompt("x", 100),
	} {
		if strings.Count(prompt, outside.SummaryRule) != 1 || strings.Index(prompt, outside.SummaryRule) > strings.Index(prompt, "\nx\n") {
			t.Errorf("%s: %s", name, prompt)
		}
	}
}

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
