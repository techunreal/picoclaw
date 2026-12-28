package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers"
)

// ContextManager knows what the model reads of a chat. When a chat gets too long is decided
// in compaction.go; a ContextManager only keeps the summary that was written then.
// Exactly ONE ContextManager is active per AgentLoop, selected by config.
type ContextManager interface {
	// Assemble returns the messages that no summary stands for, and the summary.
	Assemble(ctx context.Context, req *AssembleRequest) (*AssembleResponse, error)

	// Summarize puts a summary in the place of messages and of the summary before it. The
	// messages stay in the session. When it fails, nothing changes.
	Summarize(ctx context.Context, req *SummarizeRequest) error

	// Ingest records a message into the ContextManager's own storage.
	// Called after each message is persisted to session JSONL.
	Ingest(ctx context.Context, req *IngestRequest) error

	// Clear removes all stored context for a session (messages, summaries, etc.).
	// Called when the user issues /clear or /reset.
	Clear(ctx context.Context, sessionKey string) error
}

// AssembleRequest is the input to Assemble.
type AssembleRequest struct {
	SessionKey string // session identifier
	// Beside is set for a question that does not belong to the running turn of the chat,
	// which can write to the session at the same time.
	Beside bool
}

// AssembleResponse is the output of Assemble.
type AssembleResponse struct {
	History []providers.Message // assembled conversation history for BuildMessages
	Summary string              // conversation summary embedded into system prompt by BuildMessages
}

// SummarizeRequest is the input to Summarize.
type SummarizeRequest struct {
	SessionKey string
	ID         string
	CreatedAt  time.Time
	Messages   []int // positions in the history that Assemble returned
	Summary    string
	Model      string // that wrote it
	// TokensBefore and TokensAfter are the sizes of the whole prompt.
	TokensBefore int
	TokensAfter  int
	LeftOut      int // messages that are not in the summary, because none could be written
}

// IngestRequest is the input to Ingest.
type IngestRequest struct {
	SessionKey string            // session identifier
	Message    providers.Message // the message just persisted
}

// ContextManagerFactory constructs a ContextManager from config.
// al provides access to the AgentLoop's runtime resources (provider, model, workspace, etc.)
// cfg is the raw JSON configuration from config.json (may be nil).
type ContextManagerFactory func(cfg json.RawMessage, al *AgentLoop) (ContextManager, error)

var (
	cmRegistryMu sync.RWMutex
	cmRegistry   = map[string]ContextManagerFactory{}
)

// RegisterContextManager registers a named ContextManager factory.
func RegisterContextManager(name string, factory ContextManagerFactory) error {
	if name == "" {
		return fmt.Errorf("context manager name is required")
	}
	if factory == nil {
		return fmt.Errorf("context manager %q factory is nil", name)
	}

	cmRegistryMu.Lock()
	defer cmRegistryMu.Unlock()

	if _, exists := cmRegistry[name]; exists {
		return fmt.Errorf("context manager %q is already registered", name)
	}
	cmRegistry[name] = factory
	return nil
}

func lookupContextManager(name string) (ContextManagerFactory, bool) {
	cmRegistryMu.RLock()
	defer cmRegistryMu.RUnlock()

	f, ok := cmRegistry[name]
	return f, ok
}
