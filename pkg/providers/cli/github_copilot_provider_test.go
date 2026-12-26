package cliprovider

import (
	"strings"
	"testing"
)

func TestCopilotPromptHasTheSystemMessageOnce(t *testing.T) {
	prompt, err := copilotPrompt([]Message{{Role: "system", Content: "THERULE"}, {Role: "user", Content: "hi"}})
	if err != nil || strings.Count(prompt, "THERULE") != 1 {
		t.Errorf("prompt = %q, %v", prompt, err)
	}
}
