package seahorse

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/tools"
)

// runTool calls a tool from a chat and returns its answer.
func runTool(t *testing.T, tool tools.Tool, chat string, args map[string]any) (*tools.ToolResult, map[string]any) {
	t.Helper()
	result := tool.Execute(tools.WithToolSessionContext(context.Background(), "main", chat, nil), args)
	if result.IsError {
		t.Fatal(result.ForLLM)
	}
	var answer map[string]any
	if err := json.Unmarshal([]byte(result.ForLLM), &answer); err != nil {
		t.Fatal(err)
	}
	return result, answer
}

func TestSearchStaysInTheChatUnlessAsked(t *testing.T) {
	e, _ := newSummaryTest(t, 0)
	ctx := context.Background()
	for _, chat := range []string{"here", "there"} {
		if _, err := e.Ingest(ctx, chat, []Message{
			{Role: "user", Content: "PELICAN " + chat},
			{Role: "tool", Parts: []MessagePart{{Type: "tool_result", ToolCallID: "1", Text: "PELICAN result " + chat}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Summarize(ctx, "here", SummaryInput{Positions: []int{0, 1}, Content: "PELICAN summary here", TokensBefore: 1}); err != nil {
		t.Fatal(err)
	}
	grep := NewGrepTool(e.GetRetrieval())
	for _, tt := range []struct {
		chat, pattern   string
		all, outside    bool
		here, elsewhere int
	}{
		{"here", "PELICAN", false, false, 3, 0},
		{"here", "%PELICAN%", false, false, 3, 0},
		{"here", "PELICAN", true, true, 3, 2},
		{"unknown", "PELICAN", false, false, 0, 0},
	} {
		result, _ := runTool(t, grep, tt.chat, map[string]any{"pattern": tt.pattern, "all_conversations": tt.all})
		// Once for the content of a match.
		here := strings.Count(result.ForLLM, "PELICAN here") + strings.Count(result.ForLLM, "result here") + strings.Count(result.ForLLM, "summary here")
		if elsewhere := strings.Count(result.ForLLM, "there"); here != tt.here || elsewhere != tt.elsewhere || result.OutsideText != tt.outside {
			t.Errorf("%+v: %d here, %d elsewhere, text from outside = %v:\n%s", tt, here, elsewhere, result.OutsideText, result.ForLLM)
		}
	}
}

func TestExpandReturnsLongResultsInPieces(t *testing.T) {
	e, _ := newSummaryTest(t, 0)
	text := ""
	for i := 0; len(text) < 20_000; i++ {
		text += fmt.Sprintf("ğ%d,", i)
	}
	if _, err := e.Ingest(context.Background(), "chat", []Message{
		{Role: "tool", Parts: []MessagePart{{Type: "tool_result", ToolCallID: "1", Text: text}}},
	}); err != nil {
		t.Fatal(err)
	}
	expand := NewExpandTool(e.GetRetrieval())
	got, offset, calls := "", 0.0, 0
	for ; calls < 10; calls++ {
		result, answer := runTool(t, expand, "chat", map[string]any{"message_ids": []any{"1"}, "offset": offset})
		if result.OutsideText {
			t.Error("the chat's own result counts as one from another chat")
		}
		if len(result.ForLLM) > 2*expandedResult {
			t.Errorf("%d bytes at once", len(result.ForLLM))
		}
		part := answer["messages"].([]any)[0].(map[string]any)["parts"].([]any)[0].(map[string]any)
		got += part["text"].(string)
		next, more := part["nextOffset"].(float64)
		if !more {
			break
		}
		offset = next
	}
	if got != text || calls < 2 {
		t.Errorf("%d bytes after %d calls, want %d", len(got), calls, len(text))
	}
	if result, _ := runTool(t, expand, "other", map[string]any{"message_ids": []any{"1"}}); !result.OutsideText {
		t.Error("the result of another chat does not count as text from outside")
	}
}
