package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/commands"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// compactForUser runs /compact and returns the reply.
func (al *AgentLoop) compactForUser(ctx context.Context, agent *AgentInstance, opts processOptions, focus string) string {
	before, after, err := al.compactChat(ctx, agent, opts, focus)
	switch {
	case err == nil && al.showsCompactions(opts.Dispatch.Channel()):
		return "" // the chat has a line for it
	case err == nil:
		return fmt.Sprintf("Older messages were summarized · %s → %s tokens", shortTokens(before), shortTokens(after))
	case ctx.Err() != nil: // PicoClaw ends
		return ""
	case errors.Is(err, context.Canceled):
		return "Stopped. The chat stays as it was."
	case errors.Is(err, errNothingToSummarize):
		return "There is nothing to summarize yet."
	case errors.Is(err, errSummaryNotShorter):
		return "The summary was not shorter than the messages, so the chat stays as it was."
	}
	return "The older messages could not be summarized, so the chat stays as it was: " + err.Error()
}

// shortTokens writes 43210 as 43k and 6420 as 6.4k.
func shortTokens(tokens int) string {
	if tokens < 1000 {
		return fmt.Sprint(tokens)
	}
	if tokens < 9950 {
		return strconv.FormatFloat(math.Round(float64(tokens)/100)/10, 'f', -1, 64) + "k"
	}
	return fmt.Sprintf("%.0fk", math.Round(float64(tokens)/1000))
}

// queueCompact keeps a /compact that came while the chat is busy. It must not go to the
// model as a message, and the answer that is being written has to be part of the summary.
func (al *AgentLoop) queueCompact(ctx context.Context, msg bus.InboundMessage, sessionKey string) bool {
	if name, ok := commands.CommandName(msg.Content); !ok || name != commands.CompactCommand {
		return false
	}
	al.waitingCompacts.Store(sessionKey, msg)
	if al.showsCompactions(msg.Channel) {
		al.compactionWaiting(msg, true)
	} else {
		al.PublishResponseIfNeeded(ctx, msg.Channel, msg.ChatID, sessionKey, "Will compact after this answer.")
	}
	if al.getActiveTurnState(sessionKey) == nil {
		// The answer ended just now, so nobody may be left to look for the command. The loop
		// that takes the messages must not wait for room in its own queue.
		go al.startWaitingCompact(ctx, sessionKey)
	}
	return true
}

// startWaitingCompact sends a /compact again, once the chat has nothing else to do.
func (al *AgentLoop) startWaitingCompact(ctx context.Context, sessionKey string) {
	waiting, ok := al.waitingCompacts.LoadAndDelete(sessionKey)
	if !ok {
		return
	}
	al.compactionWaiting(waiting.(bus.InboundMessage), false)
	if ctx.Err() != nil {
		return
	}
	if err := al.bus.PublishInbound(ctx, waiting.(bus.InboundMessage)); err != nil {
		logger.WarnCF("agent", "Could not start the summary that the user asked for",
			map[string]any{"session_key": sessionKey, "error": err.Error()})
	}
}
