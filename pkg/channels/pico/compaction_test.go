package pico

import (
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/session"
)

var _ channels.CompactionCapable = (*PicoChannel)(nil)

func TestSummaryReachesEveryPage(t *testing.T) {
	_, ch, dial := startChannel(t)
	for _, id := range []string{"normal", "incognito-1"} {
		first, second := dial("session_id="+id), dial("session_id="+id)
		readPico(t, first) // the turn state
		readPico(t, second)
		both := func(want, state string) {
			t.Helper()
			one, two := readPico(t, first), readPico(t, second)
			if one.Type != want || two.Type != want || state != "-" && one.Payload["state"] != state {
				t.Errorf("want %s %s, got %+v and %+v", want, state, one, two)
			}
		}
		chat := "pico:" + id
		ch.CompactionWaiting(chat, true)
		both(TypeCompactionState, "waiting")
		ch.CompactionRunning(chat, true)
		both(TypeCompactionState, "running")

		late := dial("session_id=" + id)
		readPico(t, late)
		if msg := readPico(t, late); msg.Type != TypeCompactionState || msg.Payload["state"] != "running" {
			t.Errorf("a new page gets %+v", msg)
		}
		expectNothingMore(t, late)
		late.Close()

		ch.CompactionRunning(chat, false)
		both(TypeCompactionState, "waiting") // the one of the user still comes
		ch.CompactionWaiting(chat, false)
		both(TypeCompactionState, "")
		ch.CompactionWaiting(chat, false) // nothing new

		ch.Compacted(chat, session.CompactionView{ID: "s1", Summary: "text"}, &bus.ContextUsage{UsedTokens: 7, TotalTokens: 9})
		one, two := readPico(t, first), readPico(t, second)
		summary, _ := one.Payload["compaction"].(map[string]any)
		usage, _ := one.Payload["context_usage"].(map[string]any)
		if one.Type != TypeCompactionDone || two.Type != TypeCompactionDone || summary["summary"] != "text" || usage["used_tokens"] != 7.0 {
			t.Errorf("messages = %+v, %+v", one, two)
		}

		ch.CompactionNotice(chat, "no summary")
		if one, two := readPico(t, first), readPico(t, second); one.Type != TypeCompactionNotice ||
			one.Payload["content"] != "no summary" || two.Type != TypeCompactionNotice {
			t.Errorf("messages = %+v, %+v", one, two)
		}

		// A normal chat has the summary in its history.
		late = dial("session_id=" + id)
		readPico(t, late)
		if strings.HasPrefix(id, "incognito-") {
			if msg := readPico(t, late); msg.Type != TypeCompactionDone {
				t.Errorf("a new page gets %+v", msg)
			}
			ch.CompactionsForgotten(chat)
			late = dial("session_id=" + id)
			readPico(t, late)
		}
		expectNothingMore(t, late)
	}
}
