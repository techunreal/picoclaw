package pico

import (
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/constants"
)

const turnInProgressMessage = "The current turn is still running. " +
	"Wait for it to finish or stop it, then try again."

// sessionTurn counts the running turn workers of one session. The lock is held
// while the state is sent, so clients always receive changes in order.
type sessionTurn struct {
	mu     sync.Mutex
	active int
	// stream is the last answer of the running turn. Earlier ones are in the history.
	stream *picoStreamer
	// changes of an incognito chat. A page that lost its connection cannot load them.
	changes []agentfiles.Update
}

func (c *PicoChannel) sessionTurn(sessionID string) *sessionTurn {
	turn, _ := c.turns.LoadOrStore(sessionID, &sessionTurn{})
	return turn.(*sessionTurn)
}

// TurnStarted implements channels.TurnStateCapable.
func (c *PicoChannel) TurnStarted(chatID string) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	turn.active++
	if turn.active == 1 {
		_ = c.broadcastToSession(chatID, newTurnState(true))
	}
}

// TurnEnded implements channels.TurnStateCapable.
func (c *PicoChannel) TurnEnded(chatID string) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if turn.active == 0 {
		return
	}
	turn.active--
	if turn.active == 0 {
		turn.stream = nil
		_ = c.broadcastToSession(chatID, newTurnState(false))
	}
}

// RejectTurnInProgress implements channels.TurnStateCapable.
func (c *PicoChannel) RejectTurnInProgress(chatID, requestID string) {
	_ = c.broadcastToSession(chatID, newTurnInProgressError(requestID))
}

// RejectRewind implements channels.RewindCapable. The client puts back what it removed
// for this request.
func (c *PicoChannel) RejectRewind(chatID, requestID, message string) {
	_ = c.broadcastToSession(chatID, newErrorWithPayload("rewind_failed", message, map[string]any{
		"request_id": requestID,
	}))
}

// FileChangesUpdated implements channels.FileChangesCapable.
func (c *PicoChannel) FileChangesUpdated(chatID string, update agentfiles.Update) {
	sessionID := strings.TrimPrefix(chatID, "pico:")
	turn := c.sessionTurn(sessionID)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if constants.IsIncognitoID(sessionID) {
		turn.changes = append(turn.changes, update)
	}
	_ = c.broadcastToSession(chatID, newFilesChanged(update))
}

// FileChangesForgotten implements channels.FileChangesCapable.
func (c *PicoChannel) FileChangesForgotten(chatID string) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	turn.changes = nil
}

func newFilesChanged(update agentfiles.Update) PicoMessage {
	return newMessage(TypeFilesChanged, map[string]any{
		"question_id": update.QuestionID,
		"answered_at": update.AnsweredAt,
		"changes":     update.Changes,
		"gone":        update.Gone,
	})
}

func (c *PicoChannel) isTurnActive(sessionID string) bool {
	turn := c.sessionTurn(sessionID)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	return turn.active > 0
}

func (c *PicoChannel) rememberStream(stream *picoStreamer) {
	turn := c.sessionTurn(strings.TrimPrefix(stream.chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if turn.active > 0 {
		turn.stream = stream
	}
}

// sendTurnState tells a new connection whether a turn is running and what it has written
// so far, because it may have missed that while it was disconnected.
func (c *PicoChannel) sendTurnState(pc *picoConn) {
	turn := c.sessionTurn(pc.sessionID)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	msg := newTurnState(turn.active > 0)
	msg.SessionID = pc.sessionID
	_ = pc.writeJSON(msg)
	if turn.stream != nil {
		turn.stream.replayTo(pc)
	}
	for _, update := range turn.changes {
		msg := newFilesChanged(update)
		msg.SessionID = pc.sessionID
		_ = pc.writeJSON(msg)
	}
}

// replayTo sends the current texts. The lock keeps them in order with later updates.
func (s *picoStreamer) replayTo(pc *picoConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reasoningID != "" {
		s.replayMessage(pc, s.reasoningID, s.reasoningLatest, s.reasoningStartedAt, map[string]any{
			PayloadKeyKind: MessageKindThought, PayloadKeyThought: true,
		})
	}
	if s.messageID != "" {
		payload := map[string]any{}
		if s.stopped {
			payload[PayloadKeyStopped] = true
		}
		s.replayMessage(pc, s.messageID, s.latestContent, s.startedAt, payload)
	}
}

func (s *picoStreamer) replayMessage(
	pc *picoConn, id, content string, startedAt time.Time, payload map[string]any,
) {
	payload[PayloadKeyContent] = content
	payload["message_id"] = id
	payload[PayloadKeyReplay] = true
	if s.modelName != "" {
		payload[PayloadKeyModelName] = s.modelName
	}
	msg := newMessage(TypeMessageCreate, payload)
	msg.Timestamp = startedAt.UnixMilli()
	msg.SessionID = pc.sessionID
	_ = pc.writeJSON(msg)
}

func newTurnState(active bool) PicoMessage {
	return newMessage(TypeTurnState, map[string]any{PayloadKeyActive: active})
}

func newTurnInProgressError(requestID string) PicoMessage {
	return newErrorWithPayload("turn_in_progress", turnInProgressMessage, map[string]any{
		"request_id": requestID,
	})
}
