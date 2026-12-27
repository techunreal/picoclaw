//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// Incognito chats have IDs that say so. A page from before 0.1.73.1 gave them ordinary ones.
const (
	oldGhost = "ghost"
	newGhost = "incognito-ghost"
)

// normalRaw is what a page sends that takes the chat for an ordinary one.
var normalRaw = map[string]string{"memory_enabled": "true"}

func setLogLevel(t *testing.T, level logger.LogLevel) {
	before := logger.GetLevel()
	logger.SetLevel(level)
	t.Cleanup(func() { logger.SetLevel(before) })
}

func logInto(t *testing.T, home string, level logger.LogLevel) {
	t.Helper()
	setLogLevel(t, level)
	if err := logger.EnableFileLogging(filepath.Join(home, "gateway.log")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.DisableFileLogging)
}

func (f *forgetTest) incognitoKeys(chat string) []string {
	return f.al.incognitoChat("pico", "pico:"+chat).sessionKeys()
}

func TestIncognitoChatStaysIncognitoWithoutTheMark(t *testing.T) {
	for _, chat := range []string{oldGhost, newGhost} {
		t.Run(chat, func(t *testing.T) {
			c := newIncognitoCronTest(t) // with a log file
			setLogLevel(t, logger.INFO)
			c.sendRaw(t, "", chat, "hello", incognitoRaw)
			c.waitIdle(t, 1)
			c.sendRaw(t, "", chat, secretQuestion, normalRaw)
			c.waitIdle(t, 2)
			c.expectNoSecrets(t)
			keys := c.incognitoKeys(chat)
			if len(keys) != 1 {
				t.Fatalf("sessions = %v", keys)
			}
			sessions := c.al.GetRegistry().GetDefaultAgent().Sessions
			if on, known := sessions.(session.SessionMemoryPreferenceStore).GetSessionMemoryEnabled(keys[0]); on || !known {
				t.Error("the message switched the memory on")
			}

			// What such a message starts belongs to the incognito chat as well.
			c.provider.mu.Lock()
			c.provider.toolCall = &providers.ToolCall{ID: "t1", Name: "cron", Arguments: remind("every_seconds")}
			c.provider.mu.Unlock()
			c.sendRaw(t, "", chat, "please", normalRaw)
			c.waitIdle(t, 4)
			if job := c.onlyJob(t); !job.Payload.Incognito || job.Name != cron.IncognitoJobName {
				t.Errorf("job = %+v", job)
			}

			// The user leaves. Nothing starts the chat again.
			if closed, err := c.al.CloseIncognitoChat(context.Background(), "pico", "pico:"+chat, true); !closed || err != nil {
				t.Fatalf("closed = %v, %v", closed, err)
			}
			for _, raw := range []map[string]string{normalRaw, incognitoRaw, nil} {
				c.sendRaw(t, "", chat, "late "+secretQuestion, raw)
			}
			c.barrier(t)
			c.waitIdle(t, 4)
			if got := c.provider.requestCount(); got != 4 {
				t.Errorf("the closed chat was started again: %d requests", got)
			}
			c.expectOnDisk(t, "at the end", inTaskFile)
		})
	}
}

// The page can still be open when the gateway comes back. The messages are gone, but the
// user can go on, and the chat stays incognito.
func TestIncognitoChatGoesOnAfterARestart(t *testing.T) {
	home := t.TempDir()
	start := func(t *testing.T) *forgetTest {
		f := newForgetTestIn(t, home)
		logInto(t, home, logger.INFO)
		return f
	}
	t.Run("before", func(t *testing.T) {
		f := start(t)
		for _, chat := range []string{oldGhost, newGhost} {
			f.sendRaw(t, "", chat, secretQuestion, incognitoRaw)
		}
		f.waitIdle(t, 2)
	})
	t.Run("after", func(t *testing.T) {
		f := start(t)
		for i, step := range []struct {
			chat string
			raw  map[string]string
		}{
			{oldGhost, incognitoRaw},
			{newGhost, incognitoRaw},
			{newGhost + "-2", normalRaw}, // even when only the ID says so
			{newGhost, normalRaw},
			{oldGhost, normalRaw},
		} {
			f.sendRaw(t, "", step.chat, secretQuestion, step.raw)
			f.waitIdle(t, i+1)
			if got := f.provider.requestCount(); got != i+1 {
				t.Fatalf("%s: %d requests, want %d", step.chat, got, i+1)
			}
		}
		f.expectNoSecrets(t)
		if saved := len(f.chat(oldGhost)) + len(f.chat(newGhost)) + len(f.chat(newGhost+"-2")); saved != 0 {
			t.Errorf("%d of the chats are saved", saved)
		}
	})
}

