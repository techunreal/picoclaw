// PicoClaw - Ultra-lightweight personal AI agent

package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
	"github.com/sipeed/picoclaw/pkg/utils"
)

func (al *AgentLoop) buildContinuationTarget(msg bus.InboundMessage) (*continuationTarget, error) {
	if isBackgroundResult(msg) {
		channel, chatID := messageOrigin(msg)
		if constants.IsInternalChannel(channel) {
			return nil, nil
		}
		return &continuationTarget{SessionKey: msg.SessionKey, Channel: channel, ChatID: chatID}, nil
	}
	if msg.Channel == "system" {
		return nil, nil
	}

	route, _, err := al.resolveMessageRoute(msg)
	if err != nil {
		return nil, err
	}
	allocation := al.allocateRouteSession(route, msg)

	return &continuationTarget{
		SessionKey: resolveScopeKey(allocation.SessionKey, msg.SessionKey),
		Channel:    msg.Channel,
		ChatID:     msg.ChatID,
	}, nil
}

func (al *AgentLoop) ProcessDirect(
	ctx context.Context,
	content, sessionKey string,
) (string, error) {
	return al.ProcessDirectWithChannel(ctx, content, sessionKey, "cli", "direct")
}

func (al *AgentLoop) ProcessDirectWithChannel(
	ctx context.Context,
	content, sessionKey, channel, chatID string,
) (string, error) {
	return al.ProcessAsAgent(ctx, "", content, sessionKey, channel, chatID)
}

// ProcessAsAgent is ProcessDirectWithChannel for a certain agent. Without an ID the
// routing rules choose the agent. It returns what still has to be sent: nothing when the
// answer grew in a chat.
func (al *AgentLoop) ProcessAsAgent(
	ctx context.Context,
	agentID, content, sessionKey, channel, chatID string,
) (string, error) {
	if err := al.ensureHooksInitialized(ctx); err != nil {
		return "", err
	}
	if err := al.ensureMCPInitialized(ctx); err != nil {
		return "", err
	}

	msg := bus.InboundMessage{
		Context: bus.InboundContext{
			Channel:  channel,
			ChatID:   chatID,
			ChatType: "direct",
			SenderID: "cron",
			AgentID:  agentID,
		},
		Content:    content,
		SessionKey: sessionKey,
	}
	if tools.ToolIncognito(ctx) {
		msg.Context.Raw = map[string]string{"incognito": "true"}
	}

	if run := permission.UnattendedFrom(ctx); run != nil {
		// Results of its background tasks come after the run, without this context.
		al.permissions.jobs.Store(sessionKey, run)
		defer al.forgetFinishedRun(sessionKey)
	}

	defer func() {
		if target, err := al.buildContinuationTarget(msg); err == nil && target != nil {
			al.startWaitingCompact(ctx, target.SessionKey)
		}
	}()
	turnCtx, _ := withSentAnswer(ctx)
	response, err := al.processMessage(turnCtx, msg)
	if err != nil {
		return response, err
	}
	// A background result can arrive too late for the running turn. Nobody else looks
	// into the queue of this session.
	target, targetErr := al.buildContinuationTarget(msg)
	if targetErr != nil {
		return response, nil
	}
	response = al.takeSentAnswer(turnCtx, target, response)
	continued, err := al.drainQueuedSteeringContinuations(ctx, target)
	if continued != "" && response != "" {
		response += "\n\n"
	}
	return response + continued, err
}

// ChatIsOpen reports whether someone sees messages to the chat right now. Only the Web UI
// can tell; other channels deliver later.
func (al *AgentLoop) ChatIsOpen(channel, chatID string) bool {
	if al.channelManager == nil {
		return false
	}
	target, ok := al.channelManager.GetChannel(channel)
	if !ok {
		return false
	}
	if capable, ok := target.(channels.OpenChatCapable); ok {
		return capable.ChatIsOpen(chatID)
	}
	return true
}

