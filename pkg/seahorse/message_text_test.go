package seahorse

import (
	"context"
	"strings"
	"testing"
)

func TestMediaNoteHasNoData(t *testing.T) {
	for uri, want := range map[string]string{
		"data:image/png;base64," + strings.Repeat("QUJD", 1000): "[image: image/png, 2 KB]",
		"data:audio/wav;BASE64,QUI=":                            "[audio: audio/wav, 2 bytes]",
		"data:,hello":                                           "[media: 5 bytes]",
		"DATA:image/gif;base64":                                 "[media]",
		"media://abc":                                           "[media]",
		"":                                                      "[media]",
	} {
		if got := mediaNote(MessagePart{Type: "media", MediaURI: uri}); got != want {
			t.Errorf("%.40s: note = %q, want %q", uri, got, want)
		}
	}
	large := "data:image/jpeg;base64," + strings.Repeat("A", 4*1024*1024)
	if got := mediaNote(MessagePart{Type: "media", MediaURI: large}); got != "[image: image/jpeg, 3.0 MB]" {
		t.Errorf("note = %q", got)
	}
}

// Summaries of older versions can repeat the texts that this version does not write any more.
func TestOldSummariesAreCleanedWhenTheyAreRead(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	conv, err := s.GetOrCreateConversation(ctx, "old")
	if err != nil {
		t.Fatal(err)
	}
	stored := "PELICAN [media: data:image/jpeg;base64," + strings.Repeat("QUJD+/", 300) + "= ()]\n" +
		"[tool_use: exec, args: {}]\n[tool_result for call_1: done]\n[media: data:image/png;base64,QUJ"
	summary, err := s.CreateSummary(ctx, CreateSummaryInput{
		ConversationID: conv.ConversationID, Kind: SummaryKindLeaf, Content: stored,
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = "PELICAN [media: image data ()]\n[Tool call: exec, args: {}]\n[Tool result for call_1: done]\n[media: image data"
	loaded, err := s.GetSummary(ctx, summary.SummaryID)
	if err != nil || loaded.Content != want {
		t.Errorf("summary = %q, %v", loaded.Content, err)
	}
	all, err := s.GetSummariesByConversation(ctx, conv.ConversationID)
	if err != nil || len(all) != 1 || all[0].Content != want {
		t.Errorf("summaries = %+v, %v", all, err)
	}
	found, err := s.SearchSummaries(ctx, SearchInput{Pattern: "PELICAN"})
	if err != nil || len(found) != 1 || found[0].Content != want {
		t.Errorf("found = %+v, %v", found, err)
	}
	var raw string
	if err := s.db.QueryRow(`SELECT content FROM summaries`).Scan(&raw); err != nil || raw != stored {
		t.Errorf("the record was changed: %v", err)
	}
}
