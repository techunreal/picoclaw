package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/session"
)

// ErrSessionBusy means that a turn did not stop in time.
var ErrSessionBusy = errors.New("a turn of this chat is still running")

const forgetTimeout = 10 * time.Second

// ForgetSessions prepares sessions for deletion: it stops their turns and background
// sub-agents, and drops everything that they still try to store. When it fails, nothing
// may be deleted and the sessions work as before.
//
// A new message of the user starts the session again.
func (al *AgentLoop) ForgetSessions(ctx context.Context, sessionKeys []string) error {
	keys := make(map[string]bool, len(sessionKeys))
	for _, key := range sessionKeys {
		if key = strings.TrimSpace(key); key != "" {
			keys[key] = true
			al.setSessionForgotten(key, true)
		}
	}
	err := al.stopTurns(ctx, func(sessionKey string, _, _ *turnState) bool { return keys[sessionKey] })
	if err == nil {
		al.permissions.chats.Forget(sessionKeys)
	}
	if err != nil {
		for key := range keys {
			al.setSessionForgotten(key, false)
		}
	}
	return err
}

// stopTurns stops all turns that match and waits for their end. For a sub-agent, root and
// sessionKey belong to the chat that it works for. Turns that are only queued have an
// empty state.
func (al *AgentLoop) stopTurns(
	ctx context.Context, match func(sessionKey string, ts, root *turnState) bool,
) error {
	ctx, cancel := context.WithTimeout(ctx, forgetTimeout)
	defer cancel()

	queued := make(map[string]bool)
	defer func() {
		// The turn may have ended before it saw the request.
		for key := range queued {
			al.takePendingStop(key)
		}
	}()
	for {
		running := 0
		al.activeTurnStates.Range(func(key, value any) bool {
			sessionKey, _ := key.(string)
			ts, ok := value.(*turnState)
			if !ok {
				return true
			}
			root := ts.root()
			if ts.depth > 0 {
				sessionKey = root.sessionKey
			}
			if !match(sessionKey, ts, root) {
				return true
			}
			running++
			al.clearSteeringMessagesForScope(sessionKey)
			al.clearPendingSkills(sessionKey)
			switch {
			case strings.HasPrefix(ts.turnID, "pending-"):
				queued[sessionKey] = true
				al.markPendingStop(sessionKey)
			case !ts.hardAbortRequested():
				ts.markStoppedByUser()
				_ = ts.requestHardAbort()
				ts.Finish(true)
			}
			return true
		})
		if running == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ErrSessionBusy
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// root returns the turn of the chat that a sub-agent works for.
func (ts *turnState) root() *turnState {
	for ts.parentTurnState != nil {
		ts = ts.parentTurnState
	}
	return ts
}

// DropSessions stops storing sessions without stopping their turns. The runs of a removed
// task are deleted this way, because a task may remove itself while it runs.
func (al *AgentLoop) DropSessions(sessionKeys []string) {
	for _, key := range sessionKeys {
		al.setSessionForgotten(key, true)
	}
}

// SessionHasWork reports whether a turn or a sub-agent of the session is running.
func (al *AgentLoop) SessionHasWork(sessionKey string) bool {
	busy := false
	al.activeTurnStates.Range(func(key, value any) bool {
		ts, ok := value.(*turnState)
		busy = key == sessionKey || (ok && ts.root().sessionKey == sessionKey)
		return !busy
	})
	return busy
}

// isTurnForgotten reports whether the chat or the agent of a turn was deleted.
func (al *AgentLoop) isTurnForgotten(ts *turnState) bool {
	return al.isSessionForgotten(ts.root().sessionKey) || al.GetRegistry().isRemoved(ts.agentID)
}

func (al *AgentLoop) isSessionForgotten(sessionKey string) bool {
	_, ok := al.forgottenSessions.Load(sessionKey)
	return ok
}

func (al *AgentLoop) setSessionForgotten(sessionKey string, forgotten bool) {
	if sessionKey == "" {
		return
	}
	if forgotten {
		al.forgottenSessions.Store(sessionKey, struct{}{})
	} else if _, was := al.forgottenSessions.LoadAndDelete(sessionKey); !was {
		return
	}
	registry := al.GetRegistry()
	for _, id := range registry.ListAgentIDs() {
		if agent, ok := registry.GetAgent(id); ok && agent != nil {
			if store, ok := agent.Sessions.(session.ForgettableSessionStore); ok {
				store.SetSessionForgotten(sessionKey, forgotten)
			}
		}
	}
}
