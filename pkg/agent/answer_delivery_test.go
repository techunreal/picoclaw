//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/channels/pico"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// What the model server does with a request for a stream.
const (
	streamWorks    = "stream works"
	streamRefused  = "stream refused"
	streamBreaks   = "stream breaks before the answer"
	streamNotAsked = "streaming is off"
)

// answerServer is a model that answers "ANSWER to <message>", as a stream or not.
type answerServer struct {
	mode atomic.Value // one of the constants above
	mu   sync.Mutex
	sent []string // "stream" or "normal"
	ids  int
}

func (s *answerServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Stream   bool
		Messages []struct {
			Role    string
			Content any
		}
	}
	_ = json.Unmarshal(raw, &body)
	s.mu.Lock()
	defer s.mu.Unlock()
	kind := "normal"
	if body.Stream {
		kind = "stream"
	}
	s.sent = append(s.sent, kind)
	question := ""
	for _, msg := range body.Messages {
		if msg.Role == "user" {
			question = textOf(msg.Content)
		}
	}
	answer := map[string]any{"content": answerTo(question)}
	reason := "stop"
	if call := callPattern.FindStringSubmatch(question); call != nil && body.Messages[len(body.Messages)-1].Role == "user" {
		s.ids++
		reason = "tool_calls"
		answer = map[string]any{"content": "", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", s.ids), "type": "function",
			"function": map[string]any{"name": call[1], "arguments": call[2]},
		}}}
	}
	usage := map[string]any{"prompt_tokens": 100, "completion_tokens": 5, "total_tokens": 105}
	if !body.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": answer, "finish_reason": reason}}, "usage": usage,
		})
		return
	}
	switch s.mode.Load() {
	case streamRefused:
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"streaming is not supported"}}`)
		return
	case streamBreaks:
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"error":{"message":"streaming is not supported"}}`+"\n\n")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"delta": answer, "finish_reason": reason}}, "usage": usage,
	})
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", event)
}

func answerTo(question string) string {
	first, _, _ := strings.Cut(question, "\n")
	return "ANSWER to " + first
}

// chatPage does what an open page of the Web UI does with the messages of the gateway.
type chatPage struct {
	conn    *websocket.Conn
	session string
	mu      sync.Mutex
	order   []string
	shown   map[string]map[string]any
	changes []map[string]any
	working bool // what the page was told last
}

func (p *chatPage) read() {
	for {
		var msg pico.PicoMessage
		if p.conn.ReadJSON(&msg) != nil {
			return
		}
		id, _ := msg.Payload["message_id"].(string)
		p.mu.Lock()
		switch msg.Type {
		case pico.TypeMessageCreate:
			p.order, p.shown[id] = append(p.order, id), msg.Payload
		case pico.TypeMessageUpdate:
			if p.shown[id] == nil {
				p.order, p.shown[id] = append(p.order, id), map[string]any{}
			}
			for key, value := range msg.Payload {
				p.shown[id][key] = value
			}
		case pico.TypeMessageDelete:
			delete(p.shown, id)
		case pico.TypeTurnState:
			p.working, _ = msg.Payload[pico.PayloadKeyActive].(bool)
		case pico.TypeFilesChanged:
			p.changes = append(p.changes, msg.Payload)
		}
		p.mu.Unlock()
	}
}

// messages are the texts in the chat, without thoughts and tool calls.
func (p *chatPage) messages() []map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	var all []map[string]any
	for _, id := range p.order {
		if msg := p.shown[id]; msg != nil && msg[pico.PayloadKeyKind] == nil {
			all = append(all, msg)
		}
	}
	return all
}

func (p *chatPage) texts() []string {
	var all []string
	for _, msg := range p.messages() {
		all = append(all, fmt.Sprint(msg[pico.PayloadKeyContent]))
	}
	return all
}

// draftChannel stands for Telegram and WeCom: a chat elsewhere in which an answer can grow.
type draftChannel struct {
	fakeChannel
	mu        sync.Mutex
	sent      []string
	failDraft atomic.Bool
}

func (c *draftChannel) Send(_ context.Context, msg bus.OutboundMessage) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, msg.Content)
	return []string{"id"}, nil
}

func (c *draftChannel) texts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sent)
}

func (c *draftChannel) BeginStream(context.Context, string) (channels.Streamer, error) {
	return &draftStreamer{c}, nil
}

type draftStreamer struct{ channel *draftChannel }

func (s *draftStreamer) Update(context.Context, string) error {
	if s.channel.failDraft.Load() {
		return errors.New("the draft was refused")
	}
	return nil
}

func (s *draftStreamer) Finalize(ctx context.Context, content string) error {
	_, err := s.channel.Send(ctx, bus.OutboundMessage{Content: content})
	return err
}
func (s *draftStreamer) Cancel(context.Context) {}

