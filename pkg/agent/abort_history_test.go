//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"strings"
	"testing"
)

// The model sees a summary instead of the old messages, but the chat still has them.
func TestAbortedTurnKeepsMessagesThatWereSummarized(t *testing.T) {
	r := newRewindTest(t)
	db := r.database(t)
	for _, statement := range []string{
		`INSERT INTO summaries (summary_id, conversation_id, kind, content, model)
			SELECT 'old', conversation_id, 'leaf', 'summary of the start', '' FROM messages WHERE content = 'first question'`,
		`UPDATE context_items SET item_type = 'summary', summary_id = 'old', message_id = NULL
			WHERE message_id = (SELECT message_id FROM messages WHERE content = 'first question')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	r.send(t, "", "chat", "slow question")
	<-r.provider.started
	if err := r.al.InterruptHard(); err != nil {
		t.Fatal(err)
	}
	r.waitIdle(t, 3)
	if after := r.stored(); after != r.before {
		t.Errorf("the chat has:\n%s\nwant:\n%s", after, r.before)
	}
	if summary := r.al.GetRegistry().GetDefaultAgent().Sessions.GetSummary(r.key); summary != "" {
		t.Errorf("the chat file got a summary: %q", summary)
	}

	r.send(t, "", "chat", "next question")
	r.waitIdle(t, 4)
	seen := r.lastRequest()
	if strings.Contains(seen, "slow question") || !strings.Contains(seen, "summary of the start") ||
		!strings.Contains(seen, "second question") {
		t.Errorf("the next request does not fit the chat:\n%s", seen)
	}
}
