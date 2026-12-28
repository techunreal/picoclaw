//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// sendAs sends a message from another channel than the web chat, which shows less as text.
func (c *compactionTest) sendAs(t *testing.T, channel, chat, text string) {
	t.Helper()
	if err := c.al.bus.PublishInbound(context.Background(), bus.InboundMessage{
		Context: bus.InboundContext{Channel: channel, ChatID: "pico:" + chat, ChatType: "direct", SenderID: "someone"},
		Content: text,
	}); err != nil {
		t.Fatal(err)
	}
}

func (c *compactionTest) waitSaid(t *testing.T, chat, text string) {
	t.Helper()
	waitUntil(t, "nobody said "+text, func() bool { return strings.Contains(c.said.in(chat), text) })
}

func (c *compactionTest) summaryOf(t *testing.T, chat string) string {
	t.Helper()
	resp, err := c.al.contextManager.Assemble(t.Context(), &AssembleRequest{SessionKey: c.key(t, chat)})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Summary
}

func TestCompactCommand(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 5, nil)
	asked := len(c.requestsAfter(0))

	c.sendRaw(t, "", "chat", "/compact keep the API decisions", nil)
	waitUntil(t, "nothing was summarized", func() bool { return len(c.summaries()) == 1 })
	c.waitQuiet(t, asked)
	c.barrier(t)
	if got := len(c.requestsAfter(0)); got != asked {
		t.Error("the command went to the model as a message")
	}
	if !strings.Contains(c.summaries()[0].all, "keep the API decisions") {
		t.Error("the focus is not in the request")
	}
	if c.summaryOf(t, "chat") == "" || strings.Contains(c.stored(t, "chat"), "/compact") {
		t.Error("no summary was stored, or the command is in the chat")
	}

	c.say(t, "chat", nil, "go on")
	if seen := c.last(t); !strings.Contains(seen.system, "SUMMARY1") || strings.Contains(seen.all, "topic0 ") {
		t.Error("the next message does not use the summary")
	}
}

func TestCompactCommandSaysWhatHappened(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.sendAs(t, "telegram", "chat", "/compact")
	c.waitSaid(t, "chat", "nothing to summarize")
	c.expectSummaries(t, "in an empty chat", 0)

	talk := func(turns int) {
		for range turns {
			asked := len(c.requestsAfter(0))
			c.sendAs(t, "telegram", "chat", long("topic", 500))
			c.waitQuiet(t, asked+1)
		}
	}
	talk(5)
	c.sendAs(t, "telegram", "chat", "/compact")
	c.waitSaid(t, "chat", "Older messages were summarized")

	c.model.mu.Lock()
	c.model.summarize = func(context.Context, stepRequest) (*providers.LLMResponse, error) {
		return &providers.LLMResponse{FinishReason: "stop"}, nil
	}
	c.model.mu.Unlock()
	talk(3)
	c.sendAs(t, "telegram", "chat", "/compact")
	c.waitSaid(t, "chat", "could not be summarized")
}

func TestCompactCommandWaitsForTheAnswer(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 5, nil)
	c.sendAs(t, "pico", "chat", "hold")
	<-c.model.started
	c.sendRaw(t, "", "chat", "/compact the plan", nil)
	c.barrier(t)
	c.expectSummaries(t, "while the answer is written", 0)

	close(c.model.release)
	waitUntil(t, "nothing was summarized after the answer", func() bool { return len(c.summaries()) == 1 })
	c.waitQuiet(t, 6)
	if all := c.summaries()[0].all; !strings.Contains(all, "the plan") {
		t.Error("the focus is gone")
	}
	for _, request := range c.requestsAfter(0) {
		if strings.Contains(request.all, "/compact") {
			t.Error("the model read the command")
		}
	}
	if c.summaryOf(t, "chat") == "" {
		t.Error("no summary was stored")
	}
}

func TestStopCancelsTheWaitingCompact(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 5, nil)
	c.sendRaw(t, "", "chat", "hold", nil)
	<-c.model.started
	c.sendRaw(t, "", "chat", "/compact", nil)
	c.sendRaw(t, "", "chat", "/stop", nil)
	c.waitQuiet(t, 6)
	c.say(t, "chat", nil, "hello")
	c.barrier(t)
	c.waitQuiet(t, 7)
	c.expectSummaries(t, "after the stop", 0)
}

