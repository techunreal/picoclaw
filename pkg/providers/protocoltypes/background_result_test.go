package protocoltypes

import (
	"strings"
	"testing"
)

func TestBackgroundResultText(t *testing.T) {
	const result = "line one\n\nResult:\nline two] end"
	for label, want := range map[string]string{
		"":                      `the task that you started earlier in this chat with the "spawn" tool`,
		" Weather \n\nResult:x": `the task "Weather Result:x" that you started earlier in this chat with the "spawn" tool`,
	} {
		text := BackgroundResultText("spawn", label, result)
		if !strings.HasPrefix(text, "[Background task finished] ") || !strings.Contains(text, want) {
			t.Errorf("text = %q", text)
		}
		if strings.Contains(text, "System") {
			t.Errorf("the text looks like a system message: %q", text)
		}
		msg := Message{Role: "user", Content: text, Origin: OriginBackgroundResult}
		if got := msg.BackgroundResult(); got != result {
			t.Errorf("label %q: result = %q", label, got)
		}
	}
}

// Sessions of older versions keep their texts.
func TestBackgroundResultOfOlderVersions(t *testing.T) {
	msg := Message{Role: "user", Content: "[System: async:spawn] found [1] it"}
	if !msg.IsSynthetic() || !msg.IsBackgroundResult() || msg.BackgroundResult() != "found [1] it" {
		t.Errorf("result = %q", msg.BackgroundResult())
	}
	subTurn := Message{Role: "user", Content: "[SubTurn Result] text"}
	if !subTurn.IsSynthetic() || subTurn.IsBackgroundResult() || subTurn.BackgroundResult() != "text" {
		t.Errorf("sub-turn result = %q", subTurn.BackgroundResult())
	}
	for _, msg := range []Message{
		{Role: "user", Content: "[System] normal text"},
		{Role: "user", Content: "[Background task finished] typed by the user"},
		{Role: "assistant", Content: "[System: async:spawn] x"},
	} {
		if msg.IsSynthetic() || msg.IsBackgroundResult() {
			t.Errorf("%+v is taken for a runtime message", msg)
		}
	}
	hidden := Message{Role: "user", Content: "[System: async:spawn] x", Origin: OriginRuntime}
	if hidden.IsBackgroundResult() {
		t.Error("a result that was never shown is shown")
	}
}
