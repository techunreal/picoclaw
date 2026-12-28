package seahorse

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newSummaryTest(t *testing.T, messages int) (*Engine, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), DatabaseFile)
	e, err := NewEngine(Config{DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if _, err := e.Ingest(context.Background(), "chat", numbered(0, messages)); err != nil {
		t.Fatal(err)
	}
	return e, path
}

// numbered makes the messages m0, m1 and so on, by turns of the user and the agent.
func numbered(from, to int) []Message {
	var messages []Message
	for i := from; i < to; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		messages = append(messages, Message{
			Role: role, Content: fmt.Sprintf("m%d", i), TokenCount: 10, CreatedAt: time.Unix(1700000000+int64(i), 0),
		})
	}
	return messages
}

func (e *Engine) reads(t *testing.T) string {
	t.Helper()
	result, err := e.Assemble(context.Background(), "chat", AssembleInput{})
	if err != nil {
		t.Fatal(err)
	}
	only, err := e.Assemble(context.Background(), "chat", AssembleInput{PositionsOnly: true})
	if err != nil || !slices.Equal(only.Positions, result.Positions) || only.Summary != result.Summary {
		t.Errorf("without the messages: %+v, %v", only, err)
	}
	text := "[" + result.Summary + "]"
	for i, msg := range result.Messages {
		if msg.Content != fmt.Sprintf("m%d", result.Positions[i]) {
			t.Errorf("%s is said to be at %d", msg.Content, result.Positions[i])
		}
		text += " " + msg.Content
	}
	return text
}

func (e *Engine) mustSummarize(t *testing.T, text string, positions ...int) {
	t.Helper()
	if _, err := e.Summarize(context.Background(), "chat", SummaryInput{
		Positions: positions, Content: text, TokenCount: 5, TokensBefore: 100, TokensAfter: 50, Model: "m",
	}); err != nil {
		t.Fatal(err)
	}
}

func expectReads(t *testing.T, e *Engine, want string) {
	t.Helper()
	if got := e.reads(t); got != want {
		t.Errorf("the model reads %q, want %q", got, want)
	}
}

func TestSummaryTakesThePlaceOfMessagesAndEarlierSummaries(t *testing.T) {
	e, path := newSummaryTest(t, 8)
	e.mustSummarize(t, "first", 0, 1, 2)
	expectReads(t, e, "[first] m3 m4 m5 m6 m7")
	// The message of the user in the middle stays.
	e.mustSummarize(t, "second", 3, 5)
	expectReads(t, e, "[second] m4 m6 m7")
	if _, err := e.Ingest(context.Background(), "chat", numbered(8, 9)); err != nil {
		t.Fatal(err)
	}
	expectReads(t, e, "[second] m4 m6 m7 m8")

	// The search still finds everything.
	for _, word := range []string{"m0", "m5", "first", "second"} {
		found, err := e.GetRetrieval().Grep(context.Background(), GrepInput{Pattern: "%" + word + "%"})
		if err != nil || len(found.Messages)+len(found.Summaries) == 0 {
			t.Errorf("%s is not found: %v", word, err)
		}
	}
	all, err := ReadCompactions(context.Background(), path, []string{"other", "chat"})
	if err != nil || len(all) != 2 || all[0].Content != "first" || all[1].Content != "second" ||
		all[1].TokensBefore != 100 || all[1].TokensAfter != 50 || time.Since(all[1].CreatedAt) > time.Hour {
		t.Errorf("for the page: %+v, %v", all, err)
	}
	if all, err := ReadCompactions(context.Background(), path, []string{"other"}); err != nil || len(all) != 0 {
		t.Errorf("another chat has %+v, %v", all, err)
	}
}

func TestSummaryOfAMessageThatIsNotThereChangesNothing(t *testing.T) {
	e, _ := newSummaryTest(t, 3)
	if _, err := e.Summarize(context.Background(), "chat", SummaryInput{Positions: []int{0, 3}, Content: "x"}); err == nil {
		t.Error("no error")
	}
	expectReads(t, e, "[] m0 m1 m2")
}

