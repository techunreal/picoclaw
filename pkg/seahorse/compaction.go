package seahorse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// SummaryInput is a summary that takes the place of messages, and of all earlier summaries,
// in what the model reads. The messages stay in the database, also for the search.
type SummaryInput struct {
	// ID and CreatedAt are made up when they are missing.
	ID        string
	CreatedAt time.Time
	// Positions are the places of the messages in the conversation, counted from its start.
	Positions  []int
	Content    string
	TokenCount int
	Model      string
	// TokensBefore and TokensAfter are the sizes of the whole prompt.
	TokensBefore int
	TokensAfter  int
	// LeftOut is how many messages were left out because no summary could be written.
	LeftOut int
}

// StoredCompaction is a summary for the chat page.
type StoredCompaction struct {
	ID           string
	CreatedAt    time.Time
	Content      string
	TokensBefore int
	TokensAfter  int
	LeftOut      int
}

// Summarize stores a summary, completely or not at all.
func (e *Engine) Summarize(ctx context.Context, sessionKey string, input SummaryInput) (string, error) {
	if e.shouldIgnoreSession(sessionKey) || e.isStatelessSession(sessionKey) {
		return "", nil
	}
	mu := e.getSessionMutex(sessionKey)
	mu.Lock()
	defer mu.Unlock()
	conv, err := e.store.GetConversationBySessionKey(ctx, sessionKey)
	if err != nil {
		return "", err
	}
	if conv == nil {
		return "", errConversationDeleted
	}
	return e.store.summarize(ctx, conv.ConversationID, input)
}

