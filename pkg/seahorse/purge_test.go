package seahorse

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The letters of purgeWord appear nowhere else in these tests, so every group of
// three letters in the search index can only come from it.
const purgeWord = "QXWJQKXWQJ"

func filesWithPurgeWord(t *testing.T, path string) []string {
	t.Helper()
	var found []string
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		data, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		data = bytes.ToLower(data)
		word := strings.ToLower(purgeWord)
		if bytes.Contains(data, []byte(word)) {
			found = append(found, filepath.Base(name)+": text")
		}
		for i := 0; i+3 <= len(word); i++ {
			if bytes.Contains(data, []byte(word[i:i+3])) {
				found = append(found, filepath.Base(name)+": search index "+word[i:i+3])
			}
		}
	}
	return found
}

// fillConversation stores text everywhere a conversation can have it.
func fillConversation(t *testing.T, engine *Engine, key, text string) int64 {
	t.Helper()
	ctx := context.Background()
	if _, err := engine.Ingest(ctx, key, []Message{
		{Role: "user", Content: text + " in a question"},
		{Role: "assistant", ReasoningContent: text + " in a thought", Parts: []MessagePart{
			{Type: "tool_use", Name: "read_file", Arguments: `{"path":"` + text + `"}`, ToolCallID: "c1"},
		}},
		{Role: "tool", Parts: []MessagePart{{Type: "tool_result", ToolCallID: "c1", Text: text + " in a result"}}},
	}); err != nil {
		t.Fatal(err)
	}
	conv, err := engine.store.GetConversationBySessionKey(ctx, key)
	if err != nil || conv == nil {
		t.Fatalf("conversation %s: %v", key, err)
	}
	for _, kind := range []SummaryKind{SummaryKindLeaf, SummaryKindCondensed} {
		summary, err := engine.store.CreateSummary(ctx, CreateSummaryInput{
			ConversationID: conv.ConversationID, Kind: kind, Content: text + " in a summary",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.store.AppendContextSummary(ctx, conv.ConversationID, summary.SummaryID); err != nil {
			t.Fatal(err)
		}
	}
	return conv.ConversationID
}

func countRows(t *testing.T, engine *Engine, table string) int {
	t.Helper()
	var n int
	if err := engine.store.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var purgeTables = []string{
	"conversations", "messages", "message_parts", "summaries", "context_items", "messages_fts", "summaries_fts",
}

func only(key string) Choose {
	return func([]string) ([]string, error) { return []string{key}, nil }
}

func all(keys []string) ([]string, error) { return keys, nil }

func TestPurgeConversationsLeavesNoTraceInTheFiles(t *testing.T) {
	engine, path := newFileEngine(t)
	fillConversation(t, engine, "agent:main:other", "ordinary text")
	want := map[string]int{}
	for _, table := range purgeTables {
		want[table] = countRows(t, engine, table)
	}
	// Several index segments, as in a database that was used for a while.
	for range 5 {
		fillConversation(t, engine, "doomed", purgeWord)
	}
	if len(filesWithPurgeWord(t, path)) < 2 {
		t.Fatal("the test text is not on disk, so the test proves nothing")
	}

	// The engine stays open, like in a running gateway.
	result, err := PurgeConversations(context.Background(), path, only("doomed"))
	if err != nil {
		t.Fatal(err)
	}
	if result.Conversations != 1 || result.Messages != 15 {
		t.Errorf("result = %+v, want 1 conversation and 15 messages", result)
	}
	if found := filesWithPurgeWord(t, path); len(found) > 0 {
		t.Errorf("deleted text is still on disk:\n%s", strings.Join(found, "\n"))
	}
	for _, table := range purgeTables {
		if got := countRows(t, engine, table); got != want[table] {
			t.Errorf("%s has %d rows, want %d", table, got, want[table])
		}
	}
	hits, err := engine.store.SearchMessages(context.Background(), SearchInput{Pattern: "ordinary", AllConversations: true})
	if err != nil || len(hits) == 0 {
		t.Errorf("the other chat is no longer found by search: %v %v", hits, err)
	}
	if hits[0].Rank == 0 {
		t.Error("the search did not use the index")
	}
}

func TestLateWritesToADeletedConversationAreRefused(t *testing.T) {
	engine, path := newFileEngine(t)
	id := fillConversation(t, engine, "doomed", "ordinary text")
	ctx := context.Background()
	if _, err := PurgeConversations(ctx, path, all); err != nil {
		t.Fatal(err)
	}
	// A summary in the background still knows the old conversation.
	if _, err := engine.store.CreateSummary(ctx, CreateSummaryInput{ConversationID: id, Kind: SummaryKindLeaf, Content: purgeWord}); err == nil {
		t.Error("a summary was stored for a deleted conversation")
	}
	if _, err := engine.store.AddMessage(ctx, id, "user", purgeWord, 1); err == nil {
		t.Error("a message was stored for a deleted conversation")
	}
	if _, err := engine.store.AddMessageWithParts(ctx, id, "user", []MessagePart{{Type: "text", Text: purgeWord}}, 1); err == nil {
		t.Error("a message with parts was stored for a deleted conversation")
	}
	if found := filesWithPurgeWord(t, path); len(found) > 0 {
		t.Errorf("late text is on disk: %v", found)
	}
}

func TestPurgeConversationsWithoutDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seahorse.db")
	if _, err := PurgeConversations(context.Background(), path, all); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a purge created a database")
	}
}

func TestShrinkRemovesWhatOlderVersionsLeft(t *testing.T) {
	engine, path := newFileEngine(t)
	fillConversation(t, engine, "kept", "ordinary text")
	for range 20 {
		fillConversation(t, engine, "doomed", purgeWord+strings.Repeat(" filler", 2000))
	}
	// Older versions deleted without overwriting, on a connection like this one.
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	conv, _ := engine.store.GetConversationBySessionKey(context.Background(), "doomed")
	if err := (&Store{db: old}).ClearConversation(context.Background(), conv.ConversationID); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	ctx := context.Background()
	if _, err := PurgeConversations(ctx, path, only("doomed")); err != nil {
		t.Fatal(err)
	}
	if len(filesWithPurgeWord(t, path)) == 0 {
		t.Fatal("nothing was left in unused parts, so the test proves nothing")
	}
	before, err := ReadStats(ctx, path)
	if err != nil || before.FreeBytes == 0 || before.Messages["kept"] != 3 {
		t.Fatalf("stats = %+v, %v", before, err)
	}
	if err := Shrink(ctx, path); err != nil {
		t.Fatal(err)
	}
	after, err := ReadStats(ctx, path)
	if err != nil || after.FreeBytes != 0 || after.Bytes >= before.Bytes {
		t.Errorf("stats = %+v, %v; before %+v", after, err, before)
	}
	if found := filesWithPurgeWord(t, path); len(found) > 0 {
		t.Errorf("old text is still in the file: %v", found)
	}
	hits, err := engine.store.SearchMessages(ctx, SearchInput{Pattern: "ordinary", AllConversations: true})
	if err != nil || len(hits) == 0 || hits[0].Rank == 0 {
		t.Errorf("search after shrinking = %v, %v", hits, err)
	}
}
