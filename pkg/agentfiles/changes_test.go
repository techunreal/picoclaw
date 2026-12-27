package agentfiles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type trackerTest struct {
	*testing.T
	tracker *Tracker
	layout  Layout
	answers int
}

func newTrackerTest(t *testing.T) *trackerTest {
	return &trackerTest{T: t, tracker: NewTracker(), layout: testLayout(t)}
}

func (t *trackerTest) chat(name string) Chat {
	if strings.HasPrefix(name, "ghost") {
		return Chat{Incognito: name}
	}
	return Chat{Path: ChangesPath(filepath.Join(t.layout.Main, "sessions"), name)}
}

func (t *trackerTest) answer() Answer {
	t.answers++
	return Answer{ID: fmt.Sprint("answer-", t.answers), StartedAt: time.Now()}
}

func (t *trackerTest) path(id string) string {
	file, err := t.layout.File("", id)
	if err != nil {
		t.Fatal(err)
	}
	return file.Path
}

func (t *trackerTest) set(chat string, answer Answer, id, content string) {
	t.Helper()
	path := t.path(id)
	if _, err := t.tracker.Change(context.Background(), t.layout, path, t.chat(chat), answer, func() error {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(content), 0o600)
	}); err != nil {
		t.Fatal(err)
	}
}

func (t *trackerTest) changes(chat string) []Change {
	t.Helper()
	changes, err := t.tracker.Changes(t.chat(chat))
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

func (t *trackerTest) undo(chat string, index int) error {
	t.Helper()
	_, err := t.tracker.Undo(context.Background(), t.layout, t.chat(chat), t.changes(chat)[index].ID)
	return err
}

func (t *trackerTest) expect(id, want string) {
	t.Helper()
	data, err := os.ReadFile(t.path(id))
	if err != nil {
		data = []byte("(none)")
	}
	if string(data) != want {
		t.Errorf("%s = %q, want %q", id, data, want)
	}
}

func lineText(change Change) string {
	var all []string
	for _, line := range change.Lines {
		all = append(all, line.Op+line.Text)
	}
	return strings.Join(all, "|")
}

func TestOneChangeForEachFileOfAnAnswer(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("memory"), "a\nb\nc\nd\n")
	answer := t.answer()
	t.set("chat", answer, "memory", "a\nX\nc\nd\n")
	t.set("chat", answer, "memory", "a\nY\nc\nd\ne\n")
	t.set("chat", answer, "soul", "new\n")
	changes := t.changes("chat")
	if len(changes) != 2 || lineText(changes[0]) != "-b|+Y|@|+e" || lineText(changes[1]) != "+new" || !changes[1].Created {
		t.Fatalf("changes = %+v", changes)
	}
	// Later changes do not alter what is shown.
	t.set("chat", t.answer(), "memory", "gone")
	if got := lineText(t.changes("chat")[0]); got != "-b|+Y|@|+e" {
		t.Errorf("lines = %s", got)
	}

	answer = t.answer()
	t.set("other", answer, "memory", "draft")
	t.set("other", answer, "memory", "gone")
	if changes := t.changes("other"); len(changes) != 0 {
		t.Errorf("no difference is left, but changes = %+v", changes)
	}
	if _, err := os.Stat(t.chat("other").Path); err == nil {
		t.Error("an empty list stays on disk")
	}
}

