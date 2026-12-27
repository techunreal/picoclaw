//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sipeed/picoclaw/pkg/agentfiles"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// changesPage is an open page of the Web UI: it knows the changes that it was sent.
type changesPage struct {
	fakeChannel
	mu    sync.Mutex
	shown map[string]map[string]agentfiles.View // by chat and ID
	last  map[string]agentfiles.Update
}

func (p *changesPage) FileChangesUpdated(chatID string, update agentfiles.Update) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shown[chatID] == nil {
		p.shown[chatID] = make(map[string]agentfiles.View)
	}
	for _, id := range update.Gone {
		delete(p.shown[chatID], id)
	}
	for _, change := range update.Changes {
		p.shown[chatID][change.ID] = change
	}
	p.last[chatID] = update
}

func (p *changesPage) FileChangesForgotten(chatID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.shown, chatID)
}

type changesManager struct {
	recordingChannelManager
	page *changesPage
}

func (m *changesManager) GetChannel(string) (channels.Channel, bool) { return m.page, true }

type changesTest struct {
	*stepTest
	page *changesPage
}

func newChangesTest(t *testing.T) *changesTest {
	t.Helper()
	s := newStepTest(t)
	page := &changesPage{shown: map[string]map[string]agentfiles.View{}, last: map[string]agentfiles.Update{}}
	s.al.channelManager = &changesManager{page: page}
	return &changesTest{s, page}
}

func (c *changesTest) memory() string { return c.path("workspace", "memory", "MEMORY.md") }
func (c *changesTest) soul() string   { return c.path("workspace", "SOUL.md") }

func put(path, content string) string {
	return call("write_file", map[string]any{"path": path, "content": content, "overwrite": true})
}

// text describes changes: file, lines and state.
func changeText(changes []agentfiles.View) string {
	var all []string
	for _, change := range changes {
		text := change.Path + ":"
		for _, line := range change.Lines {
			text += line.Op + line.Text
		}
		if change.Undone {
			text += " undone"
		}
		if change.Replaced {
			text += " replaced"
		}
		all = append(all, text)
	}
	return strings.Join(all, ", ")
}

// stored returns the changes that are saved with a chat.
func (c *changesTest) stored(t *testing.T, chat string) []agentfiles.View {
	t.Helper()
	var views []agentfiles.View
	for _, s := range c.chat(chat) {
		changes, err := agentfiles.ReadChanges(agentfiles.ChangesPath(s.Dir, s.Base))
		if err != nil {
			t.Fatal(err)
		}
		for _, change := range changes {
			if change.Answer.EndedAt.IsZero() {
				t.Errorf("the end of the answer is missing: %+v", change)
			}
			views = append(views, change.View())
		}
	}
	return views
}

// expect compares the changes that are stored with a chat, and what an open page shows.
func (c *changesTest) expect(t *testing.T, chat, want string) []agentfiles.View {
	t.Helper()
	views := c.stored(t, chat)
	if got := changeText(views); got != want {
		t.Errorf("stored changes = %q, want %q", got, want)
	}
	c.page.mu.Lock()
	defer c.page.mu.Unlock()
	shown := c.page.shown["pico:"+chat]
	if len(shown) != len(views) {
		t.Errorf("the page shows %d changes, want %d", len(shown), len(views))
	}
	for _, view := range views {
		if changeText([]agentfiles.View{shown[view.ID]}) != changeText([]agentfiles.View{view}) {
			t.Errorf("the page shows %+v, want %+v", shown[view.ID], view)
		}
	}
	return views
}

func (c *changesTest) undo(chat, id string) error {
	var keys []string
	for _, s := range c.chat(chat) {
		keys = append(keys, s.Meta.Key)
	}
	_, err := c.al.UndoFileChange(context.Background(), "pico:"+chat, keys, id)
	return err
}

