package agent

import (
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/outside"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// computeContextUsage estimates current context window consumption for the
// given agent and session. Includes history, system prompt (with dynamic context,
// summary, and skills — mirroring BuildMessages composition), and tool definitions.
// The output reserve (MaxTokens) is not counted as "used" but reduces the
// effective budget, matching isOverContextBudget's compression trigger:
//
//	compress when: history + system + tools + maxTokens > contextWindow
//	equivalent to: history + system + tools > contextWindow - maxTokens
//
// Returns nil when the agent or session is unavailable.
func computeContextUsage(agent *AgentInstance, sessionKey string) *bus.ContextUsage {
	if agent == nil || agent.Sessions == nil {
		return nil
	}
	// The model can be changed while an answer is being published.
	model := agent.ModelSnapshot()
	contextWindow := model.ContextWindow
	if contextWindow <= 0 {
		return nil
	}

	// History tokens
	history := agent.Sessions.GetHistory(sessionKey)
	historyTokens := 0
	for _, m := range withSentInfo(agent.Outside.MarkContent(history)) {
		historyTokens += EstimateMessageTokens(m)
	}
	count := func(estimated int) int {
		return agent.tokenScale.tokens(modelScaleKey(model.Candidates, model.Model), estimated)
	}

	// System message tokens: uses EstimateSystemTokens which mirrors
	// the full system message composition in BuildMessages (static prompt,
	// dynamic context, active skills, summary with wrapping prefix).
	systemTokens, skillTokens := estimateSystemContextTokens(agent, sessionKey, agent.Sessions.GetSummary(sessionKey))

	// Tool definition tokens
	toolTokens := 0
	if agent.Tools != nil {
		toolTokens = EstimateToolDefsTokens(agent.Tools.ToProviderDefs())
	}

	// Used = history + system (includes summary) + tools
	historyTokens, systemTokens, skillTokens = count(historyTokens), count(systemTokens), count(skillTokens)
	usedTokens := historyTokens + systemTokens + count(toolTokens)

	// Effective budget = contextWindow minus output reserve (maxTokens)
	effectiveWindow := contextWindow - model.MaxTokens
	if effectiveWindow < 0 {
		effectiveWindow = contextWindow
	}

	// compressAt = effectiveWindow: aligns with isOverContextBudget's
	// proactive trigger (msgTokens + toolTokens + maxTokens > contextWindow).
	compressAt := effectiveWindow

	// summarizeAt = soft summarization trigger: matches maybeSummarize's
	// threshold (contextWindow * SummarizeTokenPercent / 100).
	//
	// The engine compares this against history-message tokens ONLY (not
	// UsedTokens).  HistoryTokens is exposed alongside UsedTokens so the
	// UI can show both values and avoid user confusion.
	summarizeAt := contextWindow * model.SummarizeTokenPercent / 100
	if summarizeAt <= 0 {
		summarizeAt = compressAt
	}

	usedPercent := 0
	if compressAt > 0 {
		usedPercent = usedTokens * 100 / compressAt
	}
	if usedPercent > 100 {
		usedPercent = 100
	}

	return &bus.ContextUsage{
		UsedTokens:        usedTokens,
		TotalTokens:       contextWindow,
		HistoryTokens:     historyTokens,
		SystemTokens:      systemTokens,
		SkillTokens:       skillTokens,
		CompressAtTokens:  compressAt,
		SummarizeAtTokens: summarizeAt,
		UsedPercent:       usedPercent,
	}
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
