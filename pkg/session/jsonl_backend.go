package session

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// JSONLBackend adapts a memory.Store into the SessionStore interface.
// Write errors are logged rather than returned, matching the fire-and-forget
// contract of SessionManager that the agent loop relies on.
type JSONLBackend struct {
	store memory.Store

	// ephemeral holds incognito sessions. A nil value means the messages were
	// evicted; the key must still never reach the store.
	ephemeralMu sync.Mutex
	ephemeral   map[string]*ephemeralSession
	// ephemeralClock orders accesses; wall time is too coarse on Windows.
	ephemeralClock uint64

	// forgotten holds deleted sessions. Work that is still ending must not write
	// them again.
	forgottenMu sync.RWMutex
	forgotten   map[string]struct{}
	allGone     bool // the agent was deleted
}

// ForgettableSessionStore stops writing sessions that were deleted.
type ForgettableSessionStore interface {
	SetSessionForgotten(sessionKey string, forgotten bool)
	SetAllForgotten(forgotten bool)
}

// SetAllForgotten does the same for all sessions, for a deleted agent.
func (b *JSONLBackend) SetAllForgotten(forgotten bool) {
	b.forgottenMu.Lock()
	defer b.forgottenMu.Unlock()
	b.allGone = forgotten
}

// SetSessionForgotten drops all writes of a deleted session until it is lifted.
func (b *JSONLBackend) SetSessionForgotten(sessionKey string, forgotten bool) {
	sessionKey = strings.TrimSpace(sessionKey)
	b.forgottenMu.Lock()
	defer b.forgottenMu.Unlock()
	if !forgotten {
		delete(b.forgotten, sessionKey)
		return
	}
	if b.forgotten == nil {
		b.forgotten = make(map[string]struct{})
	}
	b.forgotten[sessionKey] = struct{}{}
}

func (b *JSONLBackend) isForgotten(sessionKey string) bool {
	b.forgottenMu.RLock()
	defer b.forgottenMu.RUnlock()
	_, ok := b.forgotten[sessionKey]
	return ok || b.allGone
}

// EphemeralSessionStore marks sessions that must stay in memory only.
type EphemeralSessionStore interface {
	SetSessionEphemeral(sessionKey string, ephemeral bool)
	IsSessionEphemeral(sessionKey string) bool
	// ClearEphemeralSession drops the messages; the session stays in memory only.
	ClearEphemeralSession(sessionKey string)
}

type metaAwareStore interface {
	GetSessionMeta(ctx context.Context, sessionKey string) (memory.SessionMeta, error)
	UpsertSessionMeta(ctx context.Context, sessionKey string, scope json.RawMessage, aliases []string) error
	ResolveSessionKey(ctx context.Context, sessionKey string) (string, bool, error)
}

type aliasPromotingStore interface {
	PromoteAliasHistory(ctx context.Context, sessionKey string, scope json.RawMessage, aliases []string) (bool, error)
}

type memoryPreferenceStore interface {
	GetSessionMemoryEnabled(ctx context.Context, sessionKey string) (bool, bool, error)
	SetSessionMemoryEnabled(ctx context.Context, sessionKey string, enabled *bool) error
}

// OutsideContentStore remembers whether the model has read text from outside in a session.
type OutsideContentStore interface {
	// SessionOutsideContent has known = false for a session from before 0.1.73.
	SessionOutsideContent(sessionKey string) (seen, known bool)
	SetSessionOutsideContent(sessionKey string, seen bool) error
}

// WaitingStore remembers which sessions wait for the user, so that a chat can say what
// happened when PicoClaw was closed meanwhile.
type WaitingStore interface {
	SetSessionWaiting(sessionKey string, on bool) error
	WaitingSessions() ([]string, error)
}

// SessionMemoryPreferenceStore exposes per-session memory opt-out metadata.
type SessionMemoryPreferenceStore interface {
	GetSessionMemoryEnabled(sessionKey string) (enabled bool, found bool)
	SetSessionMemoryEnabled(sessionKey string, enabled *bool) error
}

// MetadataAwareSessionStore exposes structured session metadata operations.
type MetadataAwareSessionStore interface {
	EnsureSessionMetadata(sessionKey string, scope *SessionScope, aliases []string)
	ResolveSessionKey(sessionKey string) string
	GetSessionScope(sessionKey string) *SessionScope
}

// NewJSONLBackend wraps a memory.Store for use as a SessionStore.
func NewJSONLBackend(store memory.Store) *JSONLBackend {
	return &JSONLBackend{store: store}
}

func (b *JSONLBackend) resolveSessionKey(sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	if b.isEphemeralKey(sessionKey) {
		return sessionKey
	}
	metaStore, ok := b.store.(metaAwareStore)
	if !ok {
		return sessionKey
	}
	resolved, found, err := metaStore.ResolveSessionKey(context.Background(), sessionKey)
	if err != nil {
		log.Printf("session: resolve session key: %v", err)
		return sessionKey
	}
	if found && resolved != "" {
		return resolved
	}
	return sessionKey
}

