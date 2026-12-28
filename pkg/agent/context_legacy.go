package agent

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
)

// legacyContextManager keeps the summaries next to the messages of a session. It is the
// default when no other ContextManager is configured, or when that one cannot start.
type legacyContextManager struct {
	al *AgentLoop
}

func (m *legacyContextManager) Assemble(_ context.Context, req *AssembleRequest) (*AssembleResponse, error) {
	agent := m.al.agentForSession(req.SessionKey)
	if agent == nil || agent.Sessions == nil {
		return &AssembleResponse{}, nil
	}
	resp, _ := assembleSession(agent.Sessions, req.SessionKey)
	return resp, nil
}

func (m *legacyContextManager) Summarize(_ context.Context, req *SummarizeRequest) error {
	agent := m.al.agentForSession(req.SessionKey)
	if agent == nil || agent.Sessions == nil {
		return fmt.Errorf("sessions not initialized")
	}
	return summarizeSession(agent.Sessions, req)
}

// assembleSession returns what the model reads of a session that keeps its own summaries,
// and the positions of these messages in the session.
func assembleSession(sessions session.SessionStore, sessionKey string) (*AssembleResponse, []int) {
	history := sessions.GetHistory(sessionKey)
	if store, ok := sessions.(session.CompactionStore); ok {
		if all := store.Compactions(sessionKey); len(all) > 0 {
			newest := all[len(all)-1]
			rest, positions := newest.Remaining(history)
			return &AssembleResponse{History: rest, Summary: newest.Summary}, positions
		}
	}
	return &AssembleResponse{History: history, Summary: sessions.GetSummary(sessionKey)}, upTo(len(history))
}

func summarizeSession(sessions session.SessionStore, req *SummarizeRequest) error {
	resp, positions := assembleSession(sessions, req.SessionKey)
	covered := make([]int, len(req.Messages))
	for n, i := range req.Messages {
		if i < 0 || i >= len(positions) {
			return fmt.Errorf("summary of message %d of %d", i, len(positions))
		}
		covered[n] = positions[i]
	}
	store, ok := sessions.(session.CompactionStore)
	if !ok { // only the old JSON files, which cannot keep both
		var rest []providers.Message
		for i, msg := range resp.History {
			if len(covered) > 0 && covered[0] == i {
				covered = covered[1:]
				continue
			}
			rest = append(rest, msg)
		}
		sessions.SetHistory(req.SessionKey, rest)
		sessions.SetSummary(req.SessionKey, req.Summary)
		return sessions.Save(req.SessionKey)
	}
	c := session.Compaction{
		ID: uuid.NewString(), CreatedAt: sentNow(providers.Message{}).CreatedAt.UTC(), Summary: req.Summary,
		TokensBefore: req.TokensBefore, TokensAfter: req.TokensAfter, LeftOut: req.LeftOut,
	}
	if all := store.Compactions(req.SessionKey); len(all) > 0 {
		c.Ranges = all[len(all)-1].Ranges
	}
	c.Cover(covered)
	return store.AddCompaction(req.SessionKey, c)
}

func (m *legacyContextManager) Ingest(_ context.Context, _ *IngestRequest) error {
	// Messages are persisted by Sessions JSONL.
	return nil
}

func (m *legacyContextManager) Clear(_ context.Context, sessionKey string) error {
	// Routed (non-default) agents keep history in their own session store,
	// so resolve the owning agent instead of assuming the default one.
	agent := m.al.agentForSession(sessionKey)
	if agent == nil || agent.Sessions == nil {
		return fmt.Errorf("sessions not initialized")
	}
	agent.Sessions.SetHistory(sessionKey, []providers.Message{})
	agent.Sessions.SetSummary(sessionKey, "")
	return agent.Sessions.Save(sessionKey)
}
