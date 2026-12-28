//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"os"
	"strings"
	"testing"
	"time"
)

func newNotesTest(t *testing.T) (*stepTest, *MemoryStore) {
	t.Helper()
	s := newStepTest(t)
	resetAutoMemorySwitches(t)
	SetMemoryAutoWrite(false)
	return s, NewMemoryStore(s.path("workspace"))
}

func (s *stepTest) systemFor(t *testing.T, chat, text string) string {
	t.Helper()
	s.say(t, chat, nil, text)
	return s.request(t, text).system
}

func TestDailyNotesOfAChatStayAsTheyWere(t *testing.T) {
	s, memory := newNotesTest(t)
	if err := memory.AppendToday("- first note"); err != nil {
		t.Fatal(err)
	}
	before := s.systemFor(t, "chat", "one")
	if !strings.Contains(before, "- first note") {
		t.Fatal("the chat does not know the note")
	}
	if err := memory.AppendToday("- second note"); err != nil {
		t.Fatal(err)
	}
	if after := s.systemFor(t, "chat", "two"); after != before {
		t.Errorf("a new note changed the start of the prompt:\n%s", after)
	}
	if other := s.systemFor(t, "other", "three"); !strings.Contains(other, "- second note") {
		t.Error("a new chat does not know the second note")
	}

	// What the user takes out of a note must not stay in the prompt.
	path := memory.getTodayFile()
	s.write(t, path, strings.Replace(s.read(path), "- first note", "", 1))
	if after := s.systemFor(t, "chat", "four"); strings.Contains(after, "- first note") || !strings.Contains(after, "- second note") {
		t.Errorf("the chat still has the old notes:\n%s", after)
	}
}

func TestFirstNoteOfTheDayDoesNotChangeARunningChat(t *testing.T) {
	s, memory := newNotesTest(t)
	before := s.systemFor(t, "chat", "one")
	if err := memory.AppendToday("- first note"); err != nil {
		t.Fatal(err)
	}
	if after := s.systemFor(t, "chat", "two"); after != before {
		t.Errorf("the first note changed the start of the prompt:\n%s", after)
	}
}

func TestDailyNotesAreReadAgainOnANewDay(t *testing.T) {
	s, memory := newNotesTest(t)
	builder := s.al.GetRegistry().GetDefaultAgent().ContextBuilder
	now := time.Now()
	builder.notes.now = func() time.Time { return now }
	s.systemFor(t, "chat", "one")
	if err := memory.AppendToday("- a note"); err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 1)
	if after := s.systemFor(t, "chat", "two"); !strings.Contains(after, "- a note") {
		t.Error("the chat does not know the note of yesterday")
	}
	// Notes that are too old by now leave the prompt.
	now = now.AddDate(0, 0, recentDailyNoteDays)
	if after := s.systemFor(t, "chat", "three"); strings.Contains(after, "- a note") {
		t.Error("the chat has a note that is too old")
	}
	if err := os.Remove(memory.getTodayFile()); err != nil {
		t.Fatal(err)
	}
}

func TestNotesThatCannotBeReadDoNotReplaceTheOldOnes(t *testing.T) {
	memory := NewMemoryStore(t.TempDir())
	notes := newPinnedNotes()
	path := memory.getTodayFile()
	broken := func() {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path, 0o755); err != nil { // reading a folder fails
			t.Fatal(err)
		}
	}
	broken()
	notes.read(memory, "chat")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := memory.AppendToday("- a note"); err != nil {
		t.Fatal(err)
	}
	if text := notes.read(memory, "chat"); !strings.Contains(text, "- a note") {
		t.Errorf("the chat has no notes because they could not be read once: %q", text)
	}
	broken()
	if text := notes.read(memory, "chat"); !strings.Contains(text, "- a note") {
		t.Errorf("the chat lost its notes: %q", text)
	}
}
