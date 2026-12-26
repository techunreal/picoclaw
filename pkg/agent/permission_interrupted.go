package agent

import (
	"context"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

const interruptedNote = "PicoClaw was closed while it waited for your permission. The step was not done. " +
	"Write \"continue\" to go on."

// setWaiting marks the chat while its turn waits for the user.
func (al *AgentLoop) setWaiting(root *turnState, on bool) {
	if root.opts.NoHistory || root.agent == nil {
		return
	}
	store, ok := root.agent.Sessions.(session.WaitingStore)
	if !ok {
		return
	}
	if err := store.SetSessionWaiting(root.sessionKey, on); err != nil {
		logger.WarnCF("permission", "Could not mark a chat as waiting", map[string]any{"error": err.Error()})
	}
}

// finishInterruptedQuestions writes into the chats that waited for the user when PicoClaw
// was closed, normally or not. The question itself cannot be answered any more.
func (al *AgentLoop) finishInterruptedQuestions() {
	registry := al.GetRegistry()
	for _, id := range registry.ListAgentIDs() {
		agent, ok := registry.GetAgent(id)
		if !ok {
			continue
		}
		store, ok := agent.Sessions.(session.WaitingStore)
		if !ok {
			continue
		}
		keys, err := store.WaitingSessions()
		if err != nil {
			logger.WarnCF("permission", "Could not look for interrupted chats", map[string]any{"error": err.Error()})
			continue
		}
		for _, key := range keys {
			al.finishInterruptedChat(agent, key)
			if err := store.SetSessionWaiting(key, false); err != nil {
				logger.WarnCF("permission", "Could not finish an interrupted chat", map[string]any{"error": err.Error()})
			}
		}
	}
}

func (al *AgentLoop) finishInterruptedChat(agent *AgentInstance, sessionKey string) {
	history, unfinished := dropUnfinishedToolCalls(agent.Sessions.GetHistory(sessionKey))
	if unfinished != nil {
		agent.Sessions.SetHistory(sessionKey, history)
	}
	now := time.Now()
	agent.Sessions.AddFullMessage(sessionKey, providers.Message{
		Role: "assistant", Content: interruptedNote, Stopped: true, CreatedAt: &now,
	})
	if err := agent.Sessions.Save(sessionKey); err != nil {
		logger.WarnCF("permission", "Could not save an interrupted chat", map[string]any{"error": err.Error()})
	}
	reconciler, ok := al.contextManager.(historyReconciler)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := reconciler.ReconcileHistory(ctx, sessionKey, agent.Sessions.GetHistory(sessionKey)); err != nil {
		logger.WarnCF("permission", "Could not update the context store of an interrupted chat",
			map[string]any{"error": err.Error()})
	}
}
