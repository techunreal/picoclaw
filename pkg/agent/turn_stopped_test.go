//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// stopStep is one model call: it streams chunks and then either answers or hangs
// until the turn is canceled.
type stopStep struct {
	chunks   []providers.StreamChunk
	response *providers.LLMResponse
}

type stopProvider struct {
	mu       sync.Mutex
	steps    []stopStep
	requests [][]providers.Message
	hanging  chan struct{}
}

func (p *stopProvider) next(messages []providers.Message) stopStep {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, append([]providers.Message(nil), messages...))
	step := p.steps[0]
	p.steps = p.steps[1:]
	return step
}

func (p *stopProvider) ChatStreamEvents(
	ctx context.Context, messages []providers.Message, _ []providers.ToolDefinition,
	_ string, _ map[string]any, onChunk func(providers.StreamChunk),
) (*providers.LLMResponse, error) {
	step := p.next(messages)
	for _, chunk := range step.chunks {
		onChunk(chunk)
	}
	if step.response != nil {
		return step.response, nil
	}
	p.hanging <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *stopProvider) ChatStream(
	ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition,
	model string, opts map[string]any, onChunk func(string),
) (*providers.LLMResponse, error) {
	return p.ChatStreamEvents(ctx, messages, tools, model, opts, func(chunk providers.StreamChunk) {
		onChunk(chunk.Content)
	})
}

func (p *stopProvider) Chat(
	ctx context.Context, messages []providers.Message, tools []providers.ToolDefinition,
	model string, opts map[string]any,
) (*providers.LLMResponse, error) {
	return p.ChatStreamEvents(ctx, messages, tools, model, opts, func(providers.StreamChunk) {})
}

func (p *stopProvider) GetDefaultModel() string { return "stop-model" }

type stoppableRecordingStreamer struct {
	recordingStreamer
	stopped []string
}

func (s *stoppableRecordingStreamer) FinalizeStopped(_ context.Context, content string) error {
	s.stopped = append(s.stopped, content)
	return nil
}

type stopStreamDelegate struct {
	mu         sync.Mutex
	streamers  []*stoppableRecordingStreamer
	sessionKey string
}

func (d *stopStreamDelegate) GetStreamer(_ context.Context, _, _, sessionKey string) (bus.Streamer, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	streamer := &stoppableRecordingStreamer{}
	d.streamers = append(d.streamers, streamer)
	d.sessionKey = sessionKey
	return streamer, true
}

type stopLoop struct {
	t        *testing.T
	al       *AgentLoop
	provider *stopProvider
	delegate *stopStreamDelegate
	dir      string
	toolBusy chan struct{}

	mu       sync.Mutex
	outbound []bus.OutboundMessage
}

func newStopLoop(t *testing.T, steps ...stopStep) *stopLoop {
	t.Helper()
	cfg := newConfiguredStreamingTestConfig(t, true, true, nil)
	cfg.Agents.Defaults.ContextManager = "seahorse"
	l := &stopLoop{
		t:        t,
		provider: &stopProvider{steps: steps, hanging: make(chan struct{}, 4)},
		delegate: &stopStreamDelegate{},
		dir:      cfg.Agents.Defaults.Workspace,
		toolBusy: make(chan struct{}),
	}
	msgBus := bus.NewMessageBus()
	msgBus.SetStreamDelegate(l.delegate)
	l.al = NewAgentLoop(cfg, msgBus, l.provider)
	l.al.RegisterTool(&toolLimitTestTool{})
	l.al.RegisterTool(&interruptibleTool{name: "slow_tool", started: l.toolBusy})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = l.al.Run(ctx) }()
	go func() {
		for {
			select {
			case msg := <-msgBus.OutboundChan():
				l.mu.Lock()
				l.outbound = append(l.outbound, msg)
				l.mu.Unlock()
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		l.al.Close()
	})
	return l
}

func (l *stopLoop) send(content string, raw map[string]string) {
	l.t.Helper()
	if err := l.al.bus.PublishInbound(context.Background(), bus.InboundMessage{
		Context: bus.InboundContext{
			Channel: "pico", ChatID: "pico:s1", ChatType: "direct", SenderID: "u1", Raw: raw,
		},
		Content: content,
	}); err != nil {
		l.t.Fatal(err)
	}
}