// ReleaseIncognitoSession drops the messages of a finished incognito run. The session
// stays marked, so nothing that ends later can reach the disk.
func (al *AgentLoop) ReleaseIncognitoSession(sessionKey string) {
	al.fileChanges.ForgetIncognito(sessionKey)
	registry := al.GetRegistry()
	for _, id := range registry.ListAgentIDs() {
		if agent, ok := registry.GetAgent(id); ok && isIncognitoSession(agent.Sessions, sessionKey) {
			agent.Sessions.(session.EphemeralSessionStore).ClearEphemeralSession(sessionKey)
		}
	}
}

// AgentExecPermission reports whether an agent exists and may use exec. AGENT.md is
// read again, so removing exec there counts before the next restart.
func (al *AgentLoop) AgentExecPermission(agentID string) (exists, allowed bool) {
	if strings.TrimSpace(agentID) == "" {
		return false, false
	}
	agent, ok := al.GetRegistry().GetAgent(agentID)
	if !ok {
		return false, false
	}
	if _, ok := agent.Tools.Get("exec"); !ok {
		return true, false
	}
	names, limited := AgentDefinitionTools(agent.Workspace)
	return true, !limited || slices.Contains(names, "exec")
}

func (al *AgentLoop) ProcessHeartbeat(
	ctx context.Context,
	content, channel, chatID string,
) (string, error) {
	if err := al.ensureHooksInitialized(ctx); err != nil {
		return "", err
	}
	if err := al.ensureMCPInitialized(ctx); err != nil {
		return "", err
	}

	agent := al.GetRegistry().GetDefaultAgent()
	if agent == nil {
		return "", fmt.Errorf("no default agent for heartbeat")
	}
	ctx = permission.WithUnattended(ctx, &permission.Unattended{Skip: func(step permission.Skipped) {
		logger.WarnCF("heartbeat", "A step was skipped, because it needs permission and nobody is there to ask",
			map[string]any{"kind": string(step.Kind), "action": step.Action})
	}})
	dispatch := DispatchRequest{
		SessionKey:  "heartbeat",
		UserMessage: content,
	}
	if channel != "" || chatID != "" {
		dispatch.InboundContext = &bus.InboundContext{
			Channel:  channel,
			ChatID:   chatID,
			ChatType: "direct",
			SenderID: "heartbeat",
		}
	}
	return al.runAgentLoop(ctx, agent, processOptions{
		Dispatch:             dispatch,
		DefaultResponse:      defaultResponse,
		SendResponse:         false,
		SuppressToolFeedback: true,
		NoHistory:            true, // Don't load session history for heartbeat
	})
}

func (al *AgentLoop) prepareInboundMessageForAgent(
	ctx context.Context,
	msg bus.InboundMessage,
) bus.InboundMessage {
	msg = bus.NormalizeInboundMessage(msg)

	var hadAudio bool
	msg, hadAudio = al.transcribeAudioInMessage(ctx, msg)

	// For audio messages the placeholder was deferred by the channel.
	// Now that transcription (and optional feedback) is done, send it.
	if hadAudio && al.channelManager != nil {
		al.channelManager.SendPlaceholder(ctx, msg.Channel, msg.ChatID)
	}

	return msg
}

