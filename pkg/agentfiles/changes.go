package agentfiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// ChangesSuffix ends the name of the file with the changes of a chat. It is next to the chat
// and must not look like one: ".json" and ".jsonl" files in that folder are read as chats,
// also by older versions.
const ChangesSuffix = ".changes"

// maxChanges is how many changes a chat remembers.
const maxChanges = 300

var (
	ErrNoChange = errors.New("this change is not known (any more)")
	// ErrChangedSince means that undoing would also take back what someone else did.
	ErrChangedSince = errors.New("the file was changed again after this answer")
	// ErrNotKept means that the file was too large or no text, so its content was not kept.
	ErrNotKept = errors.New("the earlier content was not kept")
)

// Reasons why a change has neither lines nor an undo.
const (
	NotKeptTooLarge = "too_large"
	NotKeptNotText  = "not_text"
)

// Answer is the answer in which an agent, or a sub-agent of it, changed something.
type Answer struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
}

// Change is what an answer did to one file, from before its first change to after its last.
type Change struct {
	ID     string    `json:"id"`
	Answer Answer    `json:"answer"`
	At     time.Time `json:"at"`
	Owner  string    `json:"owner,omitempty"`
	File   string    `json:"file"`
	// Path is the path in the workspace, to show it.
	Path string `json:"path"`

	Created bool   `json:"created,omitempty"` // the file did not exist
	Before  string `json:"before,omitempty"`  // revision
	After   string `json:"after"`             // revision

	Lines     []Line `json:"lines,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	NotKept   string `json:"not_kept,omitempty"`
	// Mixed is set when someone else changed the file between two changes of the answer.
	Mixed bool `json:"mixed,omitempty"`
	// Replaced is set when the user replaced the answer. The change of the file stayed.
	Replaced bool       `json:"replaced,omitempty"`
	UndoneAt *time.Time `json:"undone_at,omitempty"`

	// before is the content for Before when it must not be stored: an incognito chat
	// had written it.
	before []byte
}

// CanUndo reports whether nothing in the change itself keeps the user from undoing it.
func (c Change) CanUndo() bool { return c.UndoneAt == nil && c.NotKept == "" && !c.Mixed }

func (c Change) of(file File) bool { return c.Owner == file.Owner && c.File == file.ID }

// Chat says where the changes of a chat are remembered. The zero value remembers nothing.
type Chat struct {
	Path string // file with the changes
	// Incognito is the key of an incognito chat, whose changes are only in memory.
	Incognito string
}

// ChangesPath returns the file for a chat with this file name (without suffix).
func ChangesPath(sessionsDir, base string) string {
	return filepath.Join(sessionsDir, base+ChangesSuffix)
}

// Tracker makes the changes of the agents undoable. A process has one.
type Tracker struct {
	mu        sync.Mutex
	incognito map[string][]Change
	// private has the revisions with text of an incognito chat, by file. Later changes of
	// other chats build on that text, so theirs are in here too.
	private map[string]map[string]bool
}

func NewTracker() *Tracker {
	return &Tracker{incognito: make(map[string][]Change), private: make(map[string]map[string]bool)}
}

type changesFile struct {
	Changes []Change `json:"changes"`
}

// ReadChanges returns the changes in a file, oldest first. No file means none.
func ReadChanges(path string) ([]Change, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var stored changesFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("read the changes of a chat: %w", err)
	}
	return stored.Changes, nil
}

// Changes returns what is remembered of a chat, oldest first.
func (t *Tracker) Changes(chat Chat) ([]Change, error) {
	if chat.Incognito != "" {
		t.mu.Lock()
		defer t.mu.Unlock()
		return slices.Clone(t.incognito[chat.Incognito]), nil
	}
	if chat.Path == "" {
		return nil, nil
	}
	return ReadChanges(chat.Path)
}

func (t *Tracker) save(chat Chat, changes []Change) error {
	if extra := len(changes) - maxChanges; extra > 0 {
		changes = changes[extra:]
	}
	if chat.Incognito != "" {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.incognito[chat.Incognito] = changes
		return nil
	}
	if chat.Path == "" {
		return nil
	}
	if len(changes) == 0 {
		if err := os.Remove(chat.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(changesFile{changes})
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(chat.Path, data, 0o600)
}

// ForgetIncognito drops the changes of an incognito chat that was closed.
func (t *Tracker) ForgetIncognito(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.incognito, key)
}

func fileKey(file File) string { return file.Owner + "\n" + file.ID }

func (t *Tracker) isPrivate(file File, revision string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.private[fileKey(file)][revision]
}

func (t *Tracker) markPrivate(file File, revision string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := fileKey(file)
	if t.private[key] == nil {
		t.private[key] = make(map[string]bool)
	}
	t.private[key][revision] = true
}

// state is a file at one moment.
type state struct {
	exists   bool
	data     []byte // nil when it was not kept
	revision string
	notKept  string
	perm     os.FileMode
}

func stateOf(path string) (state, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state{}, nil
	}
	if err != nil {
		return state{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return state{}, err
	}
	if !info.Mode().IsRegular() {
		return state{}, fmt.Errorf("%s is not a file", path)
	}
	now := state{exists: true, perm: info.Mode().Perm()}
	hash := sha256.New()
	var head bytes.Buffer
	if _, err := io.Copy(io.MultiWriter(hash, &limitedBuffer{&head}), file); err != nil {
		return state{}, err
	}
	now.revision = hex.EncodeToString(hash.Sum(nil))
	switch err := CheckContent(head.Bytes()); {
	case errors.Is(err, ErrTooLarge):
		now.notKept = NotKeptTooLarge
	case err != nil:
		now.notKept = NotKeptNotText
	default:
		now.data = append([]byte{}, head.Bytes()...) // not nil, also for an empty file
	}
	return now, nil
}

// limitedBuffer keeps a little more than MaxSize, which is enough to see that it is too much.
type limitedBuffer struct{ buffer *bytes.Buffer }

func (b *limitedBuffer) Write(data []byte) (int, error) {
	if room := MaxSize + 1 - b.buffer.Len(); room > 0 {
		b.buffer.Write(data[:min(room, len(data))])
	}
	return len(data), nil
}

// Change runs change, which replaces the file at path, and remembers for the user what it
// did. Without room for the earlier content nothing is changed. A path that is none of the
// files is left alone. It reports whether there is something new to show.
func (t *Tracker) Change(
	ctx context.Context, layout Layout, path string, chat Chat, answer Answer, change func() error,
) (shown bool, err error) {
	file, ok := layout.Find(path)
	if !ok {
		return false, change()
	}
	unlock, err := layout.Lock(ctx)
	if err != nil {
		return false, fmt.Errorf("%s was not changed: %w", file.Rel, err)
	}
	defer unlock()

	before, err := stateOf(file.Path)
	if err != nil {
		return false, fmt.Errorf("%s was not changed: %w", file.Rel, err)
	}
	changes, err := t.Changes(chat)
	if err != nil {
		logger.WarnCF("agent-files", "Could not read the changes of a chat", map[string]any{"error": err.Error()})
		chat = Chat{Incognito: chat.Incognito} // the list stays as it is
	}
	open := lastOpen(changes, file, answer)
	continues := open >= 0 && before.exists && changes[open].After == before.revision
	private := before.exists && t.isPrivate(file, before.revision)

	var kept *Kept
	if before.data != nil && !continues && (chat.Incognito == "" || !private) {
		if kept, err = layout.Keep(file, before.data); err != nil {
			return false, fmt.Errorf(
				"%s was not changed, because PicoClaw could not keep its current version: %w", file.Rel, err)
		}
	}
	if err := change(); err != nil {
		kept.Cancel()
		return false, err
	}
	after, err := stateOf(file.Path)
	if err != nil || !after.exists || (before.exists && after.revision == before.revision) {
		kept.Cancel()
		return false, err
	}
	kept.Done()
	if chat.Incognito != "" || private {
		t.markPrivate(file, after.revision)
	}
	warn := func(what string, err error) {
		if err != nil {
			logger.WarnCF("agent-files", what, map[string]any{"error": err.Error()})
		}
	}
	warn("Could not store who saved a file", layout.writtenBy(file, after.revision))

	if chat == (Chat{}) {
		return false, nil
	}
	changes = layout.record(changes, open, continues, file, answer, before, after)
	if err := t.save(chat, changes); err != nil {
		warn("Could not store a change", err)
		return false, nil
	}
	return true, nil
}

// lastOpen finds the change of the same answer that a new one continues.
func lastOpen(changes []Change, file File, answer Answer) int {
	for i := len(changes) - 1; i >= 0; i-- {
		if c := changes[i]; c.Answer.ID == answer.ID && c.of(file) && c.UndoneAt == nil {
			return i
		}
	}
	return -1
}

func (l Layout) record(
	changes []Change, open int, continues bool, file File, answer Answer, before, after state,
) []Change {
	step, truncated := limitLines(diffLines(before.data, after.data))
	notKept := before.notKept
	if notKept == "" {
		notKept = after.notKept
	}
	if notKept != "" {
		step, truncated = nil, false
	}
	// What the answer before it did, which the user replaced, only goes on without a break.
	if open >= 0 && changes[open].Replaced && !continues {
		open = -1
	}
	if open < 0 {
		change := Change{
			ID: newID(), Answer: answer, At: time.Now(), Owner: file.Owner, File: file.ID, Path: file.Rel,
			Created: !before.exists, Before: before.revision, After: after.revision,
			Lines: step, Truncated: truncated, NotKept: notKept, before: before.data,
		}
		return append(changes, change)
	}

	change := &changes[open]
	if continues && !change.Mixed && after.revision == change.Before {
		return slices.Delete(changes, open, open+1) // it is as it was before the answer
	}
	change.At, change.After, change.Replaced = time.Now(), after.revision, false
	change.Mixed = change.Mixed || !continues
	if notKept != "" {
		change.NotKept, change.Lines = notKept, nil
	}
	if change.NotKept != "" {
		return changes
	}
	if first, err := l.contentBefore(file, *change); err == nil && !change.Mixed {
		change.Lines, change.Truncated = limitLines(diffLines(first, after.data))
		return changes
	}
	if len(change.Lines) > 0 && len(step) > 0 {
		step = append([]Line{{Op: opGap}}, step...)
	}
	lines, cut := limitLines(append(change.Lines, step...))
	change.Lines, change.Truncated = lines, change.Truncated || truncated || cut
	return changes
}

// contentBefore returns what the file had before the change.
func (l Layout) contentBefore(file File, change Change) ([]byte, error) {
	if change.Created {
		return nil, nil
	}
	if change.before != nil {
		return change.before, nil
	}
	data, _, err := l.Version(file, change.Before)
	return data, err
}

func newID() string {
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	return hex.EncodeToString(id)
}

// End stores when an answer ended, and returns its changes.
func (t *Tracker) End(ctx context.Context, layout Layout, chat Chat, answer Answer) ([]Change, error) {
	return t.update(ctx, layout, chat, func(change *Change) bool {
		if change.Answer.ID != answer.ID {
			return false
		}
		change.Answer = answer
		return true
	})
}

// Replace moves the changes of the answers since a moment to the answer that takes their
// place, because the files stay changed.
func (t *Tracker) Replace(
	ctx context.Context, layout Layout, chat Chat, since time.Time, answer Answer,
) ([]Change, error) {
	return t.update(ctx, layout, chat, func(change *Change) bool {
		last := change.Answer.EndedAt
		if last.IsZero() {
			last = change.At
		}
		if last.Before(since) {
			return false
		}
		change.Answer, change.Replaced = answer, true
		return true
	})
}

func (t *Tracker) update(
	ctx context.Context, layout Layout, chat Chat, apply func(*Change) bool,
) ([]Change, error) {
	// Most answers change nothing, and need no lock to find that out.
	if changes, err := t.Changes(chat); err != nil || len(changes) == 0 {
		return nil, err
	}
	unlock, err := layout.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	changes, err := t.Changes(chat)
	if err != nil {
		return nil, err
	}
	var changed []Change
	for i := range changes {
		if apply(&changes[i]) {
			changed = append(changed, changes[i])
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	return changed, t.save(chat, changes)
}

// Undo puts a file back to what it was before a change. Undoing twice is not an error; the
// second time does nothing.
func (t *Tracker) Undo(ctx context.Context, layout Layout, chat Chat, id string) (Change, error) {
	unlock, err := layout.Lock(ctx)
	if err != nil {
		return Change{}, err
	}
	defer unlock()
	changes, err := t.Changes(chat)
	if err != nil {
		return Change{}, err
	}
	at := slices.IndexFunc(changes, func(c Change) bool { return c.ID == id })
	if at < 0 {
		return Change{}, ErrNoChange
	}
	change := &changes[at]
	if change.UndoneAt != nil {
		return *change, nil
	}
	file, err := layout.File(change.Owner, change.File)
	if err != nil {
		return *change, ErrNoChange // the agent is gone
	}
	switch {
	case change.NotKept != "":
		return *change, ErrNotKept
	case change.Mixed:
		return *change, ErrChangedSince
	}
	if err := t.restore(layout, file, *change, chat.Incognito != ""); err != nil {
		return *change, err
	}
	now := time.Now()
	change.UndoneAt = &now
	return *change, t.save(chat, changes)
}

func (t *Tracker) restore(layout Layout, file File, change Change, incognito bool) error {
	now, err := stateOf(file.Path)
	if err != nil {
		return err
	}
	if now.exists == !change.Created && now.revision == change.Before {
		return nil // someone else put it back
	}
	if !now.exists {
		return ErrChangedSince
	}
	var tail []byte
	if now.revision != change.After {
		var own bool
		if tail, own = layout.ownLinesAfter(file, change.After, now.data); !own {
			return ErrChangedSince
		}
	}
	first, err := layout.contentBefore(file, change)
	if err != nil {
		return err
	}
	agentRevision := ""
	if _, version, err := layout.Version(file, change.Before); err == nil && version.ByAgent {
		agentRevision = change.Before
	}

	var kept *Kept
	if !incognito {
		if kept, err = layout.Keep(file, now.data); err != nil {
			return err
		}
	}
	content := append(slices.Clone(first), tail...)
	if change.Created && len(tail) > 0 {
		content = append(noteHeader(file), bytes.TrimPrefix(tail, []byte("\n"))...)
	}
	if change.Created && len(tail) == 0 {
		err = removeFile(file)
	} else {
		err = writeFile(file, content, now.perm)
	}
	if err != nil {
		kept.Cancel()
		return err
	}
	kept.Done()

	err = layout.writtenBy(file, agentRevision)
	if incognito {
		t.mu.Lock()
		private := t.private[fileKey(file)]
		t.mu.Unlock()
		err = errors.Join(err, layout.Forget(file, private))
	}
	if err != nil {
		logger.WarnCF("agent-files", "Could not clean up after undoing a change", map[string]any{"error": err.Error()})
	}
	return nil
}

// noteHeader is the first line of a daily note.
func noteHeader(file File) []byte {
	day, err := time.Parse("20060102", strings.TrimPrefix(file.ID, dailyPrefix))
	if err != nil {
		return nil
	}
	return NoteHeader(day)
}

// NoteHeader starts the daily note of a day.
func NoteHeader(day time.Time) []byte { return []byte("# " + day.Format("2006-01-02") + "\n\n") }

func writeFile(file File, content []byte, perm os.FileMode) error {
	path := file.Path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved // the link itself stays
	}
	if perm == 0 {
		perm = 0o600
	}
	return fileutil.WriteFileAtomic(path, content, perm)
}

// removeFile also removes the folders of a skill that are empty then.
func removeFile(file File) error {
	if err := os.Remove(file.Path); err != nil {
		return err
	}
	if inSkill, ok := strings.CutPrefix(file.Rel, "skills/"); ok {
		folder := filepath.Dir(file.Path)
		for range strings.Count(inSkill, "/") {
			if os.Remove(folder) != nil {
				break
			}
			folder = filepath.Dir(folder)
		}
	}
	return nil
}

// View is a change as the chat shows it.
type View struct {
	ID        string `json:"id"`
	Owner     string `json:"owner,omitempty"`
	File      string `json:"file"`
	Path      string `json:"path"`
	Created   bool   `json:"created,omitempty"`
	Lines     []Line `json:"lines,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	NotKept   string `json:"not_kept,omitempty"`
	Mixed     bool   `json:"mixed,omitempty"`
	Replaced  bool   `json:"replaced,omitempty"`
	Undone    bool   `json:"undone,omitempty"`
}

func (c Change) View() View {
	return View{
		ID: c.ID, Owner: c.Owner, File: c.File, Path: c.Path, Created: c.Created, Lines: c.Lines,
		Truncated: c.Truncated, NotKept: c.NotKept, Mixed: c.Mixed, Replaced: c.Replaced, Undone: c.UndoneAt != nil,
	}
}

// Update tells the open pages of a chat what is new. A page puts the changes below the
// answer to a question: the one with this ID, or the last one asked before the answer ended.
type Update struct {
	QuestionID string `json:"question_id,omitempty"`
	AnsweredAt int64  `json:"answered_at,omitempty"` // Unix milliseconds
	Changes    []View `json:"changes"`
	// Gone are the IDs of changes that are not there any more.
	Gone []string `json:"gone,omitempty"`
}
