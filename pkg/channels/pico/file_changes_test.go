package pico

import (
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/channels"
)

var _ channels.FileChangesCapable = (*PicoChannel)(nil)

func TestFileChangesReachEveryPage(t *testing.T) {
	_, ch, dial := startChannel(t)
	change := func(undone bool) agentfiles.Update {
		return agentfiles.Update{QuestionID: "q", AnsweredAt: 5, Changes: []agentfiles.View{{ID: "c1", Undone: undone}}}
	}
	for _, session := range []string{"normal", "incognito-1"} {
		first, second := dial("session_id="+session), dial("session_id="+session)
		readPico(t, first) // the turn state
		readPico(t, second)
		ch.FileChangesUpdated("pico:"+session, change(false))
		ch.FileChangesUpdated("pico:"+session, change(true))
		for range 2 {
			one, two := readPico(t, first), readPico(t, second)
			if one.Type != TypeFilesChanged || two.Type != TypeFilesChanged || one.Payload["question_id"] != "q" {
				t.Errorf("messages = %+v, %+v", one, two)
			}
		}

		// Only an incognito chat has no other way to learn what it missed.
		late := dial("session_id=" + session)
		readPico(t, late)
		if strings.HasPrefix(session, "incognito-") {
			if one, two := readPico(t, late), readPico(t, late); one.Type != TypeFilesChanged || two.Type != TypeFilesChanged {
				t.Errorf("messages = %+v, %+v", one, two)
			}
			ch.FileChangesForgotten("pico:" + session)
			late = dial("session_id=" + session)
			readPico(t, late)
		}
		expectNothingMore(t, late)
	}
}
