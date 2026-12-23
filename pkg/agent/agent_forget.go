package agent

import (
	"context"
	"fmt"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
)

// ForgetAgent takes a deleted agent out of the running gateway: it starts no new turn,
// owns no tasks and stores nothing. Its turns and sub-agents are stopped, also those
// that work for another agent. When it fails, the agent works as before and nothing
// may be deleted. Forgetting an agent twice is not an error.
func (al *AgentLoop) ForgetAgent(ctx context.Context, agentID string) error {
	id := routing.NormalizeAgentID(agentID)
	registry := al.GetRegistry()
	if id == routing.DefaultAgentID || registry.GetDefaultAgent() == nil || registry.GetDefaultAgent().ID == id {
		return fmt.Errorf("the default agent %q cannot be removed", id)
	}

	// First, so that no new turn starts while the running ones are stopped.
	agent := registry.remove(id)
	setAllForgotten(agent, true)
	var blocked []string
	err := al.stopTurns(ctx, func(sessionKey string, ts, root *turnState) bool {
		if root.agentID == id {
			if !al.isSessionForgotten(sessionKey) {
				al.setSessionForgotten(sessionKey, true)
				blocked = append(blocked, sessionKey)
			}
			return true
		}
		return ts.agentID == id
	})
	if err != nil {
		for _, sessionKey := range blocked {
			al.setSessionForgotten(sessionKey, false)
		}
		setAllForgotten(agent, false)
		registry.restore(id, agent)
		return err
	}
	if agent != nil {
		if err := agent.Close(); err != nil {
			logger.WarnCF("agent", "Failed to close a deleted agent",
				map[string]any{"agent_id": id, "error": err.Error()})
		}
	}
	return nil
}

func setAllForgotten(agent *AgentInstance, forgotten bool) {
	if agent == nil {
		return
	}
	if store, ok := agent.Sessions.(session.ForgettableSessionStore); ok {
		store.SetAllForgotten(forgotten)
	}
}

// errAgentRemoved explains why a message to a deleted agent gets no answer. Without it
// the default agent would answer in the chat of the deleted one.
func errAgentRemoved(agentID string) error {
	return fmt.Errorf("the agent %q was deleted", agentID)
}
