package seahorse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
)

// DatabaseFile is the name of the database in the sessions folder of an agent.
const DatabaseFile = "seahorse.db"

// errConversationDeleted refuses writes of work that started before a deletion.
var errConversationDeleted = errors.New("the conversation was deleted")

// PurgeResult says how much a purge removed.
type PurgeResult struct {
	Conversations int `json:"conversations"`
	Messages      int `json:"messages"`
}

// Choose picks the session keys to delete from all stored ones. It runs while no other
// process can write to the database, so nothing it has not seen can be lost.
type Choose func(sessionKeys []string) ([]string, error)

// PurgeConversations removes the conversations that choose picks by their session key,
// with its messages, summaries and search index. Afterwards the text is not in the
// database file or its WAL file any more, not even in unused parts.
//
// It opens the file itself, so it works with and without a running gateway.
func PurgeConversations(ctx context.Context, path string, choose Choose) (PurgeResult, error) {
	return purge(ctx, path, choose, true)
}

// PruneConversations is the cheap form for regular housekeeping. The text is deleted and
// overwritten too, but fragments of three letters can stay in the search index until
// the next purge. Removing them rewrites the whole index.
func PruneConversations(ctx context.Context, path string, choose Choose) (PurgeResult, error) {
	return purge(ctx, path, choose, false)
}

func purge(ctx context.Context, path string, choose Choose, clean bool) (PurgeResult, error) {
	var result PurgeResult
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return result, nil
		}
		return result, err
	}
	db, err := openDatabase(path)
	if err != nil {
		return result, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()
	if ok, err := hasSchema(ctx, db); err != nil || !ok {
		return result, err
	}

	if result, err = purgeRows(ctx, db, choose); err != nil {
		return PurgeResult{}, fmt.Errorf("delete conversations: %w", err)
	}
	if !clean {
		tidyWAL(db, "prune")
		return result, nil
	}
	// The rest also runs when nothing matched: an earlier purge may have been
	// interrupted here. Deleting from an FTS5 index only marks entries as deleted;
	// merging the index drops them. Its own "secure-delete" option would change the
	// file format and is about a hundred times slower.
	for _, table := range []string{"messages_fts", "summaries_fts"} {
		if _, err := db.ExecContext(ctx, "INSERT INTO "+table+"("+table+") VALUES('optimize')"); err != nil {
			return result, fmt.Errorf("clean search index: %w", err)
		}
	}
	if err := emptyWAL(ctx, db); err != nil {
		return result, fmt.Errorf("clean WAL file: %w", err)
	}
	return result, nil
}

func hasSchema(ctx context.Context, db *sql.DB) (bool, error) {
	var tables int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master
		WHERE name IN ('conversations', 'messages', 'summaries', 'messages_fts', 'summaries_fts')`).Scan(&tables)
	return tables == 5, err
}

// Stats describes a database file.
type Stats struct {
	Bytes     int64          // size with its WAL file
	FreeBytes int64          // unused parts, which can still hold text deleted by older versions
	Messages  map[string]int // number of messages by session key
}

// ReadStats reads the size and the content of a database. It changes nothing.
func ReadStats(ctx context.Context, path string) (Stats, error) {
	stats := Stats{Messages: map[string]int{}}
	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err == nil {
			stats.Bytes += info.Size()
		} else if !os.IsNotExist(err) {
			return stats, err
		} else if name == path {
			return stats, nil
		}
	}
	db, err := openDatabase(path)
	if err != nil {
		return stats, fmt.Errorf("open %s: %w", path, err)
	}
	defer db.Close()
	if ok, err := hasSchema(ctx, db); err != nil || !ok {
		return stats, err
	}
	if err := db.QueryRowContext(ctx, `SELECT freelist_count * page_size
		FROM pragma_freelist_count(), pragma_page_size()`).Scan(&stats.FreeBytes); err != nil {
		return stats, err
	}
	rows, err := db.QueryContext(ctx, `SELECT c.session_key, COUNT(m.message_id) FROM conversations c
		LEFT JOIN messages m ON m.conversation_id = c.conversation_id GROUP BY c.conversation_id`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var messages int
		if err := rows.Scan(&key, &messages); err != nil {
			return stats, err
		}
		stats.Messages[key] = messages
	}
	return stats, rows.Err()
}

// Shrink rewrites the database file without its unused parts.
func Shrink(ctx context.Context, path string) error {
	db, err := openDatabase(path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// It waits for running reads and writes of all chats.
	for _, statement := range []string{"PRAGMA busy_timeout = 30000", "VACUUM"} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("shrink database: %w", err)
		}
	}
	return emptyWAL(ctx, db)
}

type storedConversation struct {
	id         int64
	sessionKey string
}

func listConversations(ctx context.Context, tx *sql.Tx) ([]storedConversation, error) {
	rows, err := tx.QueryContext(ctx, "SELECT conversation_id, session_key FROM conversations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []storedConversation
	for rows.Next() {
		var conv storedConversation
		if err := rows.Scan(&conv.id, &conv.sessionKey); err != nil {
			return nil, err
		}
		all = append(all, conv)
	}
	return all, rows.Err()
}

func purgeRows(ctx context.Context, db *sql.DB, choose Choose) (PurgeResult, error) {
	var result PurgeResult
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	conversations, err := listConversations(ctx, tx)
	if err != nil {
		return result, err
	}
	stored := make([]string, len(conversations))
	for i, conv := range conversations {
		stored[i] = conv.sessionKey
	}
	chosen, err := choose(stored)
	if err != nil {
		return result, err
	}
	doomed := make(map[string]bool, len(chosen))
	for _, key := range chosen {
		doomed[key] = true
	}
	if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE doomed (conversation_id INTEGER PRIMARY KEY)"); err != nil {
		return result, err
	}
	for _, conv := range conversations {
		if !doomed[conv.sessionKey] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO doomed VALUES (?)", conv.id); err != nil {
			return result, err
		}
		result.Conversations++
	}
	if result.Conversations == 0 {
		return result, nil
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages
		WHERE conversation_id IN (SELECT conversation_id FROM doomed)`).Scan(&result.Messages); err != nil {
		return result, err
	}

	const (
		doomedMessages  = "(SELECT message_id FROM messages WHERE conversation_id IN (SELECT conversation_id FROM doomed))"
		doomedSummaries = "(SELECT summary_id FROM summaries WHERE conversation_id IN (SELECT conversation_id FROM doomed))"
	)
	for _, statement := range []string{
		// The delete triggers search the whole index for each message. Emptying it
		// first in one pass keeps large purges short.
		"DELETE FROM messages_fts WHERE message_id IN " + doomedMessages,
		"DELETE FROM summaries_fts WHERE summary_id IN " + doomedSummaries,
		"DELETE FROM context_items WHERE conversation_id IN (SELECT conversation_id FROM doomed)",
		"DELETE FROM summary_messages WHERE summary_id IN " + doomedSummaries + " OR message_id IN " + doomedMessages,
		"DELETE FROM summary_parents WHERE summary_id IN " + doomedSummaries + " OR parent_summary_id IN " + doomedSummaries,
		"DELETE FROM summaries WHERE conversation_id IN (SELECT conversation_id FROM doomed)",
		"DELETE FROM message_parts WHERE message_id IN " + doomedMessages,
		"DELETE FROM messages WHERE conversation_id IN (SELECT conversation_id FROM doomed)",
		"DELETE FROM conversations WHERE conversation_id IN (SELECT conversation_id FROM doomed)",
		"DROP TABLE doomed",
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}