func TestAnswerShowsWhatItChanged(t *testing.T) {
	c := newChangesTest(t)
	c.write(t, c.memory(), "a\nb\n")
	c.say(t, "chat", nil,
		call("edit_file", map[string]any{"path": c.memory(), "old_text": "b", "new_text": "x"}),
		call("append_file", map[string]any{"path": c.memory(), "content": "c\n"}),
		call("edit_file", map[string]any{"path": c.memory(), "old_text": "not there", "new_text": "x"}),
		put(c.path("workspace", "notes.md"), "ordinary file"),
		put(c.path("workspace", "skills", "demo", "SKILL.md"), "skill"))
	views := c.expect(t, "chat", "memory/MEMORY.md:-b+x+c, skills/demo/SKILL.md:+skill")
	if request := c.lastRequestText(); strings.Contains(request, "undid") || strings.Contains(request, views[0].ID) {
		t.Error("the model got something of the change")
	}

	// It is not in the chat.
	for _, s := range c.chat("chat") {
		data, _ := os.ReadFile(filepath.Join(s.Dir, s.Base+".jsonl"))
		if strings.Contains(string(data), views[0].ID) {
			t.Error("the change is in the history of the chat")
		}
	}
	for _, view := range views {
		if err := c.undo("chat", view.ID); err != nil {
			t.Fatal(err)
		}
	}
	c.expect(t, "chat", "memory/MEMORY.md:-b+x+c undone, skills/demo/SKILL.md:+skill undone")
	if got := c.read(c.memory()); got != "a\nb\n" {
		t.Errorf("MEMORY.md = %q", got)
	}
	if err := c.undo("chat", "unknown"); !errors.Is(err, agentfiles.ErrNoChange) {
		t.Errorf("error = %v", err)
	}
}

func (c *changesTest) lastRequestText() string {
	c.model.mu.Lock()
	defer c.model.mu.Unlock()
	return c.model.requests[len(c.model.requests)-1].all
}

func TestAnswersThatEndInAnotherWayShowTheirChanges(t *testing.T) {
	c := newChangesTest(t)
	c.write(t, c.memory(), "0")
	c.sendRaw(t, "", "stopped", put(c.memory(), "1")+"\nhold", nil)
	<-c.model.started
	c.sendRaw(t, "", "stopped", "/stop", nil)
	c.waitQuiet(t, 2)
	c.expect(t, "stopped", "memory/MEMORY.md:-0+1")

	c.say(t, "failed", nil, put(c.memory(), "2"), "fail")
	c.expect(t, "failed", "memory/MEMORY.md:-1+2")
}

func TestChangesOfSubAgentsAreInTheChat(t *testing.T) {
	c := newChangesTest(t)
	other := c.path("agents", "research", "SOUL.md")
	c.say(t, "chat", nil, delegated("subtask", put(c.memory(), "1"), put(other, "2")), put(c.memory(), "3"))
	views := c.expect(t, "chat", "memory/MEMORY.md:+3, SOUL.md:+2")
	if views[0].Owner != "" || views[1].Owner != "research" {
		t.Errorf("owners = %q, %q", views[0].Owner, views[1].Owner)
	}

	// In the background, after the answer and after the next question.
	c.sendRaw(t, "", "later", call("spawn", map[string]any{
		"task": "subtask\nhold\n" + put(c.soul(), "late"), "label": "x",
	}), nil)
	<-c.model.started
	var key string
	waitUntil(t, "the answer did not end", func() bool {
		if stored := c.chat("later"); key == "" && len(stored) == 1 {
			key = stored[0].Meta.Key
		}
		return key != "" && c.al.getActiveTurnState(key) == nil
	})
	c.sendRaw(t, "", "later", "next question", nil)
	waitUntil(t, "the next answer did not end", func() bool {
		return strings.Contains(c.lastRequestText(), "next question") &&
			c.al.getActiveTurnState(key) == nil
	})
	close(c.model.release)
	c.waitQuiet(t, 0)
	waitUntil(t, "the change is not shown", func() bool {
		c.page.mu.Lock()
		defer c.page.mu.Unlock()
		return len(c.page.shown["pico:later"]) == 1
	})
	c.waitQuiet(t, 0)
	c.expect(t, "later", "SOUL.md:+late")
}