func TestRewindKeepsOnlySummariesOfWhatIsLeft(t *testing.T) {
	never := func() error { return nil }
	for _, tt := range []struct {
		keep int
		want string
	}{
		{8, "[second] m4 m6 m7"},
		{6, "[second] m4"},
		// The second summary also stands for m5, which goes: back to the first one.
		{5, "[first] m3 m4"},
		{2, "[] m0 m1"},
	} {
		e, path := newSummaryTest(t, 8)
		e.mustSummarize(t, "first", 0, 1, 2)
		e.mustSummarize(t, "second", 3, 5)
		if err := e.RewindSession(context.Background(), "chat", numbered(0, tt.keep), never); err != nil {
			t.Fatal(err)
		}
		expectReads(t, e, tt.want)
		all, err := ReadCompactions(context.Background(), path, []string{"chat"})
		if err != nil || len(all) != strings.Count(tt.want, "first")+2*strings.Count(tt.want, "second") {
			t.Errorf("%d left: %+v, %v", tt.keep, all, err)
		}
		found, err := e.GetRetrieval().Grep(context.Background(), GrepInput{Pattern: "%second%", Scope: "summary"})
		if err != nil || (len(found.Summaries) > 0) != strings.Contains(tt.want, "second") {
			t.Errorf("%d left: the search finds %+v, %v", tt.keep, found.Summaries, err)
		}
	}
}

func TestRewindToAnotherHistoryDropsTheSummaries(t *testing.T) {
	e, _ := newSummaryTest(t, 6)
	e.mustSummarize(t, "first", 0, 1)
	other := numbered(0, 3)
	other[0].Content = "changed"
	if err := e.RewindSession(context.Background(), "chat", other, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	result, err := e.Assemble(context.Background(), "chat", AssembleInput{})
	if err != nil || result.Summary != "" || len(result.Messages) != 3 || result.Messages[0].Content != "changed" {
		t.Errorf("%+v, %v", result, err)
	}
}

func TestFailedRewindKeepsEverything(t *testing.T) {
	e, _ := newSummaryTest(t, 8)
	e.mustSummarize(t, "first", 0, 1, 2)
	e.mustSummarize(t, "second", 3, 5)
	before := e.reads(t)
	if err := e.RewindSession(context.Background(), "chat", numbered(0, 2), func() error { return errors.New("full") }); err == nil {
		t.Error("no error")
	}
	expectReads(t, e, before)
}

// Summaries of older versions are parts of the chat. The first new summary takes them in.
func TestSummariesOfOlderVersions(t *testing.T) {
	e, path := newSummaryTest(t, 6)
	ctx := context.Background()
	conv, err := e.store.GetConversationBySessionKey(ctx, "chat")
	if err != nil {
		t.Fatal(err)
	}
	ids, err := e.store.messageIDs(ctx, conv.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	var items []ContextItem
	for i := range 2 {
		old, err := e.store.CreateSummary(ctx, CreateSummaryInput{
			ConversationID: conv.ConversationID, Kind: SummaryKindLeaf, Content: fmt.Sprintf("old%d", i), TokenCount: 5,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.LinkSummaryToMessages(ctx, old.SummaryID, ids[2*i:2*i+2]); err != nil {
			t.Fatal(err)
		}
		items = append(items, ContextItem{Ordinal: 100 * (i + 1), ItemType: "summary", SummaryID: old.SummaryID})
	}
	items = append(items, ContextItem{Ordinal: 300, ItemType: "message", MessageID: ids[4]},
		ContextItem{Ordinal: 400, ItemType: "message", MessageID: ids[5]})
	if err := e.store.UpsertContextItems(ctx, conv.ConversationID, items); err != nil {
		t.Fatal(err)
	}
	expectReads(t, e, "[old0\n\nold1] m4 m5")
	if all, err := ReadCompactions(ctx, path, []string{"chat"}); err != nil || len(all) != 0 {
		t.Errorf("the page shows %+v, %v", all, err)
	}
	e.mustSummarize(t, "new", 4)
	expectReads(t, e, "[new] m5")
	if err := e.RewindSession(ctx, "chat", numbered(0, 4), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	expectReads(t, e, "[old0\n\nold1]")
	if err := e.RewindSession(ctx, "chat", numbered(0, 3), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	expectReads(t, e, "[old0] m2")
}
