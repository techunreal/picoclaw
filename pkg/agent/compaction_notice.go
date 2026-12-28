package agent

import (
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/session"
)

// withCompactions calls call for a channel that shows summaries.
func (al *AgentLoop) withCompactions(channel string, call func(target channels.CompactionCapable)) bool {
	if al.channelManager == nil {
		return false
	}
	target, ok := al.channelManager.GetChannel(channel)
	if !ok {
		return false
	}
	capable, ok := target.(channels.CompactionCapable)
	if ok {
		call(capable)
	}
	return ok
}

func (al *AgentLoop) showsCompactions(channel string) bool {
	return al.withCompactions(channel, func(channels.CompactionCapable) {})
}

// compactionWaiting shows that a /compact waits for the answer, or no longer does.
func (al *AgentLoop) compactionWaiting(msg bus.InboundMessage, waiting bool) {
	al.withCompactions(msg.Channel, func(target channels.CompactionCapable) {
		target.CompactionWaiting(msg.ChatID, waiting)
	})
}

// compactionStarted lets the open pages say that the chat is being summarized. The returned
// function ends that. What a sub-agent does with its own messages is not about the chat.
func (al *AgentLoop) compactionStarted(ts *turnState) func() {
	show := func(running bool) {
		if ts.opts.NoHistory || ts.chatID == "" {
			return
		}
		al.withCompactions(ts.channel, func(target channels.CompactionCapable) {
			target.CompactionRunning(ts.chatID, running)
		})
	}
	show(true)
	return func() { show(false) }
}

// compactionStored shows the new summary on the open pages.
func (al *AgentLoop) compactionStored(ts *turnState, summary session.CompactionView) {
	if ts.chatID == "" {
		return
	}
	al.withCompactions(ts.channel, func(target channels.CompactionCapable) {
		target.Compacted(ts.chatID, summary, al.contextUsage(ts.agent, ts.sessionKey))
	})
}