func (l *stopLoop) wait(what string, signal <-chan struct{}) {
	l.t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		l.t.Fatalf("timeout waiting for %s", what)
	}
}

func (l *stopLoop) waitIdle() {
	l.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		busy := false
		l.al.activeTurnStates.Range(func(_, _ any) bool { busy = true; return false })
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			l.t.Fatal("timeout waiting for the turn to end")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (l *stopLoop) stop(raw map[string]string) {
	l.t.Helper()
	l.send("/stop", raw)
	l.waitIdle()
}

// describeHistory renders messages as "role:content", with calls, results and the
// stopped flag, and leaves out timestamps and model names.
func describeHistory(t *testing.T, history []providers.Message) string {
	t.Helper()
	lines := make([]string, 0, len(history))
	for _, msg := range history {
		raw, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		line := msg.Role + ":" + msg.Content
		if msg.ReasoningContent != "" {
			line += " reasoning=" + msg.ReasoningContent
		}
		for _, call := range msg.ToolCalls {
			line += " call=" + call.ID
		}
		if msg.ToolCallID != "" {
			line = "tool:" + msg.ToolCallID
		}
		if strings.Contains(string(raw), `"stopped":true`) {
			line += " [stopped]"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (l *stopLoop) history() string {
	l.t.Helper()
	return describeHistory(l.t, l.al.GetRegistry().GetDefaultAgent().Sessions.GetHistory(l.delegate.sessionKey))
}

// context returns what the context database would give to the next model call.
func (l *stopLoop) context() string {
	l.t.Helper()
	resp, err := l.al.contextManager.Assemble(context.Background(), &AssembleRequest{
		SessionKey: l.delegate.sessionKey, Budget: 100000, MaxTokens: 4096,
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return describeHistory(l.t, resp.History)
}

func expectText(t *testing.T, what, got string, want ...string) {
	t.Helper()
	if joined := strings.Join(want, "\n"); got != joined {
		t.Errorf("%s:\n%s\nwant:\n%s", what, got, joined)
	}
}

func answerStep(content string) stopStep {
	return stopStep{response: &providers.LLMResponse{Content: content, FinishReason: "stop"}}
}

func toolStep(content string, names ...string) stopStep {
	calls := make([]providers.ToolCall, 0, len(names))
	for i, name := range names {
		args := map[string]any{"value": secretArgument}
		if name == "slow_tool" {
			args = map[string]any{}
		}
		calls = append(calls, providers.ToolCall{
			ID: "call-" + string(rune('1'+i)), Type: "function", Name: name,
			Arguments: args,
		})
	}
	return stopStep{
		chunks:   []providers.StreamChunk{{Content: content}},
		response: &providers.LLMResponse{Content: content, ToolCalls: calls},
	}
}

func TestStop_KeepsStreamedAnswer(t *testing.T) {
	l := newStopLoop(t,
		answerStep("first answer"),
		stopStep{chunks: []providers.StreamChunk{
			{ReasoningContent: "think"}, {Content: "Half"}, {Content: "Half an answer"},
		}},
		answerStep("third answer"),
		answerStep("again"),
	)
	l.send("one", nil)
	time.Sleep(20 * time.Millisecond)
	l.waitIdle()
	l.send("two", nil)
	l.wait("the stream", l.provider.hanging)
	l.stop(nil)

	want := []string{
		"user:one", "assistant:first answer", "user:two",
		"assistant:Half an answer reasoning=think [stopped]",
	}
	expectText(t, "history", l.history(), want...)
	want[3] = strings.TrimSuffix(want[3], " [stopped]")
	expectText(t, "context", l.context(), want...)

	streamer := l.delegate.streamers[len(l.delegate.streamers)-1]
	if len(streamer.stopped) != 1 || streamer.stopped[0] != "Half an answer" || streamer.canceled != 0 {
		t.Errorf("streamer stopped=%q canceled=%d, want the shown answer marked as stopped",
			streamer.stopped, streamer.canceled)
	}
	l.mu.Lock()
	for _, msg := range l.outbound {
		if strings.Contains(msg.Content, "Task stopped") {
			t.Errorf("the stopped answer already carries the note, got a second one: %q", msg.Content)
		}
	}
	l.mu.Unlock()

	// The stopped answer is part of the chat, and regenerate replaces it.
	l.send("two", map[string]string{"regenerate": "true"})
	time.Sleep(20 * time.Millisecond)
	l.waitIdle()
	expectText(t, "history after regenerate", l.history(),
		"user:one", "assistant:first answer", "user:two", "assistant:third answer")
}

func TestStop_DropsUnfinishedToolCalls(t *testing.T) {
	t.Run("only the running call", func(t *testing.T) {
		l := newStopLoop(t, toolStep("Let me look.", "slow_tool"), answerStep("next"))
		l.send("one", nil)
		l.wait("the tool", l.toolBusy)
		l.stop(nil)
		expectText(t, "history", l.history(), "user:one", "assistant:Let me look. [stopped]")
		expectText(t, "context", l.context(), "user:one", "assistant:Let me look.")
	})
	t.Run("finished calls stay", func(t *testing.T) {
		l := newStopLoop(t, toolStep("Let me look.", "tool_limit_test_tool", "slow_tool"), answerStep("next"))
		l.send("one", nil)
		l.wait("the tool", l.toolBusy)
		l.stop(nil)
		expectText(t, "history", l.history(),
			"user:one", "assistant:Let me look. call=call-1", "tool:call-1", "assistant: [stopped]")

		// The next request must stay valid for strict providers.
		l.send("two", nil)
		time.Sleep(20 * time.Millisecond)
		l.waitIdle()
		request := l.provider.requests[len(l.provider.requests)-1]
		// The context database words the text of a tool call differently.
		got := describeHistory(t, request[1:])
		if len(request) != 5 || !strings.HasSuffix(got, " call=call-1\ntool:call-1\nuser:two") {
			t.Errorf("next request:\n%s", got)
		}
	})
	t.Run("a finished round before the stream", func(t *testing.T) {
		l := newStopLoop(t,
			toolStep("", "tool_limit_test_tool"),
			stopStep{chunks: []providers.StreamChunk{{Content: "I found"}}},
		)
		l.send("one", nil)
		l.wait("the stream", l.provider.hanging)
		l.stop(nil)
		expectText(t, "history", l.history(),
			"user:one", "assistant: call=call-1", "tool:call-1", "assistant:I found [stopped]")
	})
}

func TestStop_BeforeAnyText(t *testing.T) {
	for name, tc := range map[string]struct {
		chunks []providers.StreamChunk
		want   string
	}{
		"nothing":        {nil, "assistant: [stopped]"},
		"reasoning only": {[]providers.StreamChunk{{ReasoningContent: "think"}}, "assistant: reasoning=think [stopped]"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newStopLoop(t, stopStep{chunks: tc.chunks}, answerStep("next"))
			l.send("one", nil)
			l.wait("the model", l.provider.hanging)
			l.stop(nil)
			expectText(t, "history", l.history(), "user:one", tc.want)

			l.send("two", nil)
			time.Sleep(20 * time.Millisecond)
			l.waitIdle()
			request := l.provider.requests[len(l.provider.requests)-1]
			expectText(t, "next request", describeHistory(t, request[1:]), "user:one", "user:two")

			noted := false
			l.mu.Lock()
			defer l.mu.Unlock()
			for _, msg := range l.outbound {
				noted = noted || msg.Context.Raw["stopped"] == "true"
			}
			if !noted {
				t.Errorf("no stopped note reached the chat: %+v", l.outbound)
			}
		})
	}
}

func TestStop_IncognitoStaysOffDisk(t *testing.T) {
	incognito := map[string]string{"incognito": "true"}
	l := newStopLoop(t,
		toolStep(secretAnswer, "tool_limit_test_tool"),
		stopStep{chunks: []providers.StreamChunk{{ReasoningContent: secretAnswer}, {Content: secretAnswer + " half"}}},
	)
	l.send(secretQuestion, incognito)
	l.wait("the stream", l.provider.hanging)
	l.stop(incognito)
	expectText(t, "history in memory", l.history(),
		"user:"+secretQuestion, "assistant:"+secretAnswer+" call=call-1", "tool:call-1",
		"assistant:"+secretAnswer+" half reasoning="+secretAnswer+" [stopped]")
	if found := filesContainingSecrets(t, l.dir); len(found) > 0 {
		t.Errorf("incognito text on disk: %v", found)
	}
}