func (s *Store) summarize(ctx context.Context, convID int64, input SummaryInput) (string, error) {
	ids, err := s.messageIDs(ctx, convID)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	items, err := contextItemsTx(ctx, tx, convID)
	if err != nil {
		return "", err
	}
	covered := make(map[int64]bool, len(input.Positions))
	for _, position := range input.Positions {
		if position < 0 || position >= len(ids) {
			return "", fmt.Errorf("summary of message %d of %d", position, len(ids))
		}
		covered[ids[position]] = true
	}
	var parents []string
	var rest []ContextItem
	for _, item := range items {
		if item.ItemType == "summary" {
			parents = append(parents, item.SummaryID)
		} else if !covered[item.MessageID] {
			rest = append(rest, item)
		}
	}

	now, id := input.CreatedAt.UTC(), input.ID
	if input.CreatedAt.IsZero() {
		now = time.Now().UTC()
	}
	if id == "" {
		id = generateSummaryID(input.Content, now)
	}
	kind, depth, descendants, descendantTokens := SummaryKindLeaf, 0, 0, 0
	for _, parent := range parents {
		var parentDepth, count, tokens, own int
		if err := tx.QueryRowContext(ctx, `SELECT depth, descendant_count, descendant_token_count, token_count
			FROM summaries WHERE summary_id = ?`, parent).Scan(&parentDepth, &count, &tokens, &own); err != nil {
			return "", fmt.Errorf("read summary %s: %w", parent, err)
		}
		kind = SummaryKindCondensed
		depth = max(depth, parentDepth+1)
		descendants += count + 1
		descendantTokens += tokens + own
	}
	// With milliseconds, so that the chat can show it at its place between two messages. Every
	// version reads both forms.
	result, err := tx.ExecContext(ctx, `INSERT INTO summaries (summary_id, conversation_id, kind, depth, content,
			token_count, descendant_count, descendant_token_count, model, created_at, tokens_before, tokens_after, left_out)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE `+sqlConversationExists,
		id, convID, string(kind), depth, input.Content, input.TokenCount, descendants, descendantTokens, input.Model,
		now.Format(sqliteTimeLayout+".000"), input.TokensBefore, input.TokensAfter, input.LeftOut, convID)
	if err == nil {
		err = requireConversation(result)
	}
	if err != nil {
		return "", fmt.Errorf("insert summary: %w", err)
	}
	for _, parent := range parents {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO summary_parents (summary_id, parent_summary_id) VALUES (?, ?)", id, parent); err != nil {
			return "", err
		}
	}
	for ordinal, position := range input.Positions {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO summary_messages (summary_id, message_id, ordinal) VALUES (?, ?, ?)", id, ids[position], ordinal,
		); err != nil {
			return "", err
		}
	}
	// The times are for the search, and for older versions, which show them to the model.
	if _, err := tx.ExecContext(ctx, `UPDATE summaries SET
			source_message_token_count = (SELECT COALESCE(SUM(token_count), 0) FROM messages m
				JOIN summary_messages l ON l.message_id = m.message_id WHERE l.summary_id = summaries.summary_id),
			earliest_at = (SELECT strftime('%Y-%m-%dT%H:%M:%SZ', MIN(created_at)) FROM messages m
				JOIN summary_messages l ON l.message_id = m.message_id WHERE l.summary_id = summaries.summary_id),
			latest_at = (SELECT strftime('%Y-%m-%dT%H:%M:%SZ', MAX(created_at)) FROM messages m
				JOIN summary_messages l ON l.message_id = m.message_id WHERE l.summary_id = summaries.summary_id)
		WHERE summary_id = ?`, id); err != nil {
		return "", err
	}
	first := ContextItem{ItemType: "summary", SummaryID: id, TokenCount: input.TokenCount}
	if err := s.replaceContextItemsTx(ctx, tx, convID, append([]ContextItem{first}, rest...)); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func contextItemsTx(ctx context.Context, tx *sql.Tx, convID int64) ([]ContextItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT item_type, COALESCE(summary_id, ''), COALESCE(message_id, 0), token_count
		FROM context_items WHERE conversation_id = ? ORDER BY ordinal`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ContextItem
	for rows.Next() {
		var item ContextItem
		if err := rows.Scan(&item.ItemType, &item.SummaryID, &item.MessageID, &item.TokenCount); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) replaceContextItemsTx(ctx context.Context, tx *sql.Tx, convID int64, items []ContextItem) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM context_items WHERE conversation_id = ?", convID); err != nil {
		return err
	}
	return s.appendContextItemsTx(ctx, tx, convID, items)
}

// truncateTx deletes the messages after afterID. A summary that also stands for one of them
// can repeat what the deleted messages said, so it goes too, and what it was made of comes
// back: earlier summaries and messages.
func (s *Store) truncateTx(ctx context.Context, tx *sql.Tx, convID, afterID int64) error {
	items, err := contextItemsTx(ctx, tx, convID)
	if err != nil {
		return err
	}
	var summaries []ContextItem
	var messages []int64
	open := items
	for len(open) > 0 {
		item := open[0]
		open = open[1:]
		if item.ItemType != "summary" {
			if item.MessageID <= afterID {
				messages = append(messages, item.MessageID)
			}
			continue
		}
		outdated, err := coversMessagesAfterTx(ctx, tx, item.SummaryID, afterID)
		if err != nil {
			return err
		}
		if !outdated {
			summaries = append(summaries, item)
			continue
		}
		parts, err := summaryPartsTx(ctx, tx, item.SummaryID)
		if err != nil {
			return err
		}
		open = append(parts, open...)
		for _, statement := range []string{
			"DELETE FROM summary_messages WHERE summary_id = ?",
			"DELETE FROM summary_parents WHERE summary_id = ?",
			"DELETE FROM summaries WHERE summary_id = ?",
		} {
			if _, err := tx.ExecContext(ctx, statement, item.SummaryID); err != nil {
				return err
			}
		}
	}
	for _, statement := range []string{
		"DELETE FROM message_parts WHERE message_id IN (SELECT message_id FROM messages WHERE conversation_id = ? AND message_id > ?)",
		"DELETE FROM summary_messages WHERE message_id IN (SELECT message_id FROM messages WHERE conversation_id = ? AND message_id > ?)",
		"DELETE FROM messages WHERE conversation_id = ? AND message_id > ?",
	} {
		if _, err := tx.ExecContext(ctx, statement, convID, afterID); err != nil {
			return err
		}
	}
	slices.Sort(messages)
	for _, id := range slices.Compact(messages) {
		summaries = append(summaries, ContextItem{ItemType: "message", MessageID: id})
	}
	return s.replaceContextItemsTx(ctx, tx, convID, summaries)
}

func coversMessagesAfterTx(ctx context.Context, tx *sql.Tx, summaryID string, afterID int64) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, `WITH RECURSIVE tree(id) AS (
			SELECT ? UNION SELECT p.parent_summary_id FROM summary_parents p JOIN tree ON p.summary_id = tree.id)
		SELECT EXISTS (SELECT 1 FROM summary_messages WHERE summary_id IN (SELECT id FROM tree) AND message_id > ?)`,
		summaryID, afterID).Scan(&found)
	return found, err
}

func summaryPartsTx(ctx context.Context, tx *sql.Tx, summaryID string) ([]ContextItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT 'summary', p.parent_summary_id, 0 FROM summary_parents p
			JOIN summaries s ON s.summary_id = p.parent_summary_id WHERE p.summary_id = ?1
		UNION ALL SELECT 'message', '', message_id FROM summary_messages WHERE summary_id = ?1`, summaryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var parts []ContextItem
	for rows.Next() {
		var item ContextItem
		if err := rows.Scan(&item.ItemType, &item.SummaryID, &item.MessageID); err != nil {
			return nil, err
		}
		parts = append(parts, item)
	}
	return parts, rows.Err()
}

