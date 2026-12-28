//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
	"github.com/sipeed/picoclaw/pkg/seahorse"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tokenizer"
)

// seahorseContextManager adapts seahorse.Engine to agent.ContextManager.
type seahorseContextManager struct {
	engine   *seahorse.Engine
	sessions session.SessionStore // for startup bootstrap
	al       *AgentLoop           // for resolving the agent that owns a session
}

// newSeahorseContextManager creates a seahorse-backed ContextManager.
func newSeahorseContextManager(_ json.RawMessage, al *AgentLoop) (ContextManager, error) {
	if al == nil {
		return nil, fmt.Errorf("seahorse: AgentLoop is required")
	}

	// Resolve workspace for DB path
	// DB stores session data, so it goes in sessions/ directory
	agent := al.registry.GetDefaultAgent()
	dbPath := filepath.Join(agent.Workspace, "sessions", seahorse.DatabaseFile)

	// Create engine
	engine, err := seahorse.NewEngine(seahorse.Config{
		DBPath: dbPath,
	})
	if err != nil {
		return nil, fmt.Errorf("seahorse: create engine: %w", err)
	}

	mgr := &seahorseContextManager{
		engine:   engine,
		sessions: agent.Sessions,
		al:       al,
	}

	// Register seahorse tools with the agent's tool registry
	retrieval := mgr.engine.GetRetrieval()
	al.RegisterTool(seahorse.NewGrepTool(retrieval))
	al.RegisterTool(seahorse.NewExpandTool(retrieval))

	// Bootstrap all existing sessions at startup
	if agent.Sessions != nil {
		ctx := context.Background()
		for _, sessionKey := range agent.Sessions.ListSessions() {
			mgr.bootstrapSession(ctx, sessionKey)
		}
	}

	return mgr, nil
}

// Assemble returns what the model reads of a chat.
func (m *seahorseContextManager) Assemble(ctx context.Context, req *AssembleRequest) (*AssembleResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("seahorse assemble: nil request")
	}
	if agent := m.incognitoAgent(req.SessionKey); agent != nil {
		resp, _ := assembleSession(agent.Sessions, req.SessionKey)
		return resp, nil
	}
	if m.forgotten(req.SessionKey) {
		return &AssembleResponse{}, nil
	}

	// The database says which messages the model still reads. The messages themselves come
	// from the session, which also knows when they were sent and by whom.
	positions := seahorse.AssembleInput{PositionsOnly: true}
	result, err := m.engine.Assemble(ctx, req.SessionKey, positions)
	if err != nil {
		return nil, fmt.Errorf("seahorse assemble: %w", err)
	}
	if result == nil {
		return &AssembleResponse{}, nil
	}
	stored := m.storedHistory(req.SessionKey)
	if len(stored) > 0 && result.Total != len(stored) && !req.Beside {
		if err := m.ReconcileHistory(ctx, req.SessionKey, stored); err != nil {
			return nil, fmt.Errorf("seahorse assemble: %w", err)
		}
		if result, err = m.engine.Assemble(ctx, req.SessionKey, positions); err != nil {
			return nil, fmt.Errorf("seahorse assemble: %w", err)
		}
	}
	if result.Total == len(stored) {
		history := make([]providers.Message, len(result.Positions))
		for i, position := range result.Positions {
			history[i] = stored[position]
		}
		return &AssembleResponse{History: history, Summary: result.Summary}, nil
	}
	if result, err = m.engine.Assemble(ctx, req.SessionKey, seahorse.AssembleInput{}); err != nil {
		return nil, fmt.Errorf("seahorse assemble: %w", err)
	}
	return &AssembleResponse{History: seahorseToProviderMessages(result), Summary: result.Summary}, nil
}

// Summarize implements ContextManager.
func (m *seahorseContextManager) Summarize(ctx context.Context, req *SummarizeRequest) error {
	if agent := m.incognitoAgent(req.SessionKey); agent != nil {
		return summarizeSession(agent.Sessions, req)
	}
	if m.forgotten(req.SessionKey) {
		return nil
	}
	result, err := m.engine.Assemble(ctx, req.SessionKey, seahorse.AssembleInput{PositionsOnly: true})
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	covered := make([]int, len(req.Messages))
	for n, i := range req.Messages {
		if i < 0 || i >= len(result.Positions) {
			return fmt.Errorf("summary of message %d of %d", i, len(result.Positions))
		}
		covered[n] = result.Positions[i]
	}
	_, err = m.engine.Summarize(ctx, req.SessionKey, seahorse.SummaryInput{
		ID: req.ID, CreatedAt: req.CreatedAt, Positions: covered, Content: req.Summary, Model: req.Model,
		TokenCount:   tokenizer.EstimateMessageTokens(providers.Message{Content: req.Summary}),
		TokensBefore: req.TokensBefore, TokensAfter: req.TokensAfter, LeftOut: req.LeftOut,
	})
	return err
}

