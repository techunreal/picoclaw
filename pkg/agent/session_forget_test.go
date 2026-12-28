//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// blockingProvider answers at once, except for prompts with "slow": they wait until
// release is closed. A provider that is not stubborn also ends when it is canceled.
type blockingProvider struct {
	mu       sync.Mutex
	requests [][]providers.Message
	started  chan string
	release  chan struct{}
	stubborn bool
	toolCall *providers.ToolCall // returned by the next call
}

func (p *blockingProvider) Chat(
	ctx context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.mu.Lock()
	messages = unsentAll(messages)
	p.requests = append(p.requests, messages)
	call := p.toolCall
	p.toolCall = nil
	p.mu.Unlock()
	if call != nil {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{*call}}, nil
	}
	last := messages[len(messages)-1].Content
	if last == "use helper" {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{ID: "h1", Name: "helper"}}}, nil
	}
	if strings.Contains(last, "slow") {
		p.started <- last
		canceled := ctx.Done()
		if p.stubborn {
			canceled = nil
		}
		select {
		case <-p.release:
		case <-canceled:
			return nil, ctx.Err()
		}
	}
	return &providers.LLMResponse{Content: secretAnswer, FinishReason: "stop"}, nil
}

func (p *blockingProvider) GetDefaultModel() string { return "blocking-model" }

func (p *blockingProvider) requestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

type forgetTest struct {
	al       *AgentLoop
	provider *blockingProvider
	home     string
	replies  chan string // chat IDs of the answers to barrier messages
	said     *saidLog
}

// saidLog keeps what was sent to the chats.
type saidLog struct {
	mu   sync.Mutex
	msgs []bus.OutboundMessage
}

func (l *saidLog) add(msg bus.OutboundMessage) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.msgs = append(l.msgs, msg)
}

// in returns the texts that a chat got, one per line.
func (l *saidLog) in(chat string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var texts []string
	for _, msg := range l.msgs {
		if msg.ChatID == "pico:"+chat {
			texts = append(texts, msg.Content)
		}
	}
	return strings.Join(texts, "\n")
}

func newForgetTest(t *testing.T) *forgetTest {
	t.Helper()
	return newForgetTestIn(t, t.TempDir())
}

func newForgetTestIn(t *testing.T, home string) *forgetTest {
	t.Helper()
	cfg := &config.Config{Session: config.SessionConfig{Dimensions: []string{"chat"}}, Agents: config.AgentsConfig{
		Defaults: config.AgentDefaults{
			Workspace: filepath.Join(home, "workspace"), ModelName: "test-model", MaxTokens: 4096,
			MaxToolIterations: 10, MaxParallelTurns: 4, ContextManager: "seahorse",
		},
		List: []config.AgentConfig{{ID: "main", Default: true, Subagents: &config.SubagentsConfig{AllowAgents: []string{"*"}}}, {ID: "research"}},
	}}
	provider := &blockingProvider{started: make(chan string, 8), release: make(chan struct{})}
	f := startForgetTest(t, home, cfg, provider)
	f.provider = provider
	return f
}

