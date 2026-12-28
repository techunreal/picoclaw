package session

import (
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// maxEphemeralSessions bounds memory use when incognito chats are abandoned
// before the gateway restarts. The least recently used session loses its
// messages first, but its key stays marked as incognito.
const maxEphemeralSessions = 64

type ephemeralSession struct {
	messages      []providers.Message
	summary       string
	compactions   []Compaction
	scope         *SessionScope
	aliases       []string
	memoryEnabled *bool
	outside       *bool
	lastUsed      uint64 // value of ephemeralClock at the last access
}

func (b *JSONLBackend) isEphemeralKey(sessionKey string) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	_, ok := b.ephemeral[sessionKey]
	return ok
}

// IsSessionEphemeral reports whether a session must stay in memory only.
func (b *JSONLBackend) IsSessionEphemeral(sessionKey string) bool {
	return b.isEphemeralKey(strings.TrimSpace(sessionKey))
}

// SetSessionEphemeral puts a session into memory-only mode (or restores the
// normal persisted mode). Incognito sessions default to memory disabled.
func (b *JSONLBackend) SetSessionEphemeral(sessionKey string, ephemeral bool) {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return
	}
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	if !ephemeral {
		delete(b.ephemeral, sessionKey)
		return
	}
	if b.ephemeral == nil {
		b.ephemeral = make(map[string]*ephemeralSession)
	}
	if _, exists := b.ephemeral[sessionKey]; !exists {
		b.ephemeral[sessionKey] = nil
	}
	b.ephemeralStateLocked(sessionKey)
}

// ClearEphemeralSession drops the messages of an incognito session and keeps its mark.
func (b *JSONLBackend) ClearEphemeralSession(sessionKey string) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	if _, ok := b.ephemeral[sessionKey]; ok {
		b.ephemeral[sessionKey] = nil
	}
}

// ephemeralStateLocked returns the in-memory state of an incognito session. The
// map keeps a nil entry for a session whose messages were evicted: it restarts
// empty instead of falling through to the persistent store.
func (b *JSONLBackend) ephemeralStateLocked(sessionKey string) (*ephemeralSession, bool) {
	state, ok := b.ephemeral[sessionKey]
	if !ok {
		return nil, false
	}
	if state == nil {
		b.evictLeastRecentEphemeralLocked()
		disabled := false
		state = &ephemeralSession{memoryEnabled: &disabled}
		b.ephemeral[sessionKey] = state
	}
	b.ephemeralClock++
	state.lastUsed = b.ephemeralClock
	return state, true
}

func (b *JSONLBackend) evictLeastRecentEphemeralLocked() {
	live := 0
	var oldestKey string
	var oldest uint64
	for key, state := range b.ephemeral {
		if state == nil {
			continue
		}
		live++
		if oldestKey == "" || state.lastUsed < oldest {
			oldestKey = key
			oldest = state.lastUsed
		}
	}
	if live >= maxEphemeralSessions {
		b.ephemeral[oldestKey] = nil
	}
}

func (b *JSONLBackend) ephemeralAddMessage(sessionKey, role, content string) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return false
	}
	now := time.Now()
	state.messages = append(state.messages, providers.Message{Role: role, Content: content, CreatedAt: &now})
	return true
}

func (b *JSONLBackend) ephemeralAddFullMessage(sessionKey string, msg providers.Message) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return false
	}
	if msg.CreatedAt == nil { // as in a stored session
		now := time.Now()
		msg.CreatedAt = &now
	}
	state.messages = append(state.messages, msg)
	return true
}

func (b *JSONLBackend) ephemeralHistory(sessionKey string) ([]providers.Message, bool) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return nil, false
	}
	return append([]providers.Message(nil), state.messages...), true
}

func (b *JSONLBackend) ephemeralEnsureMetadata(sessionKey string, scope *SessionScope, aliases []string) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return false
	}
	state.scope = CloneScope(scope)
	state.aliases = append([]string(nil), aliases...)
	return true
}

func (b *JSONLBackend) ephemeralScope(sessionKey string) (*SessionScope, bool) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return nil, false
	}
	return CloneScope(state.scope), true
}

func (b *JSONLBackend) ephemeralMemoryEnabled(sessionKey string) (bool, bool, bool) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return true, false, false
	}
	if state.memoryEnabled == nil {
		return true, false, true
	}
	return *state.memoryEnabled, true, true
}

func (b *JSONLBackend) ephemeralSetMemoryEnabled(sessionKey string) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	_, ok := b.ephemeralStateLocked(sessionKey)
	return ok // the memory of an incognito session stays off
}

func (b *JSONLBackend) ephemeralOutsideContent(sessionKey string) (seen *bool, ok bool) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return nil, false
	}
	return state.outside, true
}

func (b *JSONLBackend) ephemeralSetOutsideContent(sessionKey string, seen bool) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if ok {
		state.outside = &seen
	}
	return ok
}

func (b *JSONLBackend) ephemeralSummary(sessionKey string) (string, bool) {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return "", false
	}
	return state.summary, true
}

func (b *JSONLBackend) ephemeralSetSummary(sessionKey, summary string) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return false
	}
	state.summary = summary
	return true
}

func (b *JSONLBackend) ephemeralSetHistory(sessionKey string, history []providers.Message) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return false
	}
	state.messages = append([]providers.Message(nil), history...)
	state.compactions = memory.KeepCompactions(state.compactions, len(history))
	return true
}

func (b *JSONLBackend) ephemeralTruncate(sessionKey string, keepLast int) bool {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	state, ok := b.ephemeralStateLocked(sessionKey)
	if !ok {
		return false
	}
	if keepLast < 0 {
		keepLast = 0
	}
	if keepLast < len(state.messages) {
		state.messages = append([]providers.Message(nil), state.messages[len(state.messages)-keepLast:]...)
	}
	return true
}

// ephemeralClear drops all incognito messages. The keys stay marked, because a
// turn that is still finishing during shutdown may write once more.
func (b *JSONLBackend) ephemeralClear() {
	b.ephemeralMu.Lock()
	defer b.ephemeralMu.Unlock()
	for key := range b.ephemeral {
		b.ephemeral[key] = nil
	}
}
