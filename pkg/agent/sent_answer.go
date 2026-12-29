package agent

import "context"

// sentAnswer tells the caller of a turn whether the chat already has the answer. Without it
// the caller would send the answer again.
type sentAnswer struct {
	// published: the turn sent the answer as a message, because its stream had failed.
	published bool
	// streamed: the answer grew in the chat. It still has to be published, because the manager
	// of the channels waits for that message: it drops it, and cleans up. If it never came, the
	// manager would drop the answer of a later turn.
	streamed bool
}

type sentAnswerKey struct{}

// withSentAnswer is for one turn. Sub-agents have a context of their own and never report here.
func withSentAnswer(ctx context.Context) (context.Context, *sentAnswer) {
	sent := &sentAnswer{}
	return context.WithValue(ctx, sentAnswerKey{}, sent), sent
}

func sentAnswerFrom(ctx context.Context) *sentAnswer {
	if sent, ok := ctx.Value(sentAnswerKey{}).(*sentAnswer); ok {
		return sent
	}
	return &sentAnswer{}
}

// takeSentAnswer returns the part of the response that the chat does not have yet: all or
// nothing. ctx is the one of the turn.
func (al *AgentLoop) takeSentAnswer(ctx context.Context, target *continuationTarget, response string) string {
	sent := sentAnswerFrom(ctx)
	if response == "" || target == nil || !sent.published && !sent.streamed {
		return response
	}
	al.PublishResponseIfNeeded(ctx, target.Channel, target.ChatID, target.SessionKey, response)
	return ""
}
