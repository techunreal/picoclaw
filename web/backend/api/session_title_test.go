package api

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

func TestChatWithoutAUserMessageHasAName(t *testing.T) {
	old := providers.Message{Role: "user", Content: "[System: async:spawn] \nThe weather is fine\nmore"}
	hidden := providers.Message{
		Role: "user", Content: protocoltypes.BackgroundResultText("spawn", "", "A hidden result\nmore"), Origin: protocoltypes.OriginRuntime,
	}
	answer := providers.Message{Role: "assistant", Content: "\nHere is the forecast\nmore"}
	call := providers.Message{Role: "assistant", ToolCalls: []providers.ToolCall{{
		ID: "1", Name: "read_file", Function: &providers.FunctionCall{Name: "read_file", Arguments: "{}"},
	}}}
	question := providers.Message{Role: "user", Content: "What is the weather?"}
	for name, c := range map[string]struct {
		title    string
		messages []providers.Message
		want     string
	}{
		"question first":   {"", []providers.Message{old, answer, question}, "What is the weather?"},
		"answer":           {"", []providers.Message{call, hidden, answer}, "Here is the forecast"},
		"old result":       {"", []providers.Message{old}, "The weather is fine"},
		"hidden result":    {"", []providers.Message{hidden}, "A hidden result"},
		"name of the user": {"My name", []providers.Message{old, question}, "My name"},
		"nothing":          {"", []providers.Message{call}, "(empty)"},
	} {
		item := buildSessionListItem("id", sessionFile{Title: c.title, Messages: c.messages}, 100)
		if item.Title != c.want {
			t.Errorf("%s: title = %q, want %q", name, item.Title, c.want)
		}
	}
}
