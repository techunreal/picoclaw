package memory

import (
	"context"
	"os"
	"testing"

	"github.com/sipeed/picoclaw/pkg/providers"
)

// A history that cannot be replaced has to stay exactly as it was, also when older
// messages of the file were hidden by an offset.
func TestSetHistoryFailureKeepsTheOldHistory(t *testing.T) {
	store, err := NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, text := range []string{"hidden", "one", "two"} {
		if err := store.AddMessage(ctx, "s", "user", text); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.TruncateHistory(ctx, "s", 2); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSummary(ctx, "s", "old summary"); err != nil {
		t.Fatal(err)
	}
	// A folder in the place of the file makes the rename fail.
	path := store.jsonlPath("s")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path+"/x", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.SetHistory(ctx, "s", []providers.Message{{Role: "user", Content: "new"}}); err == nil {
		t.Fatal("SetHistory did not fail")
	}
	if err := store.ReplaceHistory(ctx, "s", []providers.Message{{Role: "user", Content: "new"}}); err == nil {
		t.Fatal("ReplaceHistory did not fail")
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	history, err := store.GetHistory(ctx, "s")
	if err != nil || len(history) != 2 || history[0].Content != "one" {
		t.Errorf("history = %+v, %v; want the two old messages", history, err)
	}
	if summary, err := store.GetSummary(ctx, "s"); err != nil || summary != "old summary" {
		t.Errorf("summary = %q, %v; want the old one", summary, err)
	}
}