func TestReplacedAnswerKeepsItsChanges(t *testing.T) {
	c := newChangesTest(t)
	c.write(t, c.memory(), "0")
	regenerate := map[string]string{"regenerate": "true"}
	edit := map[string]string{"edit_last": "true"}

	c.say(t, "chat", nil, "first", put(c.soul(), "s"))
	c.say(t, "chat", nil, "second", put(c.memory(), "1"))
	c.say(t, "chat", edit, "edited, changes nothing")
	c.expect(t, "chat", "SOUL.md:+s, memory/MEMORY.md:-0+1 replaced")
	c.say(t, "chat", edit, "edited again", put(c.memory(), "2"))
	views := c.expect(t, "chat", "SOUL.md:+s, memory/MEMORY.md:-0+2")

	// The answer that said "saved" is replaced: the model has nothing to be told.
	if err := c.undo("chat", views[1].ID); err != nil {
		t.Fatal(err)
	}
	c.say(t, "chat", regenerate, "")
	c.expect(t, "chat", "SOUL.md:+s, memory/MEMORY.md:-0+2 undone replaced, memory/MEMORY.md:-0+2")
	if got := c.lastRequestText(); strings.Contains(got, "undid") {
		t.Error("the model was told about an answer that is gone")
	}

	// Back to what was there before: nothing is left to show.
	c.say(t, "gone", nil, put(c.memory(), "3"))
	c.say(t, "gone", edit, put(c.memory(), "2"))
	c.expect(t, "gone", "")
}

func TestModelLearnsOnceWhatWasUndone(t *testing.T) {
	c := newChangesTest(t)
	resetAutoMemorySwitches(t)
	c.write(t, c.memory(), "0")
	c.say(t, "chat", nil, "remember", put(c.memory(), "1"), put(c.soul(), "s"))
	views := c.stored(t, "chat")
	for _, view := range views {
		if err := c.undo("chat", view.ID); err != nil {
			t.Fatal(err)
		}
	}
	const line = "The user undid your change in this chat of: memory/MEMORY.md, SOUL.md."
	c.say(t, "chat", nil, "next")
	request := c.request(t, "next")
	if strings.Count(request.all, line) != 1 || !strings.Contains(request.system, line) {
		t.Errorf("the model was not told once, in the system message:\n%s", request.all)
	}
	c.say(t, "other", nil, "elsewhere")
	if strings.Contains(c.request(t, "elsewhere").all, "undid") {
		t.Error("another chat was told")
	}
	c.waitNote(t, "User: elsewhere")
	// Nothing that is stored has the line: no history, title, search index or daily note.
	if found := filesContaining(t, c.home, "undid your change"); len(found) != 0 {
		t.Errorf("the line is in %v", found)
	}
	// The user asks for it again after all.
	c.say(t, "chat", nil, "again", put(c.memory(), "1"))
	c.say(t, "chat", nil, "after that")
	c.waitNote(t, "User: after that")
	if got := c.request(t, "after that").system; !strings.Contains(got, "this chat of: SOUL.md.") {
		t.Errorf("the line does not end with a new change:\n%s", got)
	}
}