func startForgetTest(t *testing.T, home string, cfg *config.Config, provider providers.LLMProvider) *forgetTest {
	t.Helper()
	msgBus := bus.NewMessageBus()
	al := NewAgentLoop(cfg, msgBus, provider)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	replies := make(chan string, 64)
	said := &saidLog{}
	go func() { defer close(done); _ = al.Run(ctx) }()
	go func() {
		for {
			select {
			case msg := <-msgBus.OutboundChan():
				said.add(msg)
				if strings.HasPrefix(msg.ChatID, "pico:barrier") {
					replies <- msg.ChatID
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done; al.Close() })
	return &forgetTest{al: al, home: home, replies: replies, said: said}
}

func (f *forgetTest) send(t *testing.T, agentID, chat, text string) {
	t.Helper()
	if err := f.al.bus.PublishInbound(context.Background(), bus.InboundMessage{
		Context: bus.InboundContext{
			Channel: "pico", ChatID: "pico:" + chat, ChatType: "direct", SenderID: "pico:" + chat, AgentID: agentID,
		},
		Content: text,
	}); err != nil {
		t.Fatal(err)
	}
}

// barrier waits until the agent loop has taken every message that was sent before. It uses
// a command, which calls no model and stores nothing.
func (f *forgetTest) barrier(t *testing.T) {
	t.Helper()
	chat := fmt.Sprintf("barrier-%d", time.Now().UnixNano())
	f.sendRaw(t, "main", chat, "/help", map[string]string{"incognito": "true"})
	for timeout := time.After(testPatience); ; {
		select {
		case got := <-f.replies:
			if got == "pico:"+chat {
				return
			}
		case <-timeout:
			t.Fatal("the agent loop does not answer")
		}
	}
}

func (f *forgetTest) dirs() []string {
	return []string{
		filepath.Join(f.home, "workspace", "sessions"), filepath.Join(f.home, "agents", "research", "sessions"),
	}
}

func (f *forgetTest) chat(chat string) []sessionpurge.Session {
	var found []sessionpurge.Session
	for _, s := range sessionpurge.List(f.dirs()).Sessions {
		if strings.Contains(string(s.Meta.Scope), "pico:"+chat+`"`) {
			found = append(found, s)
		}
	}
	return found
}

// testPatience is the limit for things that have to happen. It is only reached when they do
// not: a busy computer can need several seconds for a single command.
const testPatience = time.Minute

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(testPatience); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

// settle waits until the answers are also sent. A turn ends a moment before that, and what a
// test changes in between would be read at the same time.
func (f *forgetTest) settle(t *testing.T) {
	t.Helper()
	places := f.al.workerSem
	timeout := time.After(testPatience)
	for range cap(places) {
		select {
		case places <- struct{}{}:
			defer func() { <-places }()
		case <-timeout:
			t.Fatal("an answer is still being sent")
		}
	}
}

func (f *forgetTest) waitIdle(t *testing.T, messages int) {
	t.Helper()
	defer f.settle(t)
	waitUntil(t, "the turns did not end", func() bool {
		if f.provider.requestCount() < messages {
			return false
		}
		idle := true
		f.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
		return idle
	})
}

func (f *forgetTest) deleteChat(t *testing.T, chat string) error {
	t.Helper()
	doomed := f.chat(chat)
	if len(doomed) == 0 {
		t.Fatalf("chat %s is not stored", chat)
	}
	var keys []string
	for _, s := range doomed {
		keys = append(keys, s.Meta.Key)
	}
	if err := f.al.ForgetSessions(context.Background(), keys); err != nil {
		return err
	}
	_, err := sessionpurge.Delete(context.Background(), f.dirs(), doomed)
	return err
}

func (f *forgetTest) expectNoSecrets(t *testing.T) {
	t.Helper()
	if found := filesContainingSecrets(t, f.home); len(found) > 0 {
		t.Errorf("deleted text is on disk:\n%s", strings.Join(found, "\n"))
	}
}

func TestDeletedChatIsNotWrittenAgainByItsTurn(t *testing.T) {
	f := newForgetTest(t)
	f.send(t, "", "kept", "hello")
	f.send(t, "", "gone", secretQuestion)
	f.waitIdle(t, 2)
	f.send(t, "", "gone", "slow "+secretQuestion)
	<-f.provider.started

	if err := f.deleteChat(t, "gone"); err != nil {
		t.Fatal(err)
	}
	close(f.provider.release)
	f.waitIdle(t, 3)
	f.barrier(t)
	if left := f.chat("gone"); len(left) > 0 {
		t.Errorf("the deleted chat is back: %v", left[0].Files)
	}
	// The other chat got the same answer from the model and has to keep it.
	kept := f.chat("kept")
	if len(kept) != 1 {
		t.Fatalf("the other chat has %d sessions, want 1", len(kept))
	}
	if _, err := sessionpurge.Delete(context.Background(), f.dirs(), kept); err != nil {
		t.Fatal(err)
	}
	f.expectNoSecrets(t)

	// Whoever writes to the chat again starts it from the beginning.
	before := f.provider.requestCount()
	f.send(t, "", "gone", "again")
	f.waitIdle(t, before+1)
	if len(f.chat("gone")) != 1 {
		t.Error("a new message did not start the chat again")
	}
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	for _, msg := range f.provider.requests[len(f.provider.requests)-1] {
		if strings.Contains(msg.Content, secretQuestion) {
			t.Errorf("the model still sees deleted text: %q", msg.Content)
		}
	}
}

func TestDeletingAChatStopsItsBackgroundWork(t *testing.T) {
	f := newForgetTest(t)
	f.send(t, "", "gone", secretQuestion)
	f.waitIdle(t, 1)

	// The sub-agent of a turn that is over.
	parent := newTurnState(f.al.GetRegistry().GetDefaultAgent(), processOptions{
		Dispatch: DispatchRequest{SessionKey: f.chat("gone")[0].Meta.Key},
	}, turnEventScope{turnID: "parent"})
	finished := make(chan *tools.ToolResult, 1)
	go func() {
		result, _ := spawnSubTurn(context.Background(), f.al, parent, SubTurnConfig{
			Model: "test-model", SystemPrompt: "slow " + secretQuestion, Async: true, Critical: true,
		})
		finished <- result
	}()
	<-f.provider.started
	if err := f.deleteChat(t, "gone"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(testPatience):
		t.Error("the background sub-agent of the deleted chat is still running")
	}
	f.expectNoSecrets(t)
}

func TestNothingIsDeletedWhileATurnDoesNotStop(t *testing.T) {
	f := newForgetTest(t)
	f.provider.stubborn = true
	release := sync.OnceFunc(func() { close(f.provider.release) })
	defer release()
	f.send(t, "", "busy", secretQuestion)
	f.waitIdle(t, 1)
	f.send(t, "", "busy", "slow "+secretQuestion)
	<-f.provider.started

	key := f.chat("busy")[0].Meta.Key
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := f.al.ForgetSessions(ctx, []string{key}); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("error = %v, want ErrSessionBusy", err)
	}
	if f.al.isSessionForgotten(key) {
		t.Error("the chat stays blocked although it was not deleted")
	}
	release()
	f.waitIdle(t, 2)
}
