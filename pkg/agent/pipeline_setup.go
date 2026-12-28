// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"
	"strings"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// SetupTurn extracts the one-time initialization phase, returning a
// turnExecution populated with history, messages, and candidate selection.
// It replaces lines 56-145 of the original runTurn.
func (p *Pipeline) SetupTurn(ctx context.Context, ts *turnState) (*turnExecution, error) {
	cfg := p.Cfg
	maxMediaSize := cfg.Agents.Defaults.GetMaxMediaSize()

	var history []providers.Message
	var summary string
	if !ts.opts.NoHistory {
		if regenerateRequested(ts.opts) || editLastRequested(ts.opts) {
			replacement := ""
			useIncomingMedia := editLastRequested(ts.opts)
			if useIncomingMedia {
				replacement = ts.opts.UserMessage
			}
			if err := ts.rewind(ctx, p.ContextManager, replacement, useIncomingMedia); err != nil {
				return nil, &rewindError{requestID: ts.opts.Dispatch.MessageID(), err: err}
			}
			p.al.takeOverFileChanges(ctx, ts)
		}
		if resp, err := p.ContextManager.Assemble(ctx, &AssembleRequest{
			SessionKey: ts.sessionKey,
		}); err != nil {
			// Better a long chat than one that the agent knows nothing of.
			logger.WarnCF("agent", "Could not read the context of the chat", map[string]any{
				"session_key": ts.sessionKey, "error": ts.errorForLog(err),
			})
			history = ts.agent.Sessions.GetHistory(ts.sessionKey)
		} else if resp != nil {
			history = resp.History
			summary = resp.Summary
		}
	}
	ts.outside.checkHistory()
	if !turnProfileSystemPromptOff(ts.profile) {
		ts.undoNote = undoNote(p.al.undoneChanges(ts), ts.agentID)
	}
	if p.al.messageBringsOutsideContent(ts.userMessage, ts.media) {
		ts.outside.mark()
	}

	contextualSkills := ts.activeSkills
	if ts.agent.ContextBuilder != nil {
		contextualSkills = ts.agent.ContextBuilder.ResolveActiveSkillsForContext(ts.activeSkills)
	}
	ts.recordSkillContextSnapshot(skillContextTriggerInitialBuild, contextualSkills)
	initialPromptReq := promptBuildRequestForTurn(ts, history, summary, ts.userMessage, ts.media, cfg)
	initialPromptReq.ActiveSkills = append([]string(nil), contextualSkills...)
	messages := ts.agent.ContextBuilder.BuildMessagesFromPrompt(initialPromptReq)
	currentTurnStart := len(messages)
	if strings.TrimSpace(ts.userMessage) != "" || len(ts.media) > 0 {
		currentTurnStart = len(messages) - 1
	}

	messages = resolveMediaRefs(messages, p.MediaStore, maxMediaSize, currentTurnStart)

	if !ts.opts.NoHistory && (strings.TrimSpace(ts.userMessage) != "" || len(ts.media) > 0) {
		rootMsg := ts.inputMessage()
		ts.agent.Sessions.AddFullMessage(ts.sessionKey, rootMsg)
		ts.recordPersistedMessage(rootMsg)
		ts.ingestMessage(ctx, p.al, rootMsg)
	}

	activeCandidates, activeModel, usedLight := p.al.selectCandidates(ts.agent, ts.userMessage, messages)
	activeProvider := ts.agent.Provider
	if usedLight && ts.agent.LightProvider != nil {
		activeProvider = ts.agent.LightProvider
	}
	activeModelName := strings.TrimSpace(ts.agent.Model)
	if usedLight {
		activeModelName = strings.TrimSpace(sideQuestionModelName(ts.agent, true))
	}
	activeModelName = resolvedCandidateModelName(activeCandidates, activeModelName)

	exec := newTurnExecution(
		ts.agent,
		ts.opts,
		history,
		summary,
		messages,
	)
	exec.currentTurnStart = currentTurnStart
	exec.activeCandidates = activeCandidates
	exec.activeModel = activeModel
	exec.activeModelConfig = resolveActiveModelConfig(
		p.Cfg,
		ts.agent.Workspace,
		activeCandidates,
		activeModel,
		p.Cfg.Agents.Defaults.Provider,
	)
	exec.llmModelName = activeModelName
	exec.activeProvider = activeProvider
	exec.usedLight = usedLight

	return exec, nil
}

func regenerateRequested(opts processOptions) bool {
	if opts.Dispatch.InboundContext == nil {
		return false
	}
	return rawFlag(opts.Dispatch.InboundContext.Raw, "regenerate")
}

func editLastRequested(opts processOptions) bool {
	if opts.Dispatch.InboundContext == nil {
		return false
	}
	return rawFlag(opts.Dispatch.InboundContext.Raw, "edit_last")
}
