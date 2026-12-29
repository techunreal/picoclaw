package pico

import (
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/session"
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
	// compactions of an incognito chat, for the same reason.
	compactions []session.CompactionView
	// compactionWaiting and compactionRunning can both be true: a long turn may need a
	// summary while the user has asked for one.
	compactionWaiting bool
	compactionRunning bool
	// serverWait is why the turn waits before it asks the model again.
	serverWait string
	// usageChanges counts what can change the context meter, to notice that a value is old.
	usageChanges int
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
	turn.usageChanges++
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
		turn.serverWait = "" // the pages know that from the turn state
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

// CompactionWaiting implements channels.CompactionCapable.
func (c *PicoChannel) CompactionWaiting(chatID string, waiting bool) {
	c.setCompactionState(chatID, func(turn *sessionTurn) { turn.compactionWaiting = waiting })
}

// CompactionRunning implements channels.CompactionCapable.
func (c *PicoChannel) CompactionRunning(chatID string, running bool) {
	c.setCompactionState(chatID, func(turn *sessionTurn) { turn.compactionRunning = running })
}

func (c *PicoChannel) setCompactionState(chatID string, change func(turn *sessionTurn)) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	before := turn.compactionState()
	change(turn)
	if state := turn.compactionState(); state != before {
		_ = c.broadcastToSession(chatID, newCompactionState(state))
	}
}

func (t *sessionTurn) compactionState() string {
	switch {
	case t.compactionRunning:
		return "running"
	case t.compactionWaiting:
		return "waiting"
	}
	return ""
}

// Compacted implements channels.CompactionCapable.
func (c *PicoChannel) Compacted(chatID string, summary session.CompactionView, usage *bus.ContextUsage) {
	sessionID := strings.TrimPrefix(chatID, "pico:")
	turn := c.sessionTurn(sessionID)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	turn.usageChanges++
	if constants.IsIncognitoID(sessionID) {
		turn.compactions = append(turn.compactions, summary)
	}
	msg := newCompactionDone(summary)
	setContextUsagePayload(msg.Payload, usage)
	_ = c.broadcastToSession(chatID, msg)
}

// ServerWait implements channels.ServerWaitCapable.
func (c *PicoChannel) ServerWait(chatID, reason string) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if turn.serverWait != reason {
		turn.serverWait = reason
		_ = c.broadcastToSession(chatID, newServerWait(reason))
	}
}

// ContextUsageChanged implements channels.ContextUsageCapable.
func (c *PicoChannel) ContextUsageChanged(chatID string, usage *bus.ContextUsage) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	turn.usageChanges++
	_ = c.broadcastToSession(chatID, newContextUsage(usage))
}

func newContextUsage(usage *bus.ContextUsage) PicoMessage {
	msg := newMessage(TypeContextUsage, map[string]any{})
	setContextUsagePayload(msg.Payload, usage)
	return msg
}

// sendContextUsage gives a new connection the meter of its chat, which else only comes with an
// answer.
func (c *PicoChannel) sendContextUsage(pc *picoConn) {
	turn := c.sessionTurn(pc.sessionID)
	turn.mu.Lock()
	before := turn.usageChanges
	turn.mu.Unlock()
	usage := c.usageOf(bus.InboundContext{
		Channel: "pico", AgentID: pc.agentID, ChatID: "pico:" + pc.sessionID, ChatType: "direct", SenderID: picoSenderID,
	})
	if usage == nil {
		return
	}
	turn.mu.Lock()
	defer turn.mu.Unlock()
	msg := newContextUsage(usage)
	msg.SessionID = pc.sessionID
	if turn.active > 0 || turn.usageChanges != before {
		msg.Payload["unless_known"] = true
	}
	_ = pc.writeJSON(msg)
}

func newServerWait(reason string) PicoMessage {
	return newMessage(TypeServerWait, map[string]any{"reason": reason})
}

// CompactionNotice implements channels.CompactionCapable.
func (c *PicoChannel) CompactionNotice(chatID, text string) {
	_ = c.broadcastToSession(chatID, newMessage(TypeCompactionNotice, map[string]any{PayloadKeyContent: text}))
}

// CompactionsForgotten implements channels.CompactionCapable.
func (c *PicoChannel) CompactionsForgotten(chatID string) {
	turn := c.sessionTurn(strings.TrimPrefix(chatID, "pico:"))
	turn.mu.Lock()
	defer turn.mu.Unlock()
	turn.compactions = nil
}

func newCompactionState(state string) PicoMessage {
	return newMessage(TypeCompactionState, map[string]any{"state": state})
}

func newCompactionDone(summary session.CompactionView) PicoMessage {
	return newMessage(TypeCompactionDone, map[string]any{"compaction": summary})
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
	if state := turn.compactionState(); state != "" {
		msg := newCompactionState(state)
		msg.SessionID = pc.sessionID
		_ = pc.writeJSON(msg)
	}
	if turn.serverWait != "" {
		msg := newServerWait(turn.serverWait)
		msg.SessionID = pc.sessionID
		_ = pc.writeJSON(msg)
	}
	for _, summary := range turn.compactions {
		msg := newCompactionDone(summary)
		msg.SessionID = pc.sessionID
		_ = pc.writeJSON(msg)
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
