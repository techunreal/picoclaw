package agent

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/permission"
)

func TestAskInTerminal(t *testing.T) {
	question := permission.Question{
		Action: "command", Reason: "outside",
		Fields:    []permission.Field{{Name: "command", Value: "rm a\x1b[2K\rls\u202e"}},
		Decisions: []permission.Decision{permission.AllowOnce, permission.AllowAnswer, permission.Deny},
	}
	for lines, want := range map[string]permission.Decision{
		"y\n": permission.AllowOnce, "A\r\n": permission.AllowAnswer, "n\n": permission.Deny,
		"\nwhat\ny\n": permission.AllowOnce, // anything else asks again
		"always\nn\n": permission.Deny,      // not offered here
		"":            permission.Deny,      // the input was closed
	} {
		var out bytes.Buffer
		input := strings.SplitAfter(lines, "\n")
		ask := askInTerminal(&out, func(string) (string, error) {
			if len(input) == 0 || input[0] == "" {
				return "", io.EOF
			}
			line := input[0]
			input = input[1:]
			return line, nil
		})
		answer, err := ask(context.Background(), question, func() {})
		if err != nil || answer.Decision != want {
			t.Errorf("%q: %v, %v", lines, answer.Decision, err)
		}
		if text := out.String(); !strings.Contains(text, "rm a?[2K?ls?") {
			t.Errorf("the command is not shown as it is: %q", text)
		}
	}
	question.Background = true
	ask := askInTerminal(io.Discard, func(string) (string, error) { t.Error("it asked"); return "", io.EOF })
	if answer, _ := ask(context.Background(), question, func() { t.Error("it asked") }); answer.Allowed() {
		t.Error("a background task was allowed")
	}
}