func TestStopEndsTheCompactCommand(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 5, nil)
	before := c.stored(t, "chat")
	started := make(chan struct{}, 1)
	c.model.summarize = func(ctx context.Context, _ stepRequest) (*providers.LLMResponse, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c.sendRaw(t, "", "chat", "/compact", nil)
	<-started
	c.sendRaw(t, "", "chat", "/stop", nil)
	c.waitSaid(t, "chat", "Stopped")
	c.waitQuiet(t, 5)
	c.expectSummaries(t, "after the stop", 1)
	if c.summaryOf(t, "chat") != "" || c.stored(t, "chat") != before {
		t.Error("the stop changed the chat")
	}
	c.say(t, "chat", nil, "hello")
	if !strings.Contains(c.last(t).all, "topic0 ") {
		t.Error("the model does not read the whole chat any more")
	}
}

func TestMessageDuringTheCompactCommandIsAnswered(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	c.fill(t, "chat", "topic", 5, nil)
	started, release := make(chan struct{}, 1), make(chan struct{})
	c.model.summarize = func(context.Context, stepRequest) (*providers.LLMResponse, error) {
		started <- struct{}{}
		<-release
		return &providers.LLMResponse{Content: "## Next step\nSUMMARY", FinishReason: "stop"}, nil
	}
	c.sendRaw(t, "", "chat", "/compact", nil)
	<-started
	c.sendRaw(t, "", "chat", "and now this", nil)
	c.barrier(t)
	close(release)
	c.waitQuiet(t, 6)
	if seen := c.last(t); seen.task != "and now this" || !strings.Contains(seen.system, "SUMMARY") {
		t.Errorf("the message was not answered with the summary: %q", seen.task)
	}
}

// The meter shows the size of the prompt, by the same count that starts a summary.
func TestMeterCountsWhatTheModelReads(t *testing.T) {
	for _, manager := range []string{"seahorse", "legacy"} {
		t.Run(manager, func(t *testing.T) {
			c := newCompactionTest(t, 100_000)
			if manager == "legacy" {
				database := c.al.contextManager
				c.al.contextManager = &legacyContextManager{al: c.al}
				t.Cleanup(func() { _ = database.(*seahorseContextManager).Close() })
			}
			c.fill(t, "chat", "topic", 6, nil)
			check := func(when string) int {
				t.Helper()
				key, room := c.key(t, "chat"), c.agent.contextRoom()
				usage := c.al.contextUsage(c.agent, key)
				resp, err := c.al.contextManager.Assemble(t.Context(), &AssembleRequest{SessionKey: key})
				if err != nil {
					t.Fatal(err)
				}
				opts := processOptions{Dispatch: DispatchRequest{SessionKey: key}}
				normalizeProcessOptionsInPlace(&opts)
				ts := newTurnState(c.agent, opts, c.al.newTurnEventScope(c.agent.ID, key, nil))
				want := c.agent.promptTokens(NewPipeline(c.al).buildMessages(ts, resp.History, resp.Summary,
					len(resp.History)), c.agent.Tools.ToProviderDefs())
				if diff := usage.UsedTokens - want; diff < -want/50 || diff > want/50 {
					t.Errorf("%s: the meter says %d, the prompt has %d", when, usage.UsedTokens, want)
				}
				if usage.SummarizeAtTokens != room.limit || usage.CompressAtTokens != room.usable {
					t.Errorf("%s: summarize at %d of %d, want %d of %d", when,
						usage.SummarizeAtTokens, usage.CompressAtTokens, room.limit, room.usable)
				}
				if usage.UsedPercent != usage.UsedTokens*100/room.usable {
					t.Errorf("%s: %d percent", when, usage.UsedPercent)
				}
				return usage.UsedTokens
			}
			before := check("before")
			if _, _, err := c.compact(t, "chat", ""); err != nil {
				t.Fatal(err)
			}
			if after := check("after"); after > before-1500 {
				t.Errorf("the meter went from %d to %d", before, after)
			}
		})
	}
}
