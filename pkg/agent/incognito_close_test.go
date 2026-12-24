//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/session"
)

var incognitoRaw = map[string]string{"incognito": "true"}

// ghostHistory joins what every agent still holds of incognito chats.
func (f *forgetTest) ghostHistory() string {
	var all []string
	f.al.incognitoChats.Range(func(_, value any) bool {
		for _, key := range value.(*incognitoChat).sessionKeys() {
			for _, id := range f.al.GetRegistry().ListAgentIDs() {
				if agent, ok := f.al.GetRegistry().GetAgent(id); ok {
					all = append(all, sessionTexts(agent.Sessions.GetHistory(key)))
				}
			}
		}
		return true
	})
	return strings.Join(all, "")
}

func (f *forgetTest) closeGhost(t *testing.T, stopWork bool) bool {
	t.Helper()
	closed, err := f.al.CloseIncognitoChat(context.Background(), "pico", "pico:ghost", stopWork)
	if err != nil {
		t.Fatal(err)
	}
	return closed
}

func TestClosingAnIdleIncognitoChatDropsItsMessages(t *testing.T) {
	f := newForgetTest(t)
	f.sendRaw(t, "", "ghost", secretQuestion, incognitoRaw)
	f.sendRaw(t, "research", "ghost", secretQuestion, incognitoRaw)
	f.waitIdle(t, 2)
	if strings.Count(f.ghostHistory(), secretQuestion) != 2 {
		t.Fatalf("history = %q, want the question at both agents", f.ghostHistory())
	}
	if !f.closeGhost(t, false) {
		t.Fatal("a chat without work was not closed")
	}
	if left := f.ghostHistory(); left != "" {
		t.Errorf("still in memory: %q", left)
	}
	// A message that was still on its way starts nothing.
	f.sendRaw(t, "", "ghost", "late", incognitoRaw)
	time.Sleep(200 * time.Millisecond)
	if got := f.provider.requestCount(); got != 2 {
		t.Errorf("the model got %d requests, want 2", got)
	}
	f.expectNoSecrets(t)
}

func TestClosingAnIncognitoChatAsksWhileATurnRuns(t *testing.T) {
	f := newForgetTest(t)
	f.sendRaw(t, "", "ghost", "slow "+secretQuestion, incognitoRaw)
	<-f.provider.started

	if f.closeGhost(t, false) {
		t.Fatal("a chat with a running turn was closed without asking")
	}
	// The user stayed: nothing was stopped.
	close(f.provider.release)
	f.waitIdle(t, 1)
	if !strings.Contains(f.ghostHistory(), secretAnswer) {
		t.Errorf("the answer is missing after the user stayed: %q", f.ghostHistory())
	}
	f.sendRaw(t, "", "ghost", "next", incognitoRaw)
	f.waitIdle(t, 2)
	if !f.closeGhost(t, true) || f.ghostHistory() != "" {
		t.Errorf("not closed: %q", f.ghostHistory())
	}
}

func TestClosingAnIncognitoChatStopsItsTurn(t *testing.T) {
	f := newForgetTest(t)
	f.sendRaw(t, "", "ghost", "slow "+secretQuestion, incognitoRaw)
	<-f.provider.started
	if !f.closeGhost(t, true) {
		t.Fatal("not closed")
	}
	f.waitIdle(t, 1)
	time.Sleep(100 * time.Millisecond)
	if left := f.ghostHistory(); left != "" {
		t.Errorf("still in memory: %q", left)
	}
	f.expectNoSecrets(t)
}

func TestClosingAnIncognitoChatStopsItsSubagents(t *testing.T) {
	f := newForgetTest(t)
	f.sendRaw(t, "", "ghost", "hello", incognitoRaw)
	f.waitIdle(t, 1)
	var key string
	f.al.incognitoChats.Range(func(_, value any) bool {
		key = value.(*incognitoChat).sessionKeys()[0]
		return false
	})
	if store := f.al.GetRegistry().GetDefaultAgent().Sessions.(session.EphemeralSessionStore); !store.IsSessionEphemeral(key) {
		t.Fatal("the session is not incognito")
	}

	// The turn is over, but its sub-agent still works.
	parent := newTurnState(f.al.GetRegistry().GetDefaultAgent(), processOptions{
		Dispatch: DispatchRequest{SessionKey: key},
	}, turnEventScope{turnID: "parent"})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = spawnSubTurn(context.Background(), f.al, parent, SubTurnConfig{
			Model: "test-model", SystemPrompt: "slow " + secretQuestion, Async: true, Critical: true,
		})
	}()
	<-f.provider.started
	if len(f.al.ListSubagentRuns()) != 1 {
		t.Fatal("the sub-agent is not listed")
	}
	if f.closeGhost(t, false) {
		t.Fatal("closed without asking although a sub-agent works")
	}
	if !f.closeGhost(t, true) {
		t.Fatal("not closed")
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("the sub-agent is still running")
	}
	if runs := f.al.ListSubagentRuns(); len(runs) != 0 {
		t.Errorf("the sub-agent list still shows %+v", runs)
	}
}

func TestIncognitoChatStaysWhenItsTurnDoesNotStop(t *testing.T) {
	f := newForgetTest(t)
	f.provider.stubborn = true
	release := sync.OnceFunc(func() { close(f.provider.release) })
	defer release()
	f.sendRaw(t, "", "ghost", "slow "+secretQuestion, incognitoRaw)
	<-f.provider.started
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	closed, err := f.al.CloseIncognitoChat(ctx, "pico", "pico:ghost", true)
	if closed || !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("closed = %v, error = %v, want ErrSessionBusy", closed, err)
	}
	release()
	f.waitIdle(t, 1)
	f.provider.stubborn = false
	f.sendRaw(t, "", "ghost", "next", incognitoRaw)
	f.waitIdle(t, 2)
}

func TestClosingDoesNotTouchNormalChats(t *testing.T) {
	f := newForgetTest(t)
	f.send(t, "", "ghost", "hello")
	f.waitIdle(t, 1)
	if !f.closeGhost(t, true) {
		t.Fatal("not closed")
	}
	if len(f.chat("ghost")) != 1 {
		t.Error("the stored chat is gone")
	}
	f.send(t, "", "ghost", "next")
	f.waitIdle(t, 2)
}
