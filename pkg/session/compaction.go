package session

import (
	"context"
	"log"
	"slices"

	"github.com/sipeed/picoclaw/pkg/memory"
)

// Compaction is a summary that the model reads in place of older messages.
type Compaction = memory.Compaction

// CompactionView is what the chat shows of a summary.
type CompactionView = memory.CompactionView

// CompactionStore keeps the summaries of a session next to its history. Those of an
// incognito session are only in memory.
type CompactionStore interface {
	AddCompaction(sessionKey string, c Compaction) error
	Compactions(sessionKey string) []Compaction
}

type compactingStore interface {
	AddCompaction(ctx context.Context, sessionKey string, c memory.Compaction) error
	Compactions(ctx context.Context, sessionKey string) ([]memory.Compaction, error)
}

func (b *JSONLBackend) AddCompaction(sessionKey string, c Compaction) error {
	sessionKey = b.resolveSessionKey(sessionKey)
	if b.ephemeralAddCompaction(sessionKey, c) || b.isForgotten(sessionKey) {
		return nil
	}
	if store, ok := b.store.(compactingStore); ok {
		return store.AddCompaction(context.Background(), sessionKey, c)
	}
	return nil
}

func (b *JSONLBackend) Compactions(sessionKey string) []Compaction {
	sessionKey = b.resolveSessionKey(sessionKey)
	if all, ok := b.ephemeralCompactions(sessionKey); ok {
		return all
	}
	store, ok := b.store.(compactingStore)
	if !ok {
		return nil
	}
	all, err := store.Compactions(context.Background(), sessionKey)
	if err != nil {
		log.Printf("session: get compactions: %v", err)
	}
	return all
}

func (b *JSONLBackend) ephemeralAddCompaction(sessionKey string, c Compaction) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if ok {
		state.compactions = append(slices.Clone(state.compactions), c)
	}
	return ok
}

func (b *JSONLBackend) ephemeralCompactions(sessionKey string) ([]Compaction, bool) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return nil, false
	}
	return state.compactions, true
}
