package agent

import (
	"context"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/common"
)

const metadataKeyStopped = "stopped"

// partialAnswer is what the running model call has streamed so far.
type partialAnswer struct {
	content   string
	reasoning string
	modelName string
	publisher *streamingChunkPublisher
}

// historyReconciler is implemented by context managers with their own copy of
// the history. It replaces the messages that no longer match.
type historyReconciler interface {
	ReconcileHistory(ctx context.Context, sessionKey string, history []providers.Message) error
}

// markStoppedByUser makes the abort keep the turn. Other aborts, such as a hook
// that rejects the turn, still roll it back.
func (ts *turnState) markStoppedByUser() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.stoppedByUser = true
}

func (ts *turnState) isStoppedByUser() bool {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.stoppedByUser
}

func (ts *turnState) setPartialAnswer(partial *partialAnswer) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.partial = partial
}

func (ts *turnState) updatePartialAnswer(content, reasoning string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.partial == nil {
		return
	}
	if strings.TrimSpace(content) != "" {
		ts.partial.content = content
	}
	if strings.TrimSpace(reasoning) != "" {
		ts.partial.reasoning = reasoning
	}
}

// completePartialAnswer replaces the streamed text with the finished answer, in
// case the stop arrives before the turn has stored it.
func (ts *turnState) completePartialAnswer(content, reasoning, modelName string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.partial == nil {
		ts.partial = &partialAnswer{}
	}
	ts.partial.content = content
	ts.partial.reasoning = reasoning
	ts.partial.modelName = modelName
}

func (ts *turnState) takePartialAnswer() partialAnswer {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	partial := ts.partial
	ts.partial = nil
	if partial == nil {
		return partialAnswer{}
	}
	return *partial
}

// finishStoppedTurn ends a turn that the user stopped. The question, the finished
// tool calls and the text shown so far stay in the chat.
func (al *AgentLoop) finishStoppedTurn(ts *turnState) (turnResult, error) {
	// The turn context is already canceled.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	partial := ts.takePartialAnswer()
	msg := providers.Message{
		Role:             "assistant",
		Content:          common.VisibleStreamContent(partial.content),
		ReasoningContent: partial.reasoning,
		ModelName:        partial.modelName,
		Stopped:          true,
	}
	var err error
	if !ts.opts.NoHistory {
		err = al.storeStoppedTurn(ctx, ts, msg)
	}
	al.publishStoppedAnswer(ctx, ts, partial, msg)
	return turnResult{status: TurnEndStatusAborted}, err
}

func (al *AgentLoop) storeStoppedTurn(ctx context.Context, ts *turnState, stopped providers.Message) error {
	sessions := ts.agent.Sessions
	if len(ts.persistedMessagesSnapshot()) == 0 &&
		(strings.TrimSpace(ts.userMessage) != "" || len(ts.media) > 0) {
		question := ts.inputMessage()
		sessions.AddFullMessage(ts.sessionKey, question)
		ts.recordPersistedMessage(question)
		ts.ingestMessage(ctx, al, question)
	}

	history, unfinished := dropUnfinishedToolCalls(sessions.GetHistory(ts.sessionKey))
	if unfinished == nil {
		sessions.AddFullMessage(ts.sessionKey, stopped)
		ts.ingestMessage(ctx, al, stopped)
		return sessions.Save(ts.sessionKey)
	}

	if stopped.Content == "" && len(unfinished.ToolCalls) == 0 {
		// No call of this message is left, so its text becomes the answer.
		stopped.Content = unfinished.Content
		stopped.ReasoningContent = unfinished.ReasoningContent
		stopped.ModelName = unfinished.ModelName
		stopped.CreatedAt = unfinished.CreatedAt
	}
	sessions.SetHistory(ts.sessionKey, history)
	sessions.AddFullMessage(ts.sessionKey, stopped)
	al.reconcileContext(ctx, ts)
	return sessions.Save(ts.sessionKey)
}

// reconcileContext gives a context manager with its own copy the history of the session,
// after messages were taken out of it.
func (al *AgentLoop) reconcileContext(ctx context.Context, ts *turnState) {
	reconciler, ok := al.contextManager.(historyReconciler)
	if !ok || ts.isIncognito() {
		return
	}
	if err := reconciler.ReconcileHistory(ctx, ts.sessionKey, ts.agent.Sessions.GetHistory(ts.sessionKey)); err != nil {
		logger.WarnCF("agent", "Could not update the context store", map[string]any{
			"session_key": ts.sessionKey,
			"error":       ts.errorForLog(err),
		})
	}
}

// dropUnfinishedToolCalls removes the calls without a result from the last tool
// round. It returns the changed message, or nil when every call has a result.
// Without any finished call the whole message is removed.
func dropUnfinishedToolCalls(history []providers.Message) ([]providers.Message, *providers.Message) {
	last := len(history) - 1
	for last >= 0 && len(history[last].ToolCalls) == 0 {
		if history[last].Role != "tool" {
			return history, nil
		}
		last--
	}
	if last < 0 {
		return history, nil
	}

	finished := make(map[string]bool)
	for _, msg := range history[last+1:] {
		finished[msg.ToolCallID] = true
	}
	message := history[last]
	message.ToolCalls = nil
	for _, call := range history[last].ToolCalls {
		if finished[call.ID] {
			message.ToolCalls = append(message.ToolCalls, call)
		}
	}
	if len(message.ToolCalls) == len(history[last].ToolCalls) {
		return history, nil
	}

	kept := append([]providers.Message(nil), history[:last]...)
	if len(message.ToolCalls) > 0 {
		kept = append(kept, message)
		kept = append(kept, history[last+1:]...)
	}
	return kept, &message
}

// publishStoppedAnswer marks the answer in the Web chat as stopped. Other
// channels get the reply of the stop command.
func (al *AgentLoop) publishStoppedAnswer(
	ctx context.Context, ts *turnState, partial partialAnswer, msg providers.Message,
) {
	if ts.channel != "pico" {
		return
	}
	if partial.publisher != nil {
		if err := partial.publisher.FinalizeReasoning(ctx, partial.reasoning); err != nil {
			logger.WarnCF("agent", "Could not send the stopped reasoning", map[string]any{"error": err.Error()})
		}
		if partial.publisher.Published() {
			err := partial.publisher.FinalizeStopped(ctx, msg.Content)
			if err == nil {
				return
			}
			logger.WarnCF("agent", "Could not mark the stream as stopped", map[string]any{"error": err.Error()})
		}
	}
	// Text from before a running tool call is already in the chat, so the note
	// carries no text of its own.
	note := outboundMessageForTurnWithOptions(ts, "", outboundTurnMessageOptions{
		modelName: partial.modelName,
		raw:       map[string]string{metadataKeyStopped: "true"},
	})
	if err := al.bus.PublishOutbound(ctx, note); err != nil {
		logger.WarnCF("agent", "Could not send the stopped note", map[string]any{"error": err.Error()})
	}
}

// FinalizeStopped sends the last text of a stopped stream and marks it.
func (p *streamingChunkPublisher) FinalizeStopped(ctx context.Context, content string) error {
	streamer, ok := p.streamer.(bus.StoppableStreamer)
	if !ok {
		return p.Finalize(ctx, content, nil)
	}
	return streamer.FinalizeStopped(ctx, content)
}