// ResolveSessionKey maps aliases onto their canonical session key when the
// underlying store supports structured metadata. Unknown aliases fall back to
// the original input so existing callers remain compatible.
func (b *JSONLBackend) ResolveSessionKey(sessionKey string) string {
	return b.resolveSessionKey(sessionKey)
}

// EnsureSessionMetadata persists scope and alias metadata for a session.
func (b *JSONLBackend) EnsureSessionMetadata(sessionKey string, scope *SessionScope, aliases []string) {
	metaStore, ok := b.store.(metaAwareStore)
	if !ok {
		return
	}
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return
	}
	if b.ephemeralEnsureMetadata(sessionKey, scope, aliases) || b.isForgotten(sessionKey) {
		return
	}

	var rawScope json.RawMessage
	if scope != nil {
		data, err := json.Marshal(scope)
		if err != nil {
			log.Printf("session: encode session scope: %v", err)
			return
		}
		rawScope = data
	}
	ctx := context.Background()
	if err := metaStore.UpsertSessionMeta(ctx, sessionKey, rawScope, aliases); err != nil {
		log.Printf("session: upsert session metadata: %v", err)
		return
	}

	if promotingStore, ok := b.store.(aliasPromotingStore); ok {
		if _, err := promotingStore.PromoteAliasHistory(ctx, sessionKey, rawScope, aliases); err != nil {
			log.Printf("session: promote alias history: %v", err)
		}
	}
}

// GetSessionScope reads structured scope metadata for a session key or alias.
func (b *JSONLBackend) GetSessionScope(sessionKey string) *SessionScope {
	metaStore, ok := b.store.(metaAwareStore)
	if !ok {
		return nil
	}
	sessionKey = b.resolveSessionKey(sessionKey)
	if scope, ok := b.ephemeralScope(sessionKey); ok {
		return scope
	}
	meta, err := metaStore.GetSessionMeta(context.Background(), sessionKey)
	if err != nil {
		log.Printf("session: get session metadata: %v", err)
		return nil
	}
	if len(meta.Scope) == 0 {
		return nil
	}
	var scope SessionScope
	if err := json.Unmarshal(meta.Scope, &scope); err != nil {
		log.Printf("session: decode session scope: %v", err)
		return nil
	}
	return CloneScope(&scope)
}

// GetSessionMemoryEnabled returns the per-session memory preference.
func (b *JSONLBackend) GetSessionMemoryEnabled(sessionKey string) (bool, bool) {
	store, ok := b.store.(memoryPreferenceStore)
	if !ok {
		return true, false
	}
	sessionKey = b.resolveSessionKey(sessionKey)
	if enabled, found, ok := b.ephemeralMemoryEnabled(sessionKey); ok {
		return enabled, found
	}
	enabled, found, err := store.GetSessionMemoryEnabled(context.Background(), sessionKey)
	if err != nil {
		log.Printf("session: get memory preference: %v", err)
		return true, false
	}
	return enabled, found
}

// SetSessionMemoryEnabled persists the per-session memory preference.
func (b *JSONLBackend) SetSessionMemoryEnabled(sessionKey string, enabled *bool) error {
	store, ok := b.store.(memoryPreferenceStore)
	if !ok {
		return nil
	}
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return nil
	}
	sessionKey = b.resolveSessionKey(sessionKey)
	if b.ephemeralSetMemoryEnabled(sessionKey, enabled) || b.isForgotten(sessionKey) {
		return nil
	}
	return store.SetSessionMemoryEnabled(context.Background(), sessionKey, enabled)
}

// SessionOutsideContent implements OutsideContentStore. When the file cannot be read, the
// answer is that there was such text.
func (b *JSONLBackend) SessionOutsideContent(sessionKey string) (seen, known bool) {
	sessionKey = b.resolveSessionKey(sessionKey)
	value, ok := b.ephemeralOutsideContent(sessionKey)
	if !ok {
		store, isStore := b.store.(metaAwareStore)
		if !isStore {
			return false, false
		}
		meta, err := store.GetSessionMeta(context.Background(), sessionKey)
		if err != nil {
			log.Printf("session: get outside content: %v", err)
			return true, true
		}
		value = meta.OutsideContent
	}
	return value != nil && *value, value != nil
}

// SetSessionOutsideContent implements OutsideContentStore.
func (b *JSONLBackend) SetSessionOutsideContent(sessionKey string, seen bool) error {
	sessionKey = b.resolveSessionKey(sessionKey)
	if b.ephemeralSetOutsideContent(sessionKey, seen) || b.isForgotten(sessionKey) {
		return nil
	}
	store, ok := b.store.(interface {
		SetSessionOutsideContent(ctx context.Context, sessionKey string, seen bool) error
	})
	if !ok {
		return nil
	}
	return store.SetSessionOutsideContent(context.Background(), sessionKey, seen)
}

