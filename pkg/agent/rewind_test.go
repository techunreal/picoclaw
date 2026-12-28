//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/seahorse"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
)

type rewindChannel struct {
	fakeChannel
	mu       sync.Mutex
	rejected []string
}

func (c *rewindChannel) RejectRewind(chatID, _, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rejected = append(c.rejected, chatID+" "+message)
}

type rewindManager struct {
	recordingChannelManager
	channel *rewindChannel
}

func (m *rewindManager) GetChannel(string) (channels.Channel, bool) { return m.channel, true }

type rewindTest struct {
	*forgetTest
	channel *rewindChannel
	key     string
	before  string
}

// newRewindTest has a chat with two questions and the answers to them.
func newRewindTest(t *testing.T) *rewindTest {
	t.Helper()
	f := newForgetTest(t)
	channel := &rewindChannel{}
	f.al.channelManager = &rewindManager{channel: channel}
	f.send(t, "", "chat", "first question")
	f.waitIdle(t, 1)
	f.send(t, "", "chat", "second question")
	f.waitIdle(t, 2)
	r := &rewindTest{forgetTest: f, channel: channel, key: f.chat("chat")[0].Meta.Key}
	r.before = r.stored()
	return r
}

func (r *rewindTest) stored() string {
	return sessionTexts(r.al.GetRegistry().GetDefaultAgent().Sessions.GetHistory(r.key))
}

func (r *rewindTest) database(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(r.home, "workspace", "sessions", seahorse.DatabaseFile)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (r *rewindTest) expectNothingChanged(t *testing.T, requests int) {
	t.Helper()
	if got := r.provider.requestCount(); got != requests {
		t.Errorf("the model was called %d times, want %d:\n%s", got, requests, r.lastRequest())
	}
	if after := r.stored(); after != r.before {
		t.Errorf("the chat file changed:\n%s\nwas:\n%s", after, r.before)
	}
	r.channel.mu.Lock()
	if len(r.channel.rejected) != 1 || !strings.Contains(r.channel.rejected[0], "Nothing was changed") {
		t.Errorf("the chat was told %q", r.channel.rejected)
	}
	r.channel.mu.Unlock()

	// The model has to see the whole history in the next turn.
	r.send(t, "", "chat", "third question")
	r.waitIdle(t, requests+1)
	seen := r.lastRequest()
	for _, want := range []string{"first question", "second question", "third question"} {
		if strings.Count(seen, want) != 1 {
			t.Errorf("the next request has %q %d times:\n%s", want, strings.Count(seen, want), seen)
		}
	}
	if answers := strings.Count(seen, "assistant: "+secretAnswer); answers != 2 {
		t.Errorf("the next request has %d answers, want 2", answers)
	}
}

func TestFailedRewindOfTheDatabaseChangesNothing(t *testing.T) {
	for _, flag := range []string{"regenerate", "edit_last"} {
		t.Run(flag, func(t *testing.T) {
			r := newRewindTest(t)
			if _, err := r.database(t).Exec(`CREATE TRIGGER broken BEFORE DELETE ON messages
				WHEN old.content = 'second question' BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
				t.Fatal(err)
			}
			r.sendRaw(t, "", "chat", "second question, edited", map[string]string{flag: "true"})
			waitUntil(t, "no answer", func() bool {
				r.channel.mu.Lock()
				defer r.channel.mu.Unlock()
				return len(r.channel.rejected) > 0 || r.provider.requestCount() > 2
			})
			r.waitIdle(t, 2)
			r.expectNothingChanged(t, 2)
		})
	}
}

// brokenStore cannot replace a history, like a full disk.
type brokenStore struct{ *session.JSONLBackend }

func (brokenStore) ReplaceHistory(string, []providers.Message) error { return errors.New("injected") }

func TestFailedRewindOfTheChatFileRestoresTheDatabase(t *testing.T) {
	r := newRewindTest(t)
	agent := r.al.GetRegistry().GetDefaultAgent()
	working := agent.Sessions.(*session.JSONLBackend)
	agent.Sessions = brokenStore{working}
	if _, err := r.database(t).Exec(`INSERT INTO summaries (summary_id, conversation_id, kind, content)
		SELECT 'kept', conversation_id, 'leaf', 'a summary' FROM conversations WHERE session_key = ?`, r.key); err != nil {
		t.Fatal(err)
	}
	r.sendRaw(t, "", "chat", "second question", map[string]string{"regenerate": "true"})
	waitUntil(t, "the chat was not told", func() bool {
		r.channel.mu.Lock()
		defer r.channel.mu.Unlock()
		return len(r.channel.rejected) > 0
	})
	r.waitIdle(t, 2)
	agent.Sessions = working
	var summaries int
	if err := r.database(t).QueryRow("SELECT COUNT(*) FROM summaries").Scan(&summaries); err != nil || summaries != 1 {
		t.Errorf("%d summaries, want the old one: %v", summaries, err)
	}
	r.expectNothingChanged(t, 2)
}

func TestRegenerateSkipsMessagesOfTheRuntime(t *testing.T) {
	f := newForgetTest(t)
	helper := f.addHelper("main")
	f.send(t, "", "chat", "first question")
	f.waitIdle(t, 1)
	f.send(t, "", "chat", "use helper")
	callback := <-helper.callback
	f.waitIdle(t, 3)
	callback(context.Background(), tools.NewToolResult(backgroundText))
	f.waitIdle(t, 4)

	f.sendRaw(t, "", "chat", "real question", map[string]string{"edit_last": "true"})
	f.waitIdle(t, 5)
	seen := f.lastRequest()
	if strings.Contains(seen, backgroundText) || strings.Contains(seen, "use helper") ||
		!strings.Contains(seen, "first question") || !strings.HasSuffix(seen, "real question") {
		t.Errorf("the request after the edit is wrong:\n%s", seen)
	}
}