// The heartbeat writes to the last chat, and that address is saved.
func TestIncognitoChatIsNotTheLastChat(t *testing.T) {
	f := newForgetTest(t)
	f.send(t, "", "normal", "hello")
	f.waitIdle(t, 1)
	for i, raw := range []map[string]string{incognitoRaw, normalRaw} {
		f.sendRaw(t, "", oldGhost, "hello", raw)
		f.sendRaw(t, "", newGhost, "hello", raw)
		f.waitIdle(t, 3+2*i)
	}
	if got := f.al.state.GetLastChannel(); got != "pico:pico:normal" {
		t.Errorf("last chat = %q", got)
	}
}

// probeTool records whether its calls know that the chat is incognito.
type probeTool struct {
	changeTool
	incognito chan bool
}

func (*probeTool) Name() string { return "probe" }
func (p *probeTool) Execute(ctx context.Context, _ map[string]any) *tools.ToolResult {
	p.incognito <- tools.ToolIncognito(ctx)
	return tools.SilentResult("ok")
}

func TestSubAgentsKnowThatTheChatIsIncognito(t *testing.T) {
	f := newGateTest(t)
	probe := &probeTool{incognito: make(chan bool, 1)}
	f.al.registry.GetDefaultAgent().Tools.Register(probe)
	const text = `call: subagent {"task":"go\ncall: probe {}"}`
	for _, chat := range []string{oldGhost, newGhost} {
		f.sendRaw(t, "main", chat, "hello", incognitoRaw)
		f.waitForEnd(t)
		f.sendRaw(t, "main", chat, text, normalRaw)
		f.waitForEnd(t)
		if !<-probe.incognito {
			t.Errorf("%s: the sub-agent of a message without the mark does not know it", chat)
		}
		// Messages that were written during an answer start a turn of their own.
		_, err := f.al.continueWithSteeringMessages(context.Background(), f.al.registry.GetDefaultAgent(),
			f.incognitoKeys(chat)[0], "pico", "pico:"+chat, nil, []providers.Message{{Role: "user", Content: text}})
		if err != nil {
			t.Fatal(err)
		}
		if !<-probe.incognito {
			t.Errorf("%s: the sub-agent of a queued message does not know it", chat)
		}
	}
	f.send(t, "main", "plain", text)
	f.waitForEnd(t)
	if <-probe.incognito {
		t.Error("an ordinary chat counts as incognito")
	}
}

func TestQuestionSaysThatItsChatIsIncognito(t *testing.T) {
	f := newGateTest(t)
	for chat, want := range map[string]bool{"chat": false, oldGhost: true, newGhost: true} {
		raw := incognitoRaw
		if !want {
			raw = nil
		}
		f.sendRaw(t, "main", chat, readsPage, raw)
		f.waitForEnd(t)
		f.sendRaw(t, "main", chat, `call: subagent {"task":"go\ncall: change {}"}`, raw)
		question := f.question(t)
		var fields map[string]any
		data, _ := json.Marshal(question)
		_ = json.Unmarshal(data, &fields)
		if got, _ := fields["incognito"].(bool); got != want {
			t.Errorf("%s: %s", chat, data)
		}
		f.answer(t, question.ID, permission.Deny)
		f.waitForEnd(t)
	}
}

// Closing by mistake with the ID of an ordinary chat must not make it incognito.
func TestOrdinaryChatStaysOrdinary(t *testing.T) {
	f := newForgetTest(t)
	f.send(t, "", "normal", "hello")
	f.waitIdle(t, 1)
	if _, err := f.al.CloseIncognitoChat(context.Background(), "pico", "pico:normal", false); err != nil {
		t.Fatal(err)
	}
	f.sendRaw(t, "", "normal", "again", normalRaw)
	f.waitIdle(t, 2)
	if len(f.chat("normal")) != 1 {
		t.Error("the chat is not saved")
	}
}