type waitingMetaStore interface {
	SetSessionWaiting(ctx context.Context, sessionKey string, on bool) error
	WaitingSessions(ctx context.Context) ([]string, error)
}

// SetSessionWaiting implements WaitingStore. Nothing is stored for an incognito chat.
func (b *JSONLBackend) SetSessionWaiting(sessionKey string, on bool) error {
	sessionKey = b.resolveSessionKey(sessionKey)
	store, ok := b.store.(waitingMetaStore)
	if !ok || b.isEphemeralKey(sessionKey) || b.isForgotten(sessionKey) {
		return nil
	}
	return store.SetSessionWaiting(context.Background(), sessionKey, on)
}

// WaitingSessions implements WaitingStore.
func (b *JSONLBackend) WaitingSessions() ([]string, error) {
	if store, ok := b.store.(waitingMetaStore); ok {
		return store.WaitingSessions(context.Background())
	}
	return nil, nil
}

func (b *JSONLBackend) AddMessage(sessionKey, role, content string) {
	sessionKey = b.resolveSessionKey(sessionKey)
	if b.ephemeralAddMessage(sessionKey, role, content) || b.isForgotten(sessionKey) {
		return
	}
	if err := b.store.AddMessage(context.Background(), sessionKey, role, content); err != nil {
		log.Printf("session: add message: %v", err)
	}
}

func (b *JSONLBackend) AddFullMessage(sessionKey string, msg providers.Message) {
	sessionKey = b.resolveSessionKey(sessionKey)
	if b.ephemeralAddFullMessage(sessionKey, msg) || b.isForgotten(sessionKey) {
		return
	}
	if err := b.store.AddFullMessage(context.Background(), sessionKey, msg); err != nil {
		log.Printf("session: add full message: %v", err)
	}
}

func (b *JSONLBackend) GetHistory(key string) []providers.Message {
	key = b.resolveSessionKey(key)
	if msgs, ok := b.ephemeralHistory(key); ok {
		return msgs
	}
	msgs, err := b.store.GetHistory(context.Background(), key)
	if err != nil {
		log.Printf("session: get history: %v", err)
		return []providers.Message{}
	}
	return msgs
}

func (b *JSONLBackend) GetSummary(key string) string {
	key = b.resolveSessionKey(key)
	if summary, ok := b.ephemeralSummary(key); ok {
		return summary
	}
	summary, err := b.store.GetSummary(context.Background(), key)
	if err != nil {
		log.Printf("session: get summary: %v", err)
		return ""
	}
	return summary
}

func (b *JSONLBackend) SetSummary(key, summary string) {
	key = b.resolveSessionKey(key)
	if b.ephemeralSetSummary(key, summary) || b.isForgotten(key) {
		return
	}
	if err := b.store.SetSummary(context.Background(), key, summary); err != nil {
		log.Printf("session: set summary: %v", err)
	}
}

func (b *JSONLBackend) SetHistory(key string, history []providers.Message) {
	key = b.resolveSessionKey(key)
	if b.ephemeralSetHistory(key, history) || b.isForgotten(key) {
		return
	}
	if err := b.store.SetHistory(context.Background(), key, history); err != nil {
		log.Printf("session: set history: %v", err)
	}
}

// HistoryReplacer replaces a history and reports when that failed.
type HistoryReplacer interface {
	ReplaceHistory(sessionKey string, history []providers.Message) error
}

// ReplaceHistory is SetHistory with an error, for callers that must not go on with a
// half-written session. The summary covers messages that may be gone, so it is dropped
// in the same step.
func (b *JSONLBackend) ReplaceHistory(key string, history []providers.Message) error {
	key = b.resolveSessionKey(key)
	if b.isEphemeralKey(key) || b.isForgotten(key) {
		b.SetHistory(key, history)
		b.SetSummary(key, "")
		return nil
	}
	return b.store.ReplaceHistory(context.Background(), key, history)
}

func (b *JSONLBackend) TruncateHistory(key string, keepLast int) {
	key = b.resolveSessionKey(key)
	if b.ephemeralTruncate(key, keepLast) || b.isForgotten(key) {
		return
	}
	if err := b.store.TruncateHistory(context.Background(), key, keepLast); err != nil {
		log.Printf("session: truncate history: %v", err)
	}
}

// Save persists session state. Since the JSONL store fsyncs every write
// immediately, the data is already durable. Save runs compaction to reclaim
// space from logically truncated messages (no-op when there are none).
func (b *JSONLBackend) Save(key string) error {
	key = b.resolveSessionKey(key)
	if b.isEphemeralKey(key) || b.isForgotten(key) {
		return nil
	}
	return b.store.Compact(context.Background(), key)
}

// Close releases resources held by the underlying store.
func (b *JSONLBackend) Close() error {
	b.ephemeralClear()
	return b.store.Close()
}

// ListSessions returns all known session keys.
func (b *JSONLBackend) ListSessions() []string {
	return b.store.ListSessions()
}