func (m *seahorseContextManager) storedHistory(sessionKey string) []providers.Message {
	sessions := m.sessions
	if m.al != nil {
		if agent := m.al.agentForSession(sessionKey); agent != nil {
			sessions = agent.Sessions
		}
	}
	if sessions == nil {
		return nil
	}
	return sessions.GetHistory(sessionKey)
}

// incognitoAgent returns the agent that holds sessionKey as an incognito session,
// or nil for a normal session. The database must never see an incognito session;
// its context comes from the in-memory session store.
func (m *seahorseContextManager) incognitoAgent(sessionKey string) *AgentInstance {
	if m.al == nil {
		return nil
	}
	registry := m.al.GetRegistry()
	if registry == nil {
		return nil
	}
	for _, id := range registry.ListAgentIDs() {
		if agent, ok := registry.GetAgent(id); ok && agent != nil &&
			isIncognitoSession(agent.Sessions, sessionKey) {
			return agent
		}
	}
	return nil
}

// forgotten reports whether the session was deleted. A turn that is still ending must
// not store it again.
func (m *seahorseContextManager) forgotten(sessionKey string) bool {
	return m.al != nil && m.al.isSessionForgotten(sessionKey)
}

// Ingest records a message into seahorse SQLite.
// All existing sessions are bootstrapped at startup, so this only ingests new messages.
func (m *seahorseContextManager) Ingest(ctx context.Context, req *IngestRequest) error {
	if req == nil || m.incognitoAgent(req.SessionKey) != nil || m.forgotten(req.SessionKey) {
		return nil
	}

	msg := providerToSeahorseMessage(req.Message)
	_, err := m.engine.Ingest(ctx, req.SessionKey, []seahorse.Message{msg})
	return err
}

// Clear removes all stored context for a session (seahorse DB + JSONL).
// Close releases the underlying seahorse database handle.
func (m *seahorseContextManager) Close() error {
	if m == nil || m.engine == nil {
		return nil
	}
	return m.engine.Close()
}

func (m *seahorseContextManager) Clear(ctx context.Context, sessionKey string) error {
	if agent := m.incognitoAgent(sessionKey); agent != nil {
		agent.Sessions.SetHistory(sessionKey, []providers.Message{})
		agent.Sessions.SetSummary(sessionKey, "")
		return nil
	}
	if err := m.engine.ClearSession(ctx, sessionKey); err != nil {
		return err
	}
	// The session may belong to a routed (non-default) agent whose JSONL
	// store differs from the bootstrap store, so clear the owner's store.
	sessions := m.sessions
	if m.al != nil {
		if agent := m.al.agentForSession(sessionKey); agent != nil && agent.Sessions != nil {
			sessions = agent.Sessions
		}
	}
	if sessions != nil {
		sessions.SetHistory(sessionKey, []providers.Message{})
		sessions.SetSummary(sessionKey, "")
		return sessions.Save(sessionKey)
	}
	return nil
}

// Rewind implements historyRewinder. The assembler reads SQLite, not the session file.
func (m *seahorseContextManager) Rewind(
	ctx context.Context,
	sessionKey string,
	history []providers.Message,
	replaceFile func() error,
) error {
	if m.incognitoAgent(sessionKey) != nil || m.forgotten(sessionKey) {
		return replaceFile()
	}
	msgs := make([]seahorse.Message, len(history))
	for index, message := range history {
		msgs[index] = providerToSeahorseMessage(message)
	}
	return m.engine.RewindSession(ctx, sessionKey, msgs, replaceFile)
}

