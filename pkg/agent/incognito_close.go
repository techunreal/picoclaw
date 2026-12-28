package agent

import (
	"context"
	"maps"
	"sync"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// incognitoChat holds the sessions of an incognito chat: one for each agent that answered
// in it.
type incognitoChat struct {
	mu     sync.Mutex
	keys   []string
	closed bool
}

func (c *incognitoChat) sessionKeys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.keys...)
}

func (c *incognitoChat) setClosed(closed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = closed
}

// add remembers a session. It reports false when the user has left the chat.
func (c *incognitoChat) add(sessionKey string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	for _, key := range c.keys {
		if key == sessionKey {
			return true
		}
	}
	c.keys = append(c.keys, sessionKey)
	return true
}

func (al *AgentLoop) incognitoChat(channel, chatID string) *incognitoChat {
	chat, _ := al.incognitoChats.LoadOrStore(channel+" "+chatID, &incognitoChat{})
	return chat.(*incognitoChat)
}

// markIncognito marks a message to an incognito chat that came without the mark, from a
// page that takes it for an ordinary chat. Everything that the message starts then knows
// it as well.
func (al *AgentLoop) markIncognito(msg *bus.InboundMessage) {
	if msg.Channel != "pico" || isIncognitoMessage(msg.Context.Raw) {
		return
	}
	known := constants.IsIncognitoID(msg.ChatID)
	if chat, ok := al.incognitoChats.Load(msg.Channel + " " + msg.ChatID); ok {
		known = known || len(chat.(*incognitoChat).sessionKeys()) > 0
	}
	if known {
		msg.Context.Raw = withIncognito(msg.Context.Raw)
	}
}

// withIncognito returns a copy with the mark.
func withIncognito(raw map[string]string) map[string]string {
	marked := maps.Clone(raw)
	if marked == nil {
		marked = make(map[string]string, 1)
	}
	marked["incognito"] = "true"
	return marked
}

// CloseIncognitoChat ends an incognito chat that the user leaves: its turns and sub-agents
// are stopped and its messages are dropped from memory. Without stopWork a chat that is
// still working stays as it is, and closed is false.
//
// The page never uses the ID of a closed chat again.
func (al *AgentLoop) CloseIncognitoChat(
	ctx context.Context, channel, chatID string, stopWork bool,
) (closed bool, err error) {
	chat := al.incognitoChat(channel, chatID)
	if !stopWork {
		for _, key := range chat.sessionKeys() {
			if al.SessionHasWork(key) {
				return false, nil
			}
		}
	}
	// First, so that a message that is on its way does not start the chat again.
	chat.setClosed(true)
	keys := chat.sessionKeys()
	if err := al.ForgetSessions(ctx, keys); err != nil {
		chat.setClosed(false)
		return false, err
	}
	al.permissions.chats.ForgetChat(channel, chatID)
	al.withFileChanges(channel, func(target channels.FileChangesCapable) { target.FileChangesForgotten(chatID) })
	al.withCompactions(channel, func(target channels.CompactionCapable) { target.CompactionsForgotten(chatID) })
	for _, key := range keys {
		al.ReleaseIncognitoSession(key)
		al.subagentRuns.hideRunsOf(key)
	}
	registry := al.GetRegistry()
	for _, id := range registry.ListAgentIDs() {
		agent, ok := registry.GetAgent(id)
		if !ok {
			continue
		}
		if tool, ok := agent.Tools.Get("spawn_status"); ok {
			if status, ok := tool.(*tools.SpawnStatusTool); ok {
				status.ForgetChat(channel, chatID)
			}
		}
	}
	return true, nil
}
