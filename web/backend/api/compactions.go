package api

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/seahorse"
)

// addCompactions puts the summaries of a chat at the last messages that were there when they
// were made. dir is the folder of the chat. The database is in that of the default agent.
func (h *Handler) addCompactions(ctx context.Context, messages []sessionChatMessage, dir, key string) {
	if len(messages) == 0 {
		return
	}
	for _, summary := range h.compactionsOf(ctx, dir, key) {
		at := 0
		for i, msg := range messages {
			// The database only knows the second.
			if msg.CreatedAt != nil && !msg.CreatedAt.Truncate(time.Second).After(summary.CreatedAt) {
				at = i
			}
		}
		messages[at].Compactions = append(messages[at].Compactions, summary)
	}
}

// compactionsOf returns the summaries of a chat, oldest first.
func (h *Handler) compactionsOf(ctx context.Context, dir, key string) []memory.CompactionView {
	warn := func(err error) {
		if err != nil {
			logger.WarnCF("sessions", "Could not read the summaries of a chat", map[string]any{"error": err.Error()})
		}
	}
	var all []memory.CompactionView
	dirs, _, err := h.sessionDirs()
	warn(err)
	for _, dir := range dirs {
		stored, err := seahorse.ReadCompactions(ctx, filepath.Join(dir, seahorse.DatabaseFile), []string{key})
		warn(err)
		for _, c := range stored {
			all = append(all, memory.CompactionView{
				ID: c.ID, CreatedAt: c.CreatedAt, Summary: c.Content,
				TokensBefore: c.TokensBefore, TokensAfter: c.TokensAfter, LeftOut: c.LeftOut,
			})
		}
	}
	// The old context manager keeps them with the chat.
	meta, err := h.readSessionMeta(filepath.Join(dir, sanitizeSessionKey(key)+".meta.json"), key)
	warn(err)
	for _, c := range meta.Compactions {
		all = append(all, c.View())
	}
	slices.SortStableFunc(all, func(a, b memory.CompactionView) int { return cmp.Compare(a.CreatedAt.Unix(), b.CreatedAt.Unix()) })
	return all
}