// ReconcileHistory implements historyReconciler. Messages up to the first
// difference stay, together with their summaries.
func (m *seahorseContextManager) ReconcileHistory(
	ctx context.Context,
	sessionKey string,
	history []providers.Message,
) error {
	if m.incognitoAgent(sessionKey) != nil || m.forgotten(sessionKey) {
		return nil
	}
	if len(history) == 0 {
		return m.engine.ClearSession(ctx, sessionKey)
	}
	msgs := make([]seahorse.Message, len(history))
	for index, message := range history {
		msgs[index] = providerToSeahorseMessage(message)
	}
	return m.engine.Bootstrap(ctx, sessionKey, msgs)
}

// bootstrapSession reconciles JSONL session history into seahorse SQLite.
func (m *seahorseContextManager) bootstrapSession(ctx context.Context, sessionKey string) {
	if m.sessions == nil {
		return
	}

	history := m.sessions.GetHistory(sessionKey)
	if len(history) == 0 {
		return
	}

	// Convert provider messages to seahorse messages
	msgs := make([]seahorse.Message, len(history))
	for i, h := range history {
		msgs[i] = providerToSeahorseMessage(h)
	}

	if err := m.engine.Bootstrap(ctx, sessionKey, msgs); err != nil {
		logger.WarnCF("seahorse", "bootstrap", map[string]any{
			"session": sessionKey,
			"error":   err.Error(),
		})
	}
}

// providerToSeahorseMessage converts a providers.Message to a seahorse.Message.
func providerToSeahorseMessage(msg protocoltypes.Message) seahorse.Message {
	result := seahorse.Message{
		Role:             msg.Role,
		Content:          msg.Content,
		ModelName:        msg.ModelName,
		ReasoningContent: msg.ReasoningContent,
		TokenCount:       tokenizer.EstimateMessageTokens(msg),
		CreatedAt:        normalizeSeahorseMessageCreatedAt(msg.CreatedAt),
	}

	// Convert ToolCalls → MessageParts
	for _, tc := range msg.ToolCalls {
		part := seahorse.MessagePart{
			Type:       "tool_use",
			Name:       tc.Function.Name,
			Arguments:  tc.Function.Arguments,
			ToolCallID: tc.ID,
		}
		result.Parts = append(result.Parts, part)
	}

	// Convert tool result
	if msg.ToolCallID != "" {
		part := seahorse.MessagePart{
			Type:       "tool_result",
			ToolCallID: msg.ToolCallID,
			Text:       msg.Content,
		}
		result.Parts = append(result.Parts, part)
	}

	// Convert media attachments
	for _, mediaURI := range msg.Media {
		part := seahorse.MessagePart{
			Type:     "media",
			MediaURI: mediaURI,
		}
		result.Parts = append(result.Parts, part)
	}
	// The database keeps only the parts of such a message.
	result.StoreContentInParts()

	return result
}

func normalizeSeahorseMessageCreatedAt(createdAt *time.Time) time.Time {
	if createdAt == nil || createdAt.IsZero() {
		return time.Time{}
	}
	return createdAt.UTC().Truncate(time.Second)
}

// seahorseToProviderMessages converts a seahorse.AssembleResult to []providers.Message.
func seahorseToProviderMessages(result *seahorse.AssembleResult) []protocoltypes.Message {
	messages := make([]protocoltypes.Message, 0, len(result.Messages))

	// Convert assembled messages (which already include summary XML messages)
	for _, msg := range result.Messages {
		pm := protocoltypes.Message{
			Role:             msg.Role,
			Content:          msg.Content,
			ModelName:        msg.ModelName,
			ReasoningContent: msg.ReasoningContent,
		}

		// Reconstruct ToolCalls from parts
		for _, part := range msg.Parts {
			if part.Type == "tool_use" {
				pm.ToolCalls = append(pm.ToolCalls, protocoltypes.ToolCall{
					ID:   part.ToolCallID,
					Type: "function", // Required by OpenAI-compatible APIs (GLM, etc.)
					Function: &protocoltypes.FunctionCall{
						Name:      part.Name,
						Arguments: part.Arguments,
					},
				})
			}
			if part.Type == "tool_result" {
				pm.ToolCallID = part.ToolCallID
				if pm.Content == "" && part.Text != "" {
					pm.Content = part.Text
				}
			}
			if part.Type == "media" && part.MediaURI != "" {
				pm.Media = append(pm.Media, part.MediaURI)
			}
		}

		messages = append(messages, pm)
	}

	return messages
}

func init() {
	if err := RegisterContextManager("seahorse", newSeahorseContextManager); err != nil {
		panic(fmt.Sprintf("register seahorse context manager: %v", err))
	}
}
