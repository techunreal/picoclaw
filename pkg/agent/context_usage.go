package agent

import (
	"context"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// contextUsage is what the meter of a chat shows: the size of the prompt that the next message
// would be sent with, and the size at which the chat is summarized. Both come from the same
// count as in fitContext. It returns nil when the agent or the size of its context is unknown.
func (al *AgentLoop) contextUsage(agent *AgentInstance, sessionKey string) *bus.ContextUsage {
	if agent == nil || agent.Sessions == nil {
		return nil
	}
	// The model can be changed while an answer is being published.
	model := agent.ModelSnapshot()
	if model.ContextWindow <= 0 {
		return nil
	}
	room := newContextRoom(model.ContextWindow, model.MaxTokens, model.SummarizeTokenPercent)
	key := modelScaleKey(model.Candidates, model.Model)
	count := func(estimated int) int { return agent.tokenScale.tokens(key, estimated) }

	history, summary := al.readByModel(agent, sessionKey)
	historyTokens := 0
	for _, m := range withSentInfo(agent.Outside.MarkContent(history)) {
		historyTokens += EstimateMessageTokens(m)
	}
	systemTokens, skillTokens := estimateSystemContextTokens(agent, sessionKey, summary)
	toolTokens := 0
	if agent.Tools != nil {
		toolTokens = EstimateToolDefsTokens(agent.Tools.ToProviderDefs())
	}

	historyTokens, systemTokens = count(historyTokens), count(systemTokens)
	used := historyTokens + systemTokens + count(toolTokens)
	return &bus.ContextUsage{
		UsedTokens:        used,
		TotalTokens:       model.ContextWindow,
		HistoryTokens:     historyTokens,
		SystemTokens:      systemTokens,
		SkillTokens:       count(skillTokens),
		CompressAtTokens:  room.usable,
		SummarizeAtTokens: room.limit,
		UsedPercent:       min(used*100/max(room.usable, 1), 100),
	}
}

// chatContextUsage is contextUsage for a page that was opened. It returns nil for a chat
// without messages and leaves no trace of it.
func (al *AgentLoop) chatContextUsage(chat bus.InboundContext) *bus.ContextUsage {
	msg := bus.InboundMessage{Context: chat}
	route, agent, err := al.resolveMessageRoute(msg)
	if err != nil || agent.Sessions == nil {
		return nil
	}
	sessionKey := al.allocateRouteSession(route, msg).SessionKey
	if len(agent.Sessions.GetHistory(sessionKey)) == 0 {
		return nil
	}
	return al.contextUsage(agent, sessionKey)
}

// showContextUsage updates the meter on the open pages of a chat.
func (al *AgentLoop) showContextUsage(ts *turnState) {
	if ts.chatID == "" || al.channelManager == nil {
		return
	}
	target, ok := al.channelManager.GetChannel(ts.channel)
	if !ok {
		return
	}
	if page, ok := target.(channels.ContextUsageCapable); ok {
		if usage := al.turnContextUsage(ts); usage != nil {
			page.ContextUsageChanged(ts.chatID, usage)
		}
	}
}

// turnContextUsage is contextUsage for a running turn. A turn without a chat, such as that of
// a sub-agent, has no meter.
func (al *AgentLoop) turnContextUsage(ts *turnState) *bus.ContextUsage {
	if ts.opts.NoHistory {
		return nil
	}
	return al.contextUsage(ts.agent, ts.sessionKey)
}

// readByModel returns the messages that the model still reads, and the summary of the others.
func (al *AgentLoop) readByModel(agent *AgentInstance, sessionKey string) ([]providers.Message, string) {
	if al.contextManager != nil {
		// The turn that is running may be writing to the chat.
		resp, err := al.contextManager.Assemble(context.Background(),
			&AssembleRequest{SessionKey: sessionKey, Beside: true})
		if err == nil && resp != nil {
			return resp.History, resp.Summary
		}
	}
	return agent.Sessions.GetHistory(sessionKey), agent.Sessions.GetSummary(sessionKey)
}

// estimateSystemContextTokens returns the system-prompt token estimate and the
// portion contributed by the agent's configured skills. The runtime injects
// those skills every turn (AGENT.md frontmatter or the agent config), so the
// meter must count them too; otherwise it under-reports by thousands of tokens.
func estimateSystemContextTokens(agent *AgentInstance, sessionKey, summary string) (systemTokens, skillTokens int) {
	if agent == nil || agent.ContextBuilder == nil {
		return 0, 0
	}
	skills := agent.ContextBuilder.ResolveActiveSkillsForContext(agent.SkillsFilter)
	skills = agent.ContextBuilder.FilterPersonaActiveSkills(skills, nil)
	base := agent.ContextBuilder.EstimateSystemTokens(sessionKey, summary, nil)
	withSkills := agent.ContextBuilder.EstimateSystemTokens(sessionKey, summary, skills)
	skillTokens = withSkills - base
	if skillTokens < 0 {
		skillTokens = 0
	}
	if agent.Outside != nil {
		withSkills += EstimateMessageTokens(providers.Message{Content: outside.Rule})
	}
	return withSkills, skillTokens
}
