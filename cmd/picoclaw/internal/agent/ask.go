package agent

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/permission"
)

// askInTerminal asks between two prompts. A background task cannot ask: the user may be
// typing the next message then.
func askInTerminal(out io.Writer, readLine func(prompt string) (string, error)) agent.AskFunc {
	return func(_ context.Context, question permission.Question, asked func()) (permission.Answer, error) {
		if question.Background {
			return permission.Answer{Decision: permission.Deny}, nil
		}
		asked()
		reason := "this chat has read text from the internet or a file"
		if question.Reason == "restricted" {
			reason = "the permission mode is Restricted"
		}
		fmt.Fprintf(out, "\nPermission needed (%s), because %s.\n", printable(question.Action), reason)
		for _, field := range question.Fields {
			fmt.Fprintf(out, "  %s: %s\n", field.Name, printable(field.Value))
		}
		choices := map[string]permission.Decision{
			"y": permission.AllowOnce, "a": permission.AllowAnswer, "c": permission.AllowChat,
			"always": permission.AllowAlways, "n": permission.Deny,
		}
		prompt := "[y] once  [a] until this answer is finished"
		if slices.Contains(question.Decisions, permission.AllowChat) {
			prompt += "  [c] commands in this chat"
		}
		if slices.Contains(question.Decisions, permission.AllowAlways) {
			prompt += "  [always] this command"
		}
		for {
			line, err := readLine(prompt + "  [n] no: ")
			if err != nil {
				return permission.Answer{Decision: permission.Deny}, nil
			}
			decision, ok := choices[strings.ToLower(strings.TrimSpace(line))]
			if ok && slices.Contains(question.Decisions, decision) {
				return permission.Answer{Decision: decision}, nil
			}
		}
	}
}

// printable keeps text of the model from controlling the terminal, which could hide a part
// of the command.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, text)
}
