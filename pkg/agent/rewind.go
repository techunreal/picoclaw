package agent

import (
	"context"
	"strings"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

const rewindFailedReply = "The last answer could not be replaced. Nothing was changed. Try again."

// rewindError ends a regenerate or edit before the model is called.
type rewindError struct {
	requestID string
	err       error
}

func (e *rewindError) Error() string { return "rewind the chat: " + e.err.Error() }
func (e *rewindError) Unwrap() error { return e.err }

// historyRewinder is implemented by context managers with their own copy of the history.
// Rewind replaces it together with the session file, which replaceFile writes: both or
// neither.
type historyRewinder interface {
	Rewind(ctx context.Context, sessionKey string, history []providers.Message, replaceFile func() error) error
}

// lastUserMessage finds the last message that the user wrote. The runtime also writes
// messages with this role, such as the result of a background task.
func lastUserMessage(history []providers.Message) int {
	for index := len(history) - 1; index >= 0; index-- {
		if history[index].Role == "user" && !history[index].IsSynthetic() {
			return index
		}
	}
	return -1
}

// rewind takes the session back to just before the last message of the user. Regenerate
// reuses that message; edit replaces its text and media with the new inbound values. The
// old answer must never reach the model again, so when anything fails, both copies of
// the history stay as they were and the turn must not go on.
func (ts *turnState) rewind(
	ctx context.Context, contextManager ContextManager, replacement string, useIncomingMedia bool,
) error {
	if ts.session == nil {
		return nil
	}
	history := ts.session.GetHistory(ts.sessionKey)
	last := lastUserMessage(history)
	if last < 0 {
		return nil
	}
	message := history[last]
	prefix := append([]providers.Message(nil), history[:last]...)

	replaced := false
	replaceFile := func() error {
		err := replaceHistory(ts.session, ts.sessionKey, prefix)
		replaced = err == nil
		return err
	}
	var err error
	if rewinder, ok := contextManager.(historyRewinder); ok {
		err = rewinder.Rewind(ctx, ts.sessionKey, prefix, replaceFile)
	} else {
		err = replaceFile()
	}
	if err != nil {
		if replaced { // only the very last step of the context store failed
			if undoErr := replaceHistory(ts.session, ts.sessionKey, history); undoErr != nil {
				logger.ErrorCF("agent", "Could not restore the session file", map[string]any{
					"session_key": ts.sessionKey, "error": undoErr.Error(),
				})
			}
		}
		return err
	}

	ts.userMessage = message.Content
	if strings.TrimSpace(replacement) != "" {
		ts.userMessage = replacement
	}
	if useIncomingMedia {
		ts.media = append([]string(nil), ts.opts.Media...)
	} else {
		ts.media = append([]string(nil), message.Media...)
	}
	ts.initialHistoryLength = len(prefix)
	ts.captureRestorePoint(prefix, "")
	ts.rewoundTo = message.CreatedAt
	return nil
}

func replaceHistory(store session.SessionStore, sessionKey string, history []providers.Message) error {
	if replacer, ok := store.(session.HistoryReplacer); ok {
		return replacer.ReplaceHistory(sessionKey, history)
	}
	store.SetHistory(sessionKey, history)
	store.SetSummary(sessionKey, "")
	return store.Save(sessionKey)
}
