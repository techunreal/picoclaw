package permission

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	s := NewStore(path)
	if s.Mode() != Normal || len(s.Commands()) != 0 {
		t.Fatalf("a new store has mode %q and %v", s.Mode(), s.Commands())
	}
	if err := s.SetMode(Restricted); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Allow("main", "/work", "make"); err != nil {
			t.Fatal(err)
		}
	}
	s = NewStore(path)
	if s.Mode() != Restricted || len(s.Commands()) != 1 || !s.IsAllowed("main", "/work", "make") {
		t.Errorf("after a restart: %q, %v", s.Mode(), s.Commands())
	}
	for _, other := range [][3]string{{"b", "/work", "make"}, {"main", "/", "make"}, {"main", "/work", "make "}} {
		if s.IsAllowed(other[0], other[1], other[2]) {
			t.Errorf("%v is allowed", other)
		}
	}
	if err := s.Remove(s.Commands()[0].ID); err != nil || s.IsAllowed("main", "/work", "make") {
		t.Errorf("not removed: %v", err)
	}
}

func TestBrokenStoreIsNormal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	for _, text := range []string{"", "{", `{"mode":"everything"}`, `{"mode":1}`, `[]`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if mode := NewStore(path).Mode(); mode != Normal {
			t.Errorf("%q: mode %q", text, mode)
		}
	}
}

// What cannot be stored does not count: it would be gone after a restart without a word.
func TestStoreThatCannotBeWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folder")
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := NewStore(path)
	if err := s.SetMode(Unrestricted); err == nil || s.Mode() != Normal {
		t.Errorf("error %v, mode %q", err, s.Mode())
	}
}