// waitNote waits for the automatic note, which is written after the answer.
func (c *changesTest) waitNote(t *testing.T, text string) {
	t.Helper()
	note := NewMemoryStore(c.path("workspace")).getTodayFile()
	waitUntil(t, "no automatic note", func() bool { return strings.Contains(c.read(note), text) })
	// Its last step is under the same lock.
	unlock, err := fileLayout(c.cfg, "").Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestAutomaticNoteIsNoChangeOfTheAnswer(t *testing.T) {
	c := newChangesTest(t)
	resetAutoMemorySwitches(t)
	c.say(t, "plain", nil, "hello")
	c.expect(t, "plain", "")
	note := NewMemoryStore(c.path("workspace")).getTodayFile()
	c.waitNote(t, "User: hello")
	before := c.read(note)
	c.say(t, "chat", nil, "write", call("append_file", map[string]any{"path": note, "content": "\nof the agent"}))
	c.waitNote(t, "User: write")
	after := c.read(note)
	if !strings.HasPrefix(after, before+"\nof the agent\n- ") {
		t.Fatalf("note = %q", after)
	}
	if err := c.undo("chat", c.stored(t, "chat")[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := c.read(note); got != strings.Replace(after, "\nof the agent", "", 1) {
		t.Errorf("note = %q", got)
	}
}

func TestIncognitoChangesStayInMemory(t *testing.T) {
	c := newChangesTest(t)
	c.write(t, c.soul(), "0")
	for _, content := range []string{secretQuestion + " 1", secretQuestion + " 2"} {
		c.say(t, newGhost, incognitoRaw, delegated(put(c.soul(), content)))
	}
	if found := filesContaining(t, c.home, secretQuestion); len(found) != 1 || !strings.HasPrefix(found[0], "workspace/SOUL.md") {
		t.Errorf("the text is in %v", found)
	}
	c.page.mu.Lock()
	shown := c.page.shown["pico:"+newGhost]
	c.page.mu.Unlock()
	if len(shown) != 2 {
		t.Fatalf("the page shows %+v", shown)
	}
	undone := 0
	for range shown {
		for id, change := range shown {
			if !change.Undone && c.undo(newGhost, id) == nil {
				undone++
			}
		}
	}
	if got := c.read(c.soul()); got != "0" {
		t.Errorf("SOUL.md = %q after %d undone changes", got, undone)
	}
	if found := filesContaining(t, c.home, secretQuestion); len(found) != 0 {
		t.Errorf("after undoing, the text is in %v", found)
	}

	c.say(t, newGhost, incognitoRaw, put(c.soul(), "last"))
	c.page.mu.Lock()
	last := c.page.last["pico:"+newGhost].Changes[0].ID
	c.page.mu.Unlock()
	if closed, err := c.al.CloseIncognitoChat(context.Background(), "pico", "pico:"+newGhost, true); !closed || err != nil {
		t.Fatalf("closed = %v, %v", closed, err)
	}
	if len(c.page.shown["pico:"+newGhost]) != 0 {
		t.Error("the channel still has the changes of the closed chat")
	}
	if err := c.undo(newGhost, last); !errors.Is(err, agentfiles.ErrNoChange) {
		t.Errorf("error = %v", err)
	}
}

// Two chats and the automatic note change the same files at the same time. Without the lock
// around reading and saving, one would write over the other.
func TestNoChangeIsLostWhenChatsWriteAtTheSameTime(t *testing.T) {
	c := newChangesTest(t)
	resetAutoMemorySwitches(t)
	note := NewMemoryStore(c.path("workspace")).getTodayFile()
	c.write(t, note, "start\n")
	const chats, lines = 4, 8
	var tasks []string
	for i := range chats {
		var steps []string
		for j := range lines {
			steps = append(steps, call("append_file", map[string]any{
				"path": note, "content": strings.Repeat(string(rune('a'+i)), 3) + string(rune('0'+j)) + "\n",
			}))
		}
		tasks = append(tasks, strings.Join(steps, "\n"))
	}
	for i, task := range tasks {
		c.sendRaw(t, "", "chat-"+string(rune('a'+i)), task, nil)
	}
	c.waitQuiet(t, chats*(lines+1))
	waitUntil(t, "automatic notes are missing", func() bool { return strings.Count(c.read(note), " — User: ") == chats })
	c.waitNote(t, "start")
	got := c.read(note)
	for i := range chats {
		for j := range lines {
			if line := strings.Repeat(string(rune('a'+i)), 3) + string(rune('0'+j)) + "\n"; !strings.Contains(got, line) {
				t.Errorf("%q is lost", line)
			}
		}
	}
}

func TestDeletedChatTakesItsChangesAlong(t *testing.T) {
	c := newChangesTest(t)
	c.say(t, "chat", nil, put(c.memory(), secretQuestion))
	c.write(t, c.memory(), "clean")
	if err := os.RemoveAll(c.path("backups")); err != nil {
		t.Fatal(err)
	}
	if err := c.deleteChat(t, "chat"); err != nil {
		t.Fatal(err)
	}
	c.expectNoSecrets(t)
	if left := sessionpurge.List(c.dirs()).Sessions; len(left) != 0 {
		t.Errorf("sessions = %+v", left)
	}
}