// RewindSession takes a session back to its first messages. When messages is not the start
// of what is stored, it becomes the new history without any summary. When this or
// beforeCommit fails, nothing changes.
func (e *Engine) RewindSession(
	ctx context.Context, sessionKey string, messages []Message, beforeCommit func() error,
) error {
	if e.shouldIgnoreSession(sessionKey) || e.isStatelessSession(sessionKey) {
		return beforeCommit()
	}
	mu := e.getSessionMutex(sessionKey)
	mu.Lock()
	defer mu.Unlock()
	conv, err := e.store.GetOrCreateConversation(ctx, sessionKey)
	if err != nil {
		return err
	}
	stored, err := e.store.GetMessages(ctx, conv.ConversationID, 0, 0)
	if err != nil {
		return err
	}
	if len(messages) == 0 || len(messages) > len(stored) || !startsWith(stored, messages) {
		return e.store.ReplaceConversation(ctx, sessionKey, messages, beforeCommit)
	}
	tx, err := e.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := e.store.truncateTx(ctx, tx, conv.ConversationID, stored[len(messages)-1].ID); err != nil {
		return err
	}
	if err := beforeCommit(); err != nil {
		return err
	}
	return tx.Commit()
}

func startsWith(stored, messages []Message) bool {
	for i := range messages {
		if !messagesMatch(stored[i], messages[i], messageMatchOptions{
			IgnoreReasoningContent: true, IgnoreModelName: true, IgnoreCreatedAt: true,
		}) {
			return false
		}
	}
	return true
}

// ReadCompactions returns the summaries of a chat, oldest first. It opens the file itself,
// so it works with and without a running gateway, and changes nothing.
func ReadCompactions(ctx context.Context, path string, sessionKeys []string) ([]StoredCompaction, error) {
	if len(sessionKeys) == 0 {
		return nil, nil
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	db, err := openDatabase(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()
	if ok, err := hasSchema(ctx, db); err != nil || !ok {
		return nil, err
	}
	if ok, err := tableHasColumn(db, "summaries", "tokens_before"); err != nil || !ok {
		return nil, err // no summary of this kind yet
	}
	args := make([]any, len(sessionKeys))
	for i, key := range sessionKeys {
		args[i] = key
	}
	rows, err := db.QueryContext(ctx, `SELECT s.summary_id, s.content, s.created_at, s.tokens_before, s.tokens_after, s.left_out
		FROM summaries s JOIN conversations c ON c.conversation_id = s.conversation_id
		WHERE s.tokens_before > 0 AND c.session_key IN (?`+strings.Repeat(", ?", len(args)-1)+`)
		ORDER BY s.created_at, s.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []StoredCompaction
	for rows.Next() {
		var c StoredCompaction
		var createdAt string
		if err := rows.Scan(&c.ID, &c.Content, &createdAt, &c.TokensBefore, &c.TokensAfter, &c.LeftOut); err != nil {
			return nil, err
		}
		c.CreatedAt = parseSQLiteTime(createdAt)
		all = append(all, c)
	}
	return all, rows.Err()
}