func TestUndo(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("memory"), "old")
	answer := t.answer()
	t.set("chat", answer, "memory", "new")
	t.set("chat", answer, "skill:workspace:demo", "created")
	for range 2 { // from two devices
		for i := range 2 {
			if err := t.undo("chat", i); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.expect("memory", "old")
	t.expect("skill:workspace:demo", "(none)")
	if _, err := os.Stat(filepath.Dir(t.path("skill:workspace:demo"))); err == nil {
		t.Error("the empty folder of the skill is still there")
	}
	for _, change := range t.changes("chat") {
		if change.UndoneAt == nil {
			t.Errorf("%s is not marked as undone", change.File)
		}
	}
	// What was undone can be brought back from the history.
	file, _ := t.layout.File("", "memory")
	if got := contents(tt, t.layout, file); !strings.HasPrefix(got, "agent new, user old") {
		t.Errorf("history = %s", got)
	}
	if _, err := t.tracker.Undo(context.Background(), t.layout, t.chat("chat"), "nothing"); !errors.Is(err, ErrNoChange) {
		t.Errorf("error = %v", err)
	}
	// The same answer goes on: that is a new change.
	t.set("chat", answer, "memory", "again")
	if changes := t.changes("chat"); len(changes) != 3 || !changes[2].CanUndo() {
		t.Errorf("changes = %+v", changes)
	}
}

func TestUndoDoesNotOverwriteLaterChanges(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("memory"), "0")
	t.set("one", t.answer(), "memory", "1")
	t.set("two", t.answer(), "memory", "2")
	if err := t.undo("one", 0); !errors.Is(err, ErrChangedSince) {
		t.Errorf("error = %v", err)
	}
	t.expect("memory", "2")
	if err := t.undo("two", 0); err != nil {
		t.Fatal(err)
	}
	if err := t.undo("one", 0); err != nil {
		t.Errorf("after the later change was undone: %v", err)
	}
	t.expect("memory", "0")

	// Someone else in between two changes of one answer: undoing would take that back, too.
	answer := t.answer()
	t.set("three", answer, "memory", "a")
	write(tt, t.path("memory"), "a\nof the user")
	t.set("three", answer, "memory", "a\nof the user\nb")
	change := t.changes("three")
	if len(change) != 1 || change[0].CanUndo() || lineText(change[0]) != "-0|+a|@|+b" {
		t.Errorf("change = %+v", change)
	}
	if err := t.undo("three", 0); !errors.Is(err, ErrChangedSince) {
		t.Errorf("error = %v", err)
	}
	file, _ := t.layout.File("", "memory")
	if got := contents(tt, t.layout, file); !strings.Contains(got, "user a\nof the user") {
		t.Errorf("history = %s", got)
	}
	// Removed by hand.
	t.set("four", t.answer(), "memory", "z")
	if err := os.Remove(t.path("memory")); err != nil {
		t.Fatal(err)
	}
	if err := t.undo("four", 0); !errors.Is(err, ErrChangedSince) {
		t.Errorf("error = %v", err)
	}
}

func TestUndoWithoutTheEarlierVersion(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("soul"), "old")
	t.set("chat", t.answer(), "soul", "new")
	if err := os.RemoveAll(filepath.Join(t.layout.Home, "backups", "agent-files")); err != nil {
		t.Fatal(err)
	}
	if err := t.undo("chat", 0); !errors.Is(err, ErrNoVersion) {
		t.Errorf("error = %v", err)
	}
	t.expect("soul", "new")
}

func TestLinesOfPicoClawAreNoLaterChange(tt *testing.T) {
	t := newTrackerTest(tt)
	id := "daily:20260102"
	file, _ := t.layout.File("", id)
	add := func(line string) {
		before, _ := os.ReadFile(file.Path)
		after := string(before) + "\n" + line
		write(tt, file.Path, after)
		if err := t.layout.AddedLine(file, line, before, []byte(after)); err != nil {
			t.Fatal(err)
		}
	}
	t.set("one", t.answer(), id, "first")
	add("- auto 1")
	t.set("two", t.answer(), id, "first\n- auto 1\nsecond")
	add("- auto 2")
	add("- auto 3")
	if err := t.undo("one", 0); !errors.Is(err, ErrChangedSince) {
		t.Errorf("error = %v", err)
	}
	if err := t.undo("two", 0); err != nil {
		t.Fatal(err)
	}
	t.expect(id, "first\n- auto 1\n- auto 2\n- auto 3")
	if err := t.undo("one", 0); err != nil {
		t.Fatal(err)
	}
	t.expect(id, "# 2026-01-02\n\n- auto 1\n- auto 2\n- auto 3")

	for name, change := range map[string]func(string) string{
		"line of someone else at the end":     func(s string) string { return s + "\n- mine" },
		"line of someone else in between":     func(s string) string { return strings.Replace(s, "\n- auto", "\n- mine\n- auto", 1) },
		"line of PicoClaw changed":            func(s string) string { return strings.Replace(s, "auto 4", "auto 5", 1) },
		"text of the agent changed":           func(s string) string { return strings.Replace(s, "third", "THIRD", 1) },
		"line of PicoClaw not at the end":     func(s string) string { return "- auto 1\n" + s },
		"end of line added":                   func(s string) string { return s + "\n" },
		"part of a line of PicoClaw replaced": func(s string) string { return s[:len(s)-1] },
	} {
		write(tt, file.Path, "base")
		t.set(name, t.answer(), id, "base\nthird")
		add("- auto 4")
		before, _ := os.ReadFile(file.Path)
		after := change(string(before))
		write(tt, file.Path, after)
		if err := t.undo(name, 0); !errors.Is(err, ErrChangedSince) {
			t.Errorf("%s: error = %v", name, err)
		}
		t.expect(id, after)
	}
}

