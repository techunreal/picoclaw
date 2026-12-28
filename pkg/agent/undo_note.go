package agent

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tokenizer"
)

const (
	maxNotedChanges = 10
	maxNotedName    = 120
)

// undoneChanges returns the changes that the user took back while the chat still says that
// they were saved, oldest first. A later change of the same file ends that, and so does
// replacing the answer.
func (al *AgentLoop) undoneChanges(ts *turnState) []agentfiles.Change {
	if ts.parentTurnState != nil {
		return nil
	}
	changes, err := al.fileChanges.Changes(al.fileChangesOf(ts))
	if err != nil {
		return nil
	}
	var undone []agentfiles.Change
	for _, change := range changes {
		if change.UndoneAt == nil || change.Replaced {
			undone = slices.DeleteFunc(undone, func(earlier agentfiles.Change) bool {
				return earlier.Owner == change.Owner && earlier.Path == change.Path
			})
			continue
		}
		undone = append(undone, change)
	}
	return undone
}

// undoNote tells the model what the user took back. It goes to the model with every message,
// so it has the times: words like "just now" would be wrong later.
func undoNote(undone []agentfiles.Change, agentID string) string {
	if len(undone) == 0 {
		return ""
	}
	at := func(when time.Time) string { return when.Local().Format("2006-01-02 15:04") }
	more := len(undone) - maxNotedChanges
	undone = undone[max(more, 0):]

	var note strings.Builder
	note.WriteString("[PicoClaw note:")
	for i, change := range undone {
		name := cleanName(change.Path)
		if change.Owner != "" && change.Owner != agentID {
			name += `" of the agent "` + cleanName(change.Owner)
		}
		start := " at"
		if i > 0 {
			start = " At"
		}
		fmt.Fprintf(&note, `%s %s the user pressed Undo. The change that you made to "%s" at %s was taken back and is not in the file any more.`,
			start, at(*change.UndoneAt), name, at(change.At))
	}
	if more > 0 {
		fmt.Fprintf(&note, " %d older changes were taken back as well.", more)
	}
	if len(undone) == 1 && more <= 0 {
		note.WriteString(" This is so although the messages above say that it was saved. Do not repeat it unless the user asks.]")
	} else {
		note.WriteString(" This is so although the messages above say that they were saved. Do not repeat them unless the user asks.]")
	}
	return note.String()
}

// cleanName keeps a name, which can come from the model or a stranger, from ending the note or its
// line. A long name loses its middle.
func cleanName(name string) string {
	runes := []rune(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || strings.ContainsRune("[]<>\"`", r) {
			return '_'
		}
		return r
	}, name))
	if len(runes) > maxNotedName {
		half := (maxNotedName - 1) / 2
		runes = slices.Concat(runes[:half], []rune("…"), runes[len(runes)-half:])
	}
	return string(runes)
}

// forModel returns the messages as they go to the model: text from outside is marked, the
// messages of the user say when they were sent, and the last one has the note about undone
// changes. It works on a copy and comes last, so what it adds is in no history, log or hook,
// and never counts as text from outside.
func (ts *turnState) forModel(messages []providers.Message, turnStart int) []providers.Message {
	at := -1
	if ts.undoNote != "" {
		at = messageOfTurn(messages, turnStart)
	}
	marked := ts.agent.Outside.Mark(messages)
	if !turnProfileSystemPromptOff(ts.profile) {
		marked = withSentInfo(marked)
	}
	if at < 0 {
		return marked
	}
	at += len(marked) - len(messages) // Mark can put a system message at the start
	marked = slices.Clone(marked)
	marked[at].Content = strings.TrimPrefix(marked[at].Content+"\n\n"+ts.undoNote, "\n\n")
	return marked
}

// messageOfTurn finds the message that started the turn. A message that came while the agent
// worked is no place for the note: the agent can have saved the text again before it.
func messageOfTurn(messages []providers.Message, turnStart int) int {
	isUser := func(msg providers.Message) bool { return msg.Role == "user" }
	turnStart = normalizeCurrentTurnStart(messages, turnStart)
	if at := slices.IndexFunc(messages[turnStart:], isUser); at >= 0 {
		return turnStart + at
	}
	for i := len(messages) - 1; i >= 0; i-- { // a hook can have removed messages
		if isUser(messages[i]) {
			return i
		}
	}
	return -1
}

func (ts *turnState) undoNoteTokens() int {
	if ts.undoNote == "" {
		return 0
	}
	return tokenizer.EstimateMessageTokens(providers.Message{Content: ts.undoNote})
}

// historyWindow is the room for everything but the note, which is added last.
func (ts *turnState) historyWindow() int { return ts.agent.ContextWindow - ts.undoNoteTokens() }
