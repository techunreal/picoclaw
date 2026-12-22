package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type turnStateChannel struct {
	fakeChannel
	events chan string
}

func (c *turnStateChannel) TurnStarted(chatID string) { c.events <- "start " + chatID }
func (c *turnStateChannel) TurnEnded(chatID string)   { c.events <- "end " + chatID }
func (c *turnStateChannel) RejectTurnInProgress(chatID, requestID string) {
	c.events <- "reject " + chatID + " " + requestID
}

type turnStateChannelManager struct {
	recordingChannelManager
	channel *turnStateChannel
}

func (m *turnStateChannelManager) GetChannel(string) (channels.Channel, bool) {
	return m.channel, true
}

// scriptedProvider blocks its first call until release is closed or the turn is
// canceled, then runs result.
type scriptedProvider struct {
	mu      sync.Mutex
	prompts []string
	started chan struct{}
	release chan struct{}
	result  func() (*providers.LLMResponse, error)
}

func (p *scriptedProvider) Chat(
	ctx context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.mu.Lock()
	p.prompts = append(p.prompts, messages[len(messages)-1].Content)
	first := len(p.prompts) == 1
	p.mu.Unlock()
	if first {
		close(p.started)
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return p.result()
}

func (p *scriptedProvider) GetDefaultModel() string { return "scripted-model" }

func startTurnStateLoop(
	t *testing.T, result func() (*providers.LLMResponse, error),
) (*scriptedProvider, *turnStateChannel, *AgentLoop, func(id, content string, raw map[string]string)) {
	t.Helper()
	cfg := &config.Config{Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
		Workspace: t.TempDir(), ModelName: "test-model", MaxTokens: 4096, MaxToolIterations: 10,
	}}}
	msgBus := bus.NewMessageBus()
	provider := &scriptedProvider{started: make(chan struct{}), release: make(chan struct{}), result: result}
	al := NewAgentLoop(cfg, msgBus, provider)
	channel := &turnStateChannel{events: make(chan string, 16)}
	al.channelManager = &turnStateChannelManager{channel: channel}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- al.Run(ctx) }()
	go func() {
		for {
			select {
			case <-msgBus.OutboundChan():
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop")
		}
	})
	publish := func(id, content string, raw map[string]string) {
		t.Helper()
		if err := msgBus.PublishInbound(context.Background(), bus.InboundMessage{
			Context: bus.InboundContext{
				Channel: "pico", ChatID: "pico:s1", ChatType: "direct", SenderID: "u1", MessageID: id, Raw: raw,
			},
			Content: content,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return provider, channel, al, publish
}

func expectTurnEvent(t *testing.T, channel *turnStateChannel, want string) {
	t.Helper()
	select {
	case got := <-channel.events:
		if got != want {
			t.Fatalf("event = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %q", want)
	}
}

func answer() (*providers.LLMResponse, error) {
	return &providers.LLMResponse{Content: "ok", FinishReason: "stop"}, nil
}

func TestRun_RewindDuringActiveTurnIsRejected(t *testing.T) {
	for _, flag := range []string{"regenerate", "edit_last"} {
		t.Run(flag, func(t *testing.T) {
			provider, channel, _, publish := startTurnStateLoop(t, answer)
			publish("m1", "question", nil)
			expectTurnEvent(t, channel, "start pico:s1")
			<-provider.started

			publish("m2", "must not run", map[string]string{flag: "true"})
			expectTurnEvent(t, channel, "reject pico:s1 m2")
			close(provider.release)
			expectTurnEvent(t, channel, "end pico:s1")

			provider.mu.Lock()
			defer provider.mu.Unlock()
			if len(provider.prompts) != 1 {
				t.Fatalf("rejected request reached the model: %q", provider.prompts)
			}
		})
	}
}

func TestRun_TurnEndIsReportedForEveryOutcome(t *testing.T) {
	t.Run("answer", func(t *testing.T) {
		provider, channel, _, publish := startTurnStateLoop(t, answer)
		publish("m1", "question", nil)
		expectTurnEvent(t, channel, "start pico:s1")
		close(provider.release)
		expectTurnEvent(t, channel, "end pico:s1")
	})
	t.Run("provider error", func(t *testing.T) {
		provider, channel, _, publish := startTurnStateLoop(t, func() (*providers.LLMResponse, error) {
			return nil, errors.New("invalid request")
		})
		publish("m1", "question", nil)
		expectTurnEvent(t, channel, "start pico:s1")
		close(provider.release)
		expectTurnEvent(t, channel, "end pico:s1")
	})
	t.Run("panic", func(t *testing.T) {
		provider, channel, _, publish := startTurnStateLoop(t, func() (*providers.LLMResponse, error) {
			panic("test panic")
		})
		publish("m1", "question", nil)
		expectTurnEvent(t, channel, "start pico:s1")
		close(provider.release)
		expectTurnEvent(t, channel, "end pico:s1")
	})
	t.Run("stop", func(t *testing.T) {
		provider, channel, _, publish := startTurnStateLoop(t, answer)
		publish("m1", "question", nil)
		expectTurnEvent(t, channel, "start pico:s1")
		<-provider.started
		publish("m2", "/stop", nil)
		expectTurnEvent(t, channel, "end pico:s1")
	})
}