func TestReplacedAnswer(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("memory"), "0")
	replace := func(chat string, since time.Time) Answer {
		answer := t.answer()
		if _, err := t.tracker.Replace(context.Background(), t.layout, t.chat(chat), since, answer); err != nil {
			t.Fatal(err)
		}
		return answer
	}
	t.set("chat", t.answer(), "memory", "1")
	kept := t.answer()
	t.set("chat", kept, "soul", "kept")
	if _, err := t.tracker.End(context.Background(), t.layout, t.chat("chat"),
		Answer{ID: kept.ID, StartedAt: kept.StartedAt, EndedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	question := time.Now().Add(time.Millisecond)
	time.Sleep(2 * time.Millisecond)
	t.set("chat", t.answer(), "memory", "2")

	next := replace("chat", question)
	changes := t.changes("chat")
	if changes[0].Replaced || changes[1].Replaced || !changes[2].Replaced || changes[2].Answer.ID != next.ID {
		t.Fatalf("changes = %+v", changes)
	}
	t.set("chat", next, "memory", "3")
	changes = t.changes("chat")
	if len(changes) != 3 || changes[2].Replaced || lineText(changes[2]) != "-1|+3" {
		t.Fatalf("the changes were not joined: %+v", changes)
	}
	if err := t.undo("chat", 2); err != nil {
		t.Fatal(err)
	}
	t.expect("memory", "1")

	// What was undone stays apart, and so does a change with someone else in between.
	next = replace("chat", question)
	t.set("chat", next, "memory", "4")
	if changes = t.changes("chat"); len(changes) != 4 || lineText(changes[3]) != "-1|+4" {
		t.Fatalf("changes = %+v", changes)
	}
	next = replace("chat", question)
	write(tt, t.path("memory"), "user")
	t.set("chat", next, "memory", "5")
	if changes = t.changes("chat"); len(changes) != 5 || lineText(changes[4]) != "-user|+5" || !changes[4].CanUndo() {
		t.Fatalf("changes = %+v", changes)
	}
}

const secret = "SECRETWORD"

// onDisk returns the files below home that have the secret.
func (t *trackerTest) onDisk() []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(t.layout.Home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), secret) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestUndoneIncognitoTextIsGone(tt *testing.T) {
	t := newTrackerTest(tt)
	soul := t.path("soul")
	write(tt, soul, "old")
	t.set("ghost", t.answer(), "soul", secret+" 1")
	t.set("ghost", t.answer(), "soul", secret+" 2")
	if found := t.onDisk(); len(found) != 1 || found[0] != soul {
		t.Errorf("before undoing, the text is in %v", found)
	}
	// Another chat builds on it. Its change is stored, with the text that was there.
	t.set("chat", t.answer(), "soul", secret+" 2\nmore")
	if err := t.undo("ghost", 1); !errors.Is(err, ErrChangedSince) {
		t.Errorf("error = %v", err)
	}
	if err := t.undo("chat", 0); err != nil {
		t.Fatal(err)
	}
	for i := 1; i >= 0; i-- {
		if err := t.undo("ghost", i); err != nil {
			t.Fatal(err)
		}
	}
	t.expect("soul", "old")
	if found := t.onDisk(); len(found) != 0 {
		t.Errorf("the text is still in %v", found)
	}

	t.set("ghost", t.answer(), "user", secret)
	if err := t.undo("ghost", 2); err != nil {
		t.Fatal(err)
	}
	if found := t.onDisk(); len(found) != 0 {
		t.Errorf("a file that the chat made: the text is still in %v", found)
	}
	t.tracker.ForgetIncognito("ghost")
	if changes := t.changes("ghost"); len(changes) != 0 {
		t.Errorf("changes of the closed chat = %+v", changes)
	}
}

