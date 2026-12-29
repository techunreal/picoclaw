package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
	"github.com/sipeed/picoclaw/pkg/session"
)

// rawResultShown marks a background result that the chat has already displayed.
const rawResultShown = "result_shown"

// rawResultLabel is the name that the model gave the task.
const rawResultLabel = "result_label"

// publishBackgroundResult sends the result of a background tool to the chat that started
// it, as a message on the "system" channel. The session key says which chat, because the
// address alone does not: every agent has its own session for it.
func (al *AgentLoop) publishBackgroundResult(ts *turnState, toolName, label, content string, shown bool) {
	root := ts.root()
	raw := map[string]string{rawResultLabel: label}
	if ts.isIncognito() {
		raw["incognito"] = "true"
	}
	if shown {
		raw[rawResultShown] = "true"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := al.bus.PublishInbound(ctx, bus.InboundMessage{
		Context: bus.InboundContext{
			Raw:      raw,
			Channel:  "system",
			ChatID:   fmt.Sprintf("%s:%s", ts.channel, ts.chatID),
			ChatType: "direct",
			SenderID: "async:" + toolName,
			AgentID:  root.agentID,
		},
		SessionKey: root.sessionKey,
		Content:    content,
	})
	if err != nil {
		logger.WarnCF("agent", "Could not deliver a background result", map[string]any{
			"tool": toolName, "error": err.Error(),
		})
		reportOrphanResult(al, ts, "", orphanNotPublished)
	}
}

func isBackgroundResult(msg bus.InboundMessage) bool {
	return msg.Channel == "system" && msg.SessionKey != ""
}

// messageOrigin returns the channel and chat that a message belongs to. A background
// result names them in its chat ID.
func messageOrigin(msg bus.InboundMessage) (channel, chatID string) {
	if msg.Channel != "system" {
		return msg.Channel, msg.ChatID
	}
	if channel, chatID, ok := strings.Cut(msg.ChatID, ":"); ok && channel != "" {
		return channel, chatID
	}
	return "cli", msg.ChatID
}

// backgroundResultMessage is what the history of the chat gets.
func backgroundResultMessage(msg bus.InboundMessage) providers.Message {
	message := promptMessageWithMetadata(providers.Message{
		Role: "user",
		Content: protocoltypes.BackgroundResultText(
			strings.TrimPrefix(msg.SenderID, "async:"), msg.Context.Raw[rawResultLabel], msg.Content),
		Origin: protocoltypes.OriginRuntime,
	}, PromptLayerTurn, PromptSlotSubTurn, PromptSourceSubTurnResult)
	if msg.Context.Raw[rawResultShown] == "true" {
		message.Origin = protocoltypes.OriginBackgroundResult
	}
	return message
}

// processBackgroundResult lets the agent that started a background task read its result,
// in the same session.
func (al *AgentLoop) processBackgroundResult(ctx context.Context, msg bus.InboundMessage) (string, error) {
	agent, ok := al.GetRegistry().GetAgent(msg.Context.AgentID)
	if !ok {
		return "", nil // deleted in the meantime
	}
	channel, chatID := messageOrigin(msg)
	result := backgroundResultMessage(msg)
	inbound := &bus.InboundContext{
		Channel: channel, ChatID: chatID, ChatType: "direct", SenderID: msg.SenderID, AgentID: agent.ID,
	}
	if isIncognitoMessage(msg.Context.Raw) {
		inbound.Raw = map[string]string{"incognito": "true"}
	}

	if constants.IsInternalChannel(channel) {
		// Nobody reads an answer there, but the session keeps the result.
		applyInboundIncognito(agent.Sessions, msg.SessionKey, inbound.Raw)
		agent.Sessions.AddFullMessage(msg.SessionKey, result)
		if al.contextManager == nil {
			return "", nil
		}
		return "", al.contextManager.Ingest(ctx, &IngestRequest{SessionKey: msg.SessionKey, Message: result})
	}

	resetSentInRound(agent, msg.SessionKey)
	opts, err := resolveTurnProfileOptions(al.GetConfig(), processOptions{
		Dispatch: DispatchRequest{
			SessionKey: msg.SessionKey, InboundContext: inbound, UserMessage: result.Content,
		},
		InputOrigin:             result.Origin,
		SenderID:                msg.SenderID,
		DefaultResponse:         "Background task completed.",
		AllowInterimPicoPublish: true,
	})
	if err != nil {
		return "", err
	}
	if session.IsCronRun(msg.SessionKey) {
		defer al.forgetFinishedRun(msg.SessionKey)
	}
	return al.runAgentLoop(ctx, agent, opts)
}
