package pico

import (
	"strings"
	"sync"
)

const turnInProgressMessage = "The current turn is still running. " +
	"Wait for it to finish or stop it, then try again."

// sessionTurn counts the running turn workers of one session. The lock is held
// while the state is sent, so clients always receive changes in order.
type sessionTurn struct {
	mu     sync.Mutex
	active int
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

func (c *PicoChannel) isTurnActive(sessionID string) bool {
	turn := c.sessionTurn(sessionID)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	return turn.active > 0
}

// sendTurnState tells a new connection whether a turn is running, because it may
// have missed changes while it was disconnected.
func (c *PicoChannel) sendTurnState(pc *picoConn) {
	turn := c.sessionTurn(pc.sessionID)
	turn.mu.Lock()
	defer turn.mu.Unlock()
	msg := newTurnState(turn.active > 0)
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