func TestFilesThatCannotBeKept(tt *testing.T) {
	t := newTrackerTest(tt)
	large := strings.Repeat("x\n", MaxSize/2) + "x"
	id := skillFileID("workspace", []string{"demo", "data.bin"})
	for i, test := range []struct{ before, after, want string }{
		{"a\x00b", "text", NotKeptNotText},
		{"text", "a\x00b", NotKeptNotText},
		{large, "text", NotKeptTooLarge},
		{"text", large, NotKeptTooLarge},
	} {
		write(tt, t.path(id), test.before)
		t.set("chat", t.answer(), id, test.after)
		t.expect(id, test.after)
		change := t.changes("chat")[i]
		if change.NotKept != test.want || len(change.Lines) != 0 || change.CanUndo() {
			t.Errorf("%d: change = %+v", i, change)
		}
		if err := t.undo("chat", i); !errors.Is(err, ErrNotKept) {
			t.Errorf("%d: error = %v", i, err)
		}
	}
}

func TestNothingChangesWhenTheOldContentCannotBeKept(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("memory"), "old")
	write(tt, filepath.Join(t.layout.Home, "backups", "agent-files"), "in the way")
	changed := false
	_, err := t.tracker.Change(context.Background(), t.layout, t.path("memory"), t.chat("chat"), t.answer(),
		func() error { changed = true; return nil })
	if err == nil || changed || !strings.Contains(err.Error(), "memory/MEMORY.md was not changed") {
		t.Errorf("changed = %v, error = %v", changed, err)
	}
}

func TestAFailedChangeLeavesNothing(tt *testing.T) {
	t := newTrackerTest(tt)
	write(tt, t.path("memory"), "old")
	refused := errors.New("refused")
	shown, err := t.tracker.Change(context.Background(), t.layout, t.path("memory"), t.chat("chat"), t.answer(),
		func() error { return refused })
	file, _ := t.layout.File("", "memory")
	if shown || !errors.Is(err, refused) || len(t.changes("chat")) != 0 || contents(tt, t.layout, file) != "" {
		t.Errorf("shown = %v, error = %v, changes = %+v", shown, err, t.changes("chat"))
	}
}

func TestLongDiffsAreCut(t *testing.T) {
	many := strings.Repeat("line\nother\n", 3*maxComparedLines)
	lines, cut := limitLines(diffLines(nil, []byte(many)))
	if !cut || len(lines) != maxDiffLines {
		t.Errorf("%d lines, cut = %v", len(lines), cut)
	}
	lines, cut = limitLines(diffLines([]byte("a"), []byte(strings.Repeat("ü", maxLineBytes))))
	if !cut || len(lines) != 2 || len(lines[1].Text) > maxLineBytes+8 {
		t.Errorf("long line: %d lines, cut = %v", len(lines), cut)
	}
	if lines := diffLines([]byte("a\r\nb"), []byte("a\nb\n")); len(lines) != 0 {
		t.Errorf("only the line ends differ: %+v", lines)
	}
}

func TestAnEmptyFileCanBeRestored(tt *testing.T) {
	t := newTrackerTest(tt)
	for _, chat := range []string{"chat", "ghost"} {
		write(tt, t.path("memory"), "")
		t.set(chat, t.answer(), "memory", "text")
		if change := t.changes(chat)[0]; change.Created || lineText(change) != "+text" {
			t.Errorf("%s: change = %+v", chat, change)
		}
		if err := t.undo(chat, 0); err != nil {
			t.Errorf("%s: %v", chat, err)
		}
		t.expect("memory", "")
	}
}

// A list that cannot be read at the moment is not replaced by a new one.
func TestAnUnreadableListIsLeftAlone(tt *testing.T) {
	t := newTrackerTest(tt)
	path := t.chat("chat").Path
	write(tt, path, "not JSON")
	t.set("chat", t.answer(), "memory", "text")
	t.expect("memory", "text")
	if data, _ := os.ReadFile(path); string(data) != "not JSON" {
		t.Errorf("the list is now %q", data)
	}
}
