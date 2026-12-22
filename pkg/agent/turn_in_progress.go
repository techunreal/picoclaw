package agent

import (
	"context"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const turnInProgressReply = "The current turn is still running. Wait for it to finish or stop it, then try again."

// isRewindRequest reports whether the message asks to regenerate or edit the
// last turn. Such a request replaces history, so it cannot steer a running turn.
func isRewindRequest(raw map[string]string) bool {
	return rawFlag(raw, "regenerate") || rawFlag(raw, "edit_last")
}

func rawFlag(raw map[string]string, key string) bool {
	return strings.EqualFold(strings.TrimSpace(raw[key]), "true")
}

func (al *AgentLoop) turnStateChannel(name string) channels.TurnStateCapable {
	if al.channelManager == nil {
		return nil
	}
	channel, ok := al.channelManager.GetChannel(name)
	if !ok {
		return nil
	}
	capable, _ := channel.(channels.TurnStateCapable)
	return capable
}

// reportTurn tells the channel that a turn started and returns the function that
// reports its end.
func (al *AgentLoop) reportTurn(channel, chatID string) func() {
	capable := al.turnStateChannel(channel)
	if capable == nil {
		return func() {}
	}
	capable.TurnStarted(chatID)
	return func() { capable.TurnEnded(chatID) }
}

func (al *AgentLoop) rejectRewindDuringTurn(ctx context.Context, msg bus.InboundMessage, sessionKey string) {
	logger.InfoCF("agent", "Rejected regenerate/edit while a turn is running", map[string]any{
		"channel":     msg.Channel,
		"chat_id":     msg.ChatID,
		"session_key": sessionKey,
	})
	if capable := al.turnStateChannel(msg.Channel); capable != nil {
		capable.RejectTurnInProgress(msg.ChatID, msg.Context.MessageID)
		return
	}
	al.PublishResponseIfNeeded(ctx, msg.Channel, msg.ChatID, sessionKey, turnInProgressReply)
}
