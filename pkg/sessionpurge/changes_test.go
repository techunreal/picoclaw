package sessionpurge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/memory"
)

func TestChangesGoWithTheirChatAndAreNoneWithoutIt(t *testing.T) {
	dir := t.TempDir()
	put := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	put("chat.jsonl", `{"role":"user","content":"x"}`+"\n")
	put("chat.meta.json", `{"key":"chat"}`)
	put("other.jsonl", `{"role":"user","content":"x"}`+"\n")
	gone, kept, orphan := put("chat.changes", `{}`), put("other.changes", `{}`), put("orphan.changes", `{}`)

	// Neither the list nor the conversion of old chats takes a list of changes for a chat.
	store, err := memory.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := memory.MigrateFromJSON(context.Background(), dir, store); n != 0 || err != nil {
		t.Errorf("converted %d files, %v", n, err)
	}
	sessions := List([]string{dir}).Sessions
	if len(sessions) != 2 {
		t.Fatalf("sessions = %+v", sessions)
	}
	for _, s := range sessions {
		if s.Base == "chat" {
			if _, err := Delete(context.Background(), []string{dir}, []Session{s}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for path, want := range map[string]bool{gone: false, kept: true, orphan: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
	if left := List([]string{dir}).Sessions; len(left) != 1 || left[0].Base != "other" {
		t.Errorf("left = %+v", left)
	}
}