func (al *AgentLoop) processMessage(ctx context.Context, msg bus.InboundMessage) (string, error) {
	al.markIncognito(&msg)
	msg = al.prepareInboundMessageForAgent(ctx, msg)

	// Add message preview to log (show full content for error messages)
	var logContent string
	if isIncognitoMessage(msg.Context.Raw) {
		logContent = tools.IncognitoLogText
	} else if strings.Contains(msg.Content, "Error:") || strings.Contains(msg.Content, "error") {
		logContent = msg.Content // Full content for errors
	} else {
		logContent = utils.Truncate(msg.Content, 80)
	}
	logger.InfoCF(
		"agent",
		fmt.Sprintf("Processing message from %s:%s: %s", msg.Channel, msg.SenderID, logContent),
		map[string]any{
			"channel":     msg.Channel,
			"chat_id":     msg.ChatID,
			"sender_id":   msg.SenderID,
			"session_key": msg.SessionKey,
		},
	)

	if isBackgroundResult(msg) {
		return al.processBackgroundResult(ctx, msg)
	}

	if msg.Channel == "system" {
		logger.WarnCF("agent", "Ignored a system message without a session", map[string]any{"sender_id": msg.SenderID})
		return "", nil
	}

	route, agent, routeErr := al.resolveMessageRoute(msg)
	if routeErr != nil {
		return "", routeErr
	}

	allocation := al.allocateRouteSession(route, msg)

	// Resolve session key from the route allocation, while preserving explicit
	// agent-scoped keys supplied by the caller.
	scopeKey := resolveScopeKey(allocation.SessionKey, msg.SessionKey)
	sessionKey := scopeKey

	// Reset message-tool state for this round so we don't skip publishing due to a previous round.
	resetSentInRound(agent, sessionKey)

	logger.InfoCF("agent", "Routed message",
		map[string]any{
			"agent_id":           agent.ID,
			"scope_key":          scopeKey,
			"session_key":        sessionKey,
			"matched_by":         route.MatchedBy,
			"route_agent":        route.AgentID,
			"route_channel":      route.Channel,
			"route_main_session": allocation.MainSessionKey,
		})

	opts := processOptions{
		Dispatch: DispatchRequest{
			SessionKey:     sessionKey,
			SessionAliases: buildSessionAliases(sessionKey, append(allocation.SessionAliases, msg.SessionKey)...),
			InboundContext: cloneInboundContext(&msg.Context),
			RouteResult:    cloneResolvedRoute(&route),
			SessionScope:   session.CloneScope(&allocation.Scope),
			UserMessage:    msg.Content,
			Media:          append([]string(nil), msg.Media...),
		},
		SenderID:                msg.SenderID,
		SenderDisplayName:       msg.Sender.DisplayName,
		DefaultResponse:         defaultResponse,
		SendResponse:            false,
		AllowInterimPicoPublish: true,
	}
	var err error
	opts, err = resolveTurnProfileOptions(al.GetConfig(), opts)
	if err != nil {
		return "", err
	}

	// context-dependent commands check their own Runtime fields and report
	// "unavailable" when the required capability is nil.
	if response, handled := al.handleCommand(ctx, msg, agent, &opts); handled {
		return response, nil
	}

	if pending := al.takePendingSkills(opts.Dispatch.SessionKey); len(pending) > 0 {
		opts.ForcedSkills = append(opts.ForcedSkills, pending...)
		logger.InfoCF("agent", "Applying pending skill override",
			map[string]any{
				"session_key": opts.Dispatch.SessionKey,
				"skills":      strings.Join(pending, ","),
			})
	}

	response, err := al.runAgentLoop(ctx, agent, opts)
	if err == nil {
		al.maybeAutoWriteMemory(agent, opts, response)
	}
	return response, err
}

func (al *AgentLoop) resolveMessageRoute(msg bus.InboundMessage) (routing.ResolvedRoute, *AgentInstance, error) {
	registry := al.GetRegistry()
	inboundCtx := normalizedInboundContext(msg)
	route := registry.ResolveRoute(inboundCtx)

	if registry.isRemoved(route.AgentID) {
		return routing.ResolvedRoute{}, nil, errAgentRemoved(route.AgentID)
	}
	agent, ok := registry.GetAgent(route.AgentID)
	if !ok {
		agent = registry.GetDefaultAgent()
	}
	if agent == nil {
		return routing.ResolvedRoute{}, nil, fmt.Errorf("no agent available for route (agent_id=%s)", route.AgentID)
	}

	return route, agent, nil
}

func (al *AgentLoop) allocateRouteSession(route routing.ResolvedRoute, msg bus.InboundMessage) session.Allocation {
	return session.AllocateRouteSession(session.AllocationInput{
		AgentID:       route.AgentID,
		Context:       normalizedInboundContext(msg),
		SessionPolicy: route.SessionPolicy,
	})
}
