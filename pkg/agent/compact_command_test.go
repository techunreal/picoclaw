//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/seahorse"
	"github.com/sipeed/picoclaw/pkg/session"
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

func TestShortTokens(t *testing.T) {
	for tokens, want := range map[int]string{999: "999", 1000: "1k", 6420: "6.4k", 5960: "6k", 9960: "10k", 43210: "43k"} {
		if got := shortTokens(tokens); got != want {
			t.Errorf("%d is %s, want %s", tokens, got, want)
		}
	}
}

// compactionPage is an open page of the Web UI. It writes down what it is told.
type compactionPage struct {
	fakeChannel
	mu    sync.Mutex
	log   []string
	done  []session.CompactionView
	usage *bus.ContextUsage
}

func (p *compactionPage) note(chatID, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = append(p.log, strings.TrimPrefix(chatID, "pico:")+" "+text)
}

func (p *compactionPage) told() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.log, ", ")
}

func (p *compactionPage) CompactionWaiting(chatID string, waiting bool) {
	p.note(chatID, fmt.Sprintf("waiting=%v", waiting))
}

func (p *compactionPage) CompactionRunning(chatID string, running bool) {
	p.note(chatID, fmt.Sprintf("running=%v", running))
}

func (p *compactionPage) Compacted(chatID string, summary session.CompactionView, usage *bus.ContextUsage) {
	p.note(chatID, "done")
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done, p.usage = append(p.done, summary), usage
}

func (p *compactionPage) CompactionNotice(chatID, text string) { p.note(chatID, text) }

func (p *compactionPage) ServerWait(chatID, reason string) { p.note(chatID, "wait="+reason) }

func (p *compactionPage) ContextUsageChanged(_ string, usage *bus.ContextUsage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.usage = usage
}

func (p *compactionPage) CompactionsForgotten(chatID string) { p.note(chatID, "forgotten") }

type compactionManager struct {
	recordingChannelManager
	page *compactionPage
}

func (m *compactionManager) GetChannel(name string) (channels.Channel, bool) {
	return m.page, name == "pico"
}

func (c *compactionTest) openPage() *compactionPage {
	page := &compactionPage{}
	c.al.channelManager = &compactionManager{page: page}
	return page
}

func TestPagesShowTheSummary(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	page := c.openPage()
	c.fill(t, "chat", "topic", 5, nil)
	c.sendRaw(t, "", "chat", "hold", nil)
	<-c.model.started
	c.sendRaw(t, "", "chat", "/compact", nil)
	waitUntil(t, "the page does not say that it waits", func() bool { return page.told() == "chat waiting=true" })
	close(c.model.release)
	want := "chat waiting=true, chat waiting=false, chat running=true, chat done, chat running=false"
	waitUntil(t, "want: "+want, func() bool { return page.told() == want })
	c.waitQuiet(t, 6)

	path := filepath.Join(c.home, "workspace", "sessions", seahorse.DatabaseFile)
	stored, err := seahorse.ReadCompactions(t.Context(), path, []string{c.key(t, "chat")})
	if err != nil || len(stored) != 1 || len(page.done) != 1 {
		t.Fatalf("%d stored, %d shown, %v", len(stored), len(page.done), err)
	}
	shown := page.done[0]
	if shown.ID != stored[0].ID || shown.Summary != stored[0].Content || shown.TokensBefore != stored[0].TokensBefore ||
		shown.TokensAfter != stored[0].TokensAfter || shown.TokensAfter >= shown.TokensBefore ||
		!shown.CreatedAt.Truncate(time.Millisecond).Equal(stored[0].CreatedAt) {
		t.Errorf("shown %+v, stored %+v", shown, stored[0])
	}
	if page.usage == nil || page.usage.UsedTokens > shown.TokensAfter*11/10 {
		t.Errorf("the meter says %+v after a summary to %d", page.usage, shown.TokensAfter)
	}
	if said := c.said.in("chat"); strings.Contains(said, "summarized") {
		t.Errorf("the chat also got a text: %s", said)
	}
}

// What only passes by with the answer is not seen.
func TestPagesKeepTheNoteAboutAMissingSummary(t *testing.T) {
	c := newCompactionTest(t, 12_000)
	page := c.openPage()
	c.model.summarize = func(context.Context, stepRequest) (*providers.LLMResponse, error) {
		return &providers.LLMResponse{FinishReason: "stop"}, nil
	}
	for i := 0; len(c.summaries()) == 0 && i < 60; i++ {
		c.say(t, "chat", nil, long(fmt.Sprintf("topic%d", i), 500))
	}
	if told := page.told(); strings.Count(told, "could not be summarized") != 1 {
		t.Errorf("the page was told %q", told)
	}
	if said := c.said.in("chat"); strings.Contains(said, "could not be summarized") {
		t.Error("the note is also sent as a message that disappears")
	}
}

func TestPagesShowNoSummaryOfASubAgent(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	page := c.openPage()
	ts := &turnState{chatID: "pico:chat", channel: "pico", opts: processOptions{NoHistory: true}}
	c.al.compactionStarted(ts)()
	if told := page.told(); told != "" {
		t.Error(told)
	}
}

func TestStopTellsThePagesThatNothingWaits(t *testing.T) {
	c := newCompactionTest(t, 100_000)
	page := c.openPage()
	c.sendRaw(t, "", "chat", "hold", nil)
	<-c.model.started
	c.sendRaw(t, "", "chat", "/compact", nil)
	c.sendRaw(t, "", "chat", "/stop", nil)
	waitUntil(t, "the page still says that it waits", func() bool {
		return page.told() == "chat waiting=true, chat waiting=false"
	})
}
