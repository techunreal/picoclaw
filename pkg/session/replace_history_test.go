package session

import (
	"context"
	"errors"
	"testing"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// noSummaryStore cannot write a summary, like a full disk after the history was written.
type noSummaryStore struct{ *memory.JSONLStore }

func (noSummaryStore) SetSummary(context.Context, string, string) error {
	return errors.New("injected")
}

// The history and the summary change together or not at all.
func TestReplaceHistoryIsNotLeftHalfDone(t *testing.T) {
	inner, err := memory.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, text := range []string{"question", "old answer"} {
		if err := inner.AddMessage(ctx, "s", "user", text); err != nil {
			t.Fatal(err)
		}
	}
	if err := inner.SetSummary(ctx, "s", "old summary"); err != nil {
		t.Fatal(err)
	}
	b := NewJSONLBackend(noSummaryStore{inner})
	replaceErr := b.ReplaceHistory("s", []providers.Message{{Role: "user", Content: "question"}})
	history, summary := b.GetHistory("s"), b.GetSummary("s")
	replaced := len(history) == 1 && summary == ""
	kept := len(history) == 2 && summary == "old summary"
	if (replaceErr == nil && !replaced) || (replaceErr != nil && !kept) {
		t.Errorf("error = %v, but the session has %d messages and the summary %q", replaceErr, len(history), summary)
	}
}