// deliveryTest is a gateway from the page to the model: a real server, the agent loop, the
// manager of the channels and the channel of the Web UI.
type deliveryTest struct {
	*forgetTest
	model     *answerServer
	drafts    *draftChannel
	dial      func(session string) *chatPage
	workspace string
	barriers  atomic.Int32
}

func newDeliveryTest(t *testing.T, mode string) *deliveryTest {
	t.Helper()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	model := &answerServer{}
	model.mode.Store(mode)
	modelWeb := httptest.NewServer(model)
	t.Cleanup(modelWeb.Close)

	cfg := &config.Config{
		Session: config.SessionConfig{Dimensions: []string{"chat"}},
		Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
			Workspace: filepath.Join(home, "workspace"), ModelName: "test-model", MaxTokens: 4096,
			ContextWindow: 100_000, MaxToolIterations: 10, MaxParallelTurns: 4, LLMRetryBackoffSecs: 1,
		}},
		ModelList: []*config.ModelConfig{{
			ModelName: "test-model", Provider: "openai", Model: "openai/test-model",
			Streaming: config.NewModelStreamingConfig(mode != streamNotAsked),
		}},
		Channels: config.ChannelsConfig{"pico": newConfiguredStreamingPicoChannel(t, true)},
	}
	settings := config.TelegramSettings{Streaming: config.StreamingConfig{Enabled: true}}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Channels["telegram"] = &config.Channel{Type: config.ChannelTelegram, Enabled: true, Settings: raw}
	if err := config.InitChannelList(cfg.Channels); err != nil {
		t.Fatal(err)
	}
	decoded, err := cfg.Channels["pico"].GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	decoded.(*config.PicoSettings).SetToken("test-token")
	cfg.Tools.WriteFile.Enabled = true
	cfg.Tools.Message.Enabled = true

	msgBus := bus.NewMessageBus()
	al := NewAgentLoop(cfg, msgBus, providers.NewHTTPProvider("key", modelWeb.URL, ""))
	manager, err := channels.NewManager(cfg, msgBus, nil)
	if err != nil {
		t.Fatal(err)
	}
	drafts := &draftChannel{}
	manager.RegisterChannel("telegram", drafts)
	al.SetChannelManager(manager)
	ctx, cancel := context.WithCancel(context.Background())
	if err := manager.StartAll(ctx); err != nil {
		t.Fatal(err)
	}
	web, _ := manager.GetChannel("pico")
	pages := httptest.NewServer(web.(http.Handler))
	done := make(chan struct{})
	go func() { defer close(done); _ = al.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = manager.StopAll(context.Background())
		al.Close()
		pages.Close()
	})
	d := &deliveryTest{
		forgetTest: &forgetTest{al: al, home: home}, model: model, drafts: drafts, workspace: cfg.Agents.Defaults.Workspace,
	}
	d.dial = func(session string) *chatPage {
		t.Helper()
		conn, resp, err := websocket.DefaultDialer.Dial(
			"ws"+strings.TrimPrefix(pages.URL, "http")+"/pico/ws?session_id="+session,
			http.Header{"Authorization": {"Bearer test-token"}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		t.Cleanup(func() { conn.Close() })
		page := &chatPage{conn: conn, session: session, shown: map[string]map[string]any{}}
		go page.read()
		return page
	}
	return d
}

func (d *deliveryTest) requests() int {
	d.model.mu.Lock()
	defer d.model.mu.Unlock()
	return len(d.model.sent)
}

// say writes in the page and waits until the whole answer is there.
func (d *deliveryTest) say(t *testing.T, page *chatPage, id, text string, how ...string) {
	t.Helper()
	before := d.requests()
	payload := map[string]any{"content": text}
	for _, flag := range how {
		payload[flag] = true
	}
	if err := page.conn.WriteJSON(pico.PicoMessage{Type: pico.TypeMessageSend, ID: id, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	d.waitForAnswer(t, page, before)
}

func (d *deliveryTest) waitForAnswer(t *testing.T, page *chatPage, before int) {
	t.Helper()
	waitUntil(t, "the turn did not end", func() bool {
		idle := d.requests() > before
		d.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
		return idle
	})
	d.settle(t)
	d.flush(t, page)
	if page != nil { // before that, the gateway refuses to answer again
		waitUntil(t, "the page was not told that the turn ended", func() bool {
			page.mu.Lock()
			defer page.mu.Unlock()
			return !page.working
		})
	}
}

// flush waits until everything that was sent to the chat has arrived: messages stay in order.
func (d *deliveryTest) flush(t *testing.T, page *chatPage) {
	t.Helper()
	last := fmt.Sprintf("BARRIER %d", d.barriers.Add(1))
	channel, chat, texts := "telegram", "42", d.drafts.texts
	if page != nil {
		channel, chat, texts = "pico", "pico:"+page.session, page.texts
	}
	if err := d.al.bus.PublishOutbound(t.Context(), bus.OutboundMessage{
		Context: bus.NewOutboundContext(channel, chat, ""), Content: last,
	}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the messages did not arrive", func() bool { return slices.Contains(texts(), last) })
}

func (d *deliveryTest) sayElsewhere(t *testing.T, text string) {
	t.Helper()
	before := d.requests()
	if err := d.al.bus.PublishInbound(t.Context(), bus.InboundMessage{
		Context: bus.InboundContext{Channel: "telegram", ChatID: "42", ChatType: "direct", SenderID: "someone"},
		Content: text,
	}); err != nil {
		t.Fatal(err)
	}
	d.waitForAnswer(t, nil, before)
}

func expectTexts(t *testing.T, got []string, want ...string) {
	t.Helper()
	got = slices.DeleteFunc(slices.Clone(got), func(text string) bool { return strings.HasPrefix(text, "BARRIER") })
	if !slices.Equal(got, want) {
		t.Errorf("the chat has %q, want %q", got, want)
	}
}

var allStreamModes = []string{streamWorks, streamRefused, streamBreaks, streamNotAsked}

// An answer that came without a stream, after a stream had failed, was in the chat twice.
func TestAnswerIsInTheChatOnce(t *testing.T) {
	for _, mode := range allStreamModes {
		t.Run(mode, func(t *testing.T) {
			d := newDeliveryTest(t, mode)
			page := d.dial("chat")
			d.say(t, page, "q1", "one")
			expectTexts(t, page.texts(), "ANSWER to one")
			for _, msg := range page.messages()[:1] {
				if mode != streamNotAsked && msg[pico.PayloadKeyModelName] != "test-model" {
					t.Errorf("the name of the model is missing: %v", msg)
				}
				if msg["context_usage"] == nil {
					t.Errorf("the size of the context is missing: %v", msg)
				}
			}
			d.say(t, page, "q2", "two")
			expectTexts(t, page.texts(), "ANSWER to one", "ANSWER to two")

			d.say(t, page, "q3", "two", "regenerate")
			d.say(t, page, "q4", "three", "edit_last")
			expectTexts(t, page.texts(), "ANSWER to one", "ANSWER to two", "ANSWER to two", "ANSWER to three")

			ghost := d.dial("incognito-1")
			d.say(t, ghost, "q1", "secret")
			expectTexts(t, ghost.texts(), "ANSWER to secret")

			d.sayElsewhere(t, "four")
			d.sayElsewhere(t, "five")
			expectTexts(t, d.drafts.texts(), "ANSWER to four", "ANSWER to five")
		})
	}
	t.Run("drafts are refused", func(t *testing.T) {
		d := newDeliveryTest(t, streamWorks)
		d.drafts.failDraft.Store(true)
		d.sayElsewhere(t, "one")
		d.sayElsewhere(t, "two")
		expectTexts(t, d.drafts.texts(), "ANSWER to one", "ANSWER to two")
	})
}

// The line "Memory changed · Undo" belongs to the question, and the page puts it below the
// last answer to that question. So there must be one answer, and one change.
func TestChangesOfAnAnswerWithoutAStream(t *testing.T) {
	for _, mode := range allStreamModes {
		t.Run(mode, func(t *testing.T) {
			d := newDeliveryTest(t, mode)
			page := d.dial("chat")
			d.say(t, page, "q1", put(filepath.Join(d.workspace, "memory", "MEMORY.md"), "REMEMBERED"))
			texts := page.texts()
			if len(texts) != 2 || !strings.HasPrefix(texts[0], "ANSWER to call: write_file") {
				t.Fatalf("the chat has %q", texts)
			}
			d.say(t, page, "q2", "two")
			page.mu.Lock()
			defer page.mu.Unlock()
			if len(page.changes) != 1 || page.changes[0]["question_id"] != "q1" {
				t.Fatalf("changes: %v", page.changes)
			}
			if files, _ := page.changes[0]["changes"].([]any); len(files) != 1 {
				t.Errorf("changes: %v", page.changes)
			}
		})
	}
}

// After the tool "message" the answer itself is not sent. The mark of a finished stream stayed
// then, and took the next answer away.
func TestAnswerAfterTheMessageTool(t *testing.T) {
	const note = `call: message {"content":"NOTE"}`
	for _, next := range allStreamModes {
		t.Run(next, func(t *testing.T) {
			d := newDeliveryTest(t, streamWorks)
			d.sayElsewhere(t, note)
			before := len(d.drafts.texts())
			page := d.dial("chat")
			d.say(t, page, "q1", note)
			inPage := len(page.texts())
			d.model.mode.Store(next)
			if next == streamNotAsked {
				d.al.GetConfig().ModelList[0].Streaming = config.NewModelStreamingConfig(false)
			}
			d.say(t, page, "q2", "two")
			expectTexts(t, page.texts()[inPage:], "ANSWER to two")
			d.sayElsewhere(t, "two")
			expectTexts(t, d.drafts.texts()[before:], "ANSWER to two")
		})
	}
}

func TestBackgroundAnswerIsInTheChatOnce(t *testing.T) {
	for _, before := range []string{"", "message"} {
		for _, mode := range allStreamModes {
			t.Run(mode+" "+before, func(t *testing.T) {
				d := newDeliveryTest(t, mode)
				helper := d.addHelper("main")
				page := d.dial("chat")
				d.say(t, page, "q1", "call: helper {}")
				callback := <-helper.callback
				if before != "" {
					d.say(t, page, "q2", `call: message {"content":"NOTE"}`)
				}
				shown := len(page.texts())
				requests := d.requests()
				callback(context.Background(), tools.NewToolResult(backgroundText))
				d.waitForAnswer(t, page, requests)
				got := slices.DeleteFunc(page.texts()[shown:], func(s string) bool { return strings.HasPrefix(s, "BARRIER") })
				if len(got) != 1 || !strings.HasPrefix(got[0], "ANSWER to ") {
					t.Errorf("the chat got %q", got)
				}
			})
		}
	}
}

// lateMessages writes a message at the moment when an answer is stored: the turn does not read
// it any more, but has not ended.
type lateMessages struct {
	ContextManager
	stored func(providers.Message)
}

func (l *lateMessages) Ingest(ctx context.Context, req *IngestRequest) error {
	l.stored(req.Message)
	return l.ContextManager.Ingest(ctx, req)
}

func TestMessageAtTheEndOfAnAnswer(t *testing.T) {
	for _, mode := range allStreamModes {
		for _, channel := range []string{"pico", "telegram"} {
			t.Run(mode+" "+channel, func(t *testing.T) {
				d := newDeliveryTest(t, mode)
				page := d.dial("chat")
				inbound := bus.InboundContext{Channel: "pico", ChatID: "pico:chat", ChatType: "direct", SenderID: "pico-user"}
				if channel == "telegram" {
					inbound = bus.InboundContext{Channel: "telegram", ChatID: "42", ChatType: "direct", SenderID: "someone"}
				}
				send := func(text string) {
					if err := d.al.bus.PublishInbound(context.Background(), bus.InboundMessage{Context: inbound, Content: text}); err != nil {
						t.Error(err)
					}
				}
				var once sync.Once
				d.al.contextManager = &lateMessages{d.al.contextManager, func(msg providers.Message) {
					if msg.Role != "assistant" || msg.Content != "ANSWER to one" {
						return
					}
					once.Do(func() {
						send("two")
						for end := time.Now().Add(testPatience); time.Now().Before(end); time.Sleep(time.Millisecond) {
							waiting := 0
							d.al.activeTurnStates.Range(func(key, _ any) bool {
								waiting += d.al.pendingSteeringCountForScope(key.(string))
								return true
							})
							if waiting > 0 {
								return
							}
						}
						t.Error("the message did not arrive")
					})
				}}
				send("one")
				if channel == "telegram" {
					page = nil
				}
				d.waitForAnswer(t, page, 1)
				texts := d.drafts.texts()
				if page != nil {
					texts = page.texts()
				}
				if mode == streamNotAsked {
					// The answer to the newest message stands for both.
					expectTexts(t, texts, "ANSWER to two")
					return
				}
				expectTexts(t, texts, "ANSWER to one", "ANSWER to two")
			})
		}
	}
}

// A scheduled task runs without the loop of the chat, and the task publishes the answer.
func TestAnswerOfAScheduledTaskIsInTheChatOnce(t *testing.T) {
	for _, mode := range allStreamModes {
		t.Run(mode, func(t *testing.T) {
			d := newDeliveryTest(t, mode)
			page := d.dial("chat")
			for i, text := range []string{"one", "two"} {
				for _, to := range [][2]string{{"pico", "pico:chat"}, {"telegram", "42"}} {
					key := fmt.Sprintf("agent:cron-job-%d-%s", i, to[0])
					response, err := d.al.ProcessAsAgent(t.Context(), "", text, key, to[0], to[1])
					if err != nil {
						t.Fatal(err)
					}
					d.al.PublishResponseIfNeeded(t.Context(), to[0], to[1], key, response)
				}
			}
			d.flush(t, page)
			d.flush(t, nil)
			expectTexts(t, page.texts(), "ANSWER to one", "ANSWER to two")
			expectTexts(t, d.drafts.texts(), "ANSWER to one", "ANSWER to two")
		})
	}
}
