package seahorse

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newFileEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seahorse.db")
	engine, err := NewEngine(Config{DBPath: path}, mockCompleteFn)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, path
}

func TestEveryConnectionHasTheSameSettings(t *testing.T) {
	engine, _ := newFileEngine(t)
	ctx := context.Background()

	// Connections that are held at the same time cannot be the same one.
	for i := range 4 {
		conn, err := engine.store.db.Conn(ctx)
		if err != nil {
			t.Fatalf("Conn: %v", err)
		}
		defer conn.Close()
		for pragma, want := range map[string]int64{
			"busy_timeout":       5000,
			"synchronous":        1,
			"secure_delete":      1,
			"journal_size_limit": maxIdleWALBytes,
		} {
			var got int64
			if err := conn.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil {
				t.Fatalf("connection %d: %s: %v", i, pragma, err)
			}
			if got != want {
				t.Errorf("connection %d: %s = %d, want %d", i, pragma, got, want)
			}
		}
	}
}

func TestParallelSessionsDoNotLockEachOtherOut(t *testing.T) {
	engine, _ := newFileEngine(t)
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := fmt.Sprintf("session-%d", worker)
			for round := range 15 {
				history := []Message{
					{Role: "user", Content: "question"},
					{Role: "assistant", Content: fmt.Sprintf("answer %d", round)},
				}
				// A changed answer deletes and writes in one bootstrap.
				if err := engine.Bootstrap(ctx, key, history); err != nil {
					errs <- fmt.Errorf("%s round %d: %w", key, round, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestWALIsEmptiedOnOpenAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seahorse.db")
	engine, err := NewEngine(Config{DBPath: path}, mockCompleteFn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fill := func(engine *Engine, key string) {
		for range 40 {
			if _, err := engine.Ingest(ctx, key, []Message{{Role: "user", Content: strings.Repeat("text ", 4000)}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	walSize := func() int64 {
		info, err := os.Stat(path + "-wal")
		if err != nil {
			return 0
		}
		return info.Size()
	}

	// A second connection keeps the WAL file after the engine is closed, like a
	// gateway that was killed.
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var count int
	if err := other.QueryRow("SELECT COUNT(*) FROM messages").Scan(&count); err != nil {
		t.Fatal(err)
	}

	fill(engine, "one")
	if walSize() == 0 {
		t.Fatal("the test did not write to the WAL")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	if size := walSize(); size != 0 {
		t.Errorf("WAL after Close = %d bytes, want 0", size)
	}

	killed, err := NewEngine(Config{DBPath: path}, mockCompleteFn)
	if err != nil {
		t.Fatal(err)
	}
	fill(killed, "two")
	if walSize() == 0 {
		t.Fatal("the test did not write to the WAL")
	}
	_ = killed.store.db.Close() // no checkpoint: other still holds the file
	reopened, err := NewEngine(Config{DBPath: path}, mockCompleteFn)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if size := walSize(); size != 0 {
		t.Errorf("WAL after reopening = %d bytes, want 0", size)
	}
}

func TestDatabasePathWithSpecialCharacters(t *testing.T) {
	name := "a b%20#ü"
	if os.PathSeparator == '/' {
		name += "?x=1"
	}
	path := filepath.Join(t.TempDir(), name, "seahorse.db")
	engine, err := NewEngine(Config{DBPath: path}, mockCompleteFn)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the database is not where it should be: %v", err)
	}
}
