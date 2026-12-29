//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

// homeServer is a server at home that may not run yet.
type homeServer struct {
	address string
	body    atomic.Value // what /models answers, "" is no answer at all
	asked   atomic.Int32
}

func newHomeServer(t *testing.T) *homeServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return &homeServer{address: listener.Addr().String()}
}

const windowOf50k = `{"data":[{"id":"local","context_length":50000}]}`

func (h *homeServer) start(t *testing.T, body string) {
	t.Helper()
	h.body.Store(body)
	listener, err := net.Listen("tcp", h.address)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.asked.Add(1)
		body, _ := h.body.Load().(string)
		if body == "" {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
}

const guessedWindow = 4 * 4096

func newGuessTest(t *testing.T, h *homeServer, change func(cfg *config.Config)) *compactionTest {
	t.Helper()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	cfg := &config.Config{
		Session: config.SessionConfig{Dimensions: []string{"chat"}},
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace: filepath.Join(home, "workspace"), ModelName: "at home", MaxTokens: 4096,
				MaxToolIterations: 20, MaxParallelTurns: 4, ContextManager: "seahorse",
			},
			List: []config.AgentConfig{{ID: "main", Default: true}},
		},
		ModelList: []*config.ModelConfig{
			{ModelName: "at home", Provider: "openai-compatible", Model: "local", APIBase: "http://" + h.address, Enabled: true},
			{ModelName: "known", Provider: "openai-compatible", Model: "known", APIBase: "http://" + h.address, Enabled: true, ContextWindow: 70_000},
		},
	}
	if change != nil {
		change(cfg)
	}
	model := &stepProvider{started: make(chan struct{}, 8), release: make(chan struct{})}
	c := &compactionTest{stepTest: &stepTest{forgetTest: startForgetTest(t, home, cfg, model), model: model, cfg: cfg}}
	c.agent = c.al.GetRegistry().GetDefaultAgent()
	return c
}

func (c *compactionTest) expectWindow(t *testing.T, when string, want int) {
	t.Helper()
	mu := c.agent.modelStateMutex()
	mu.RLock()
	defer mu.RUnlock()
	if got, shown := c.agent.ContextWindow, c.agent.ModelSnapshot().ContextWindow; got != want || shown != want {
		t.Errorf("%s: the context has %d tokens, the meter says %d, want %d", when, got, shown, want)
	}
}

// aMinuteLater lets the server be asked again.
func (c *compactionTest) aMinuteLater() {
	if guess := c.agent.contextGuess.Load(); guess != nil {
		guess.mu.Lock()
		defer guess.mu.Unlock()
		guess.asked = guess.asked.Add(-time.Minute)
	}
}

func TestContextIsFoundWhenTheServerStartsLater(t *testing.T) {
	h := newHomeServer(t)
	c := newGuessTest(t, h, nil)
	c.expectWindow(t, "at the start", guessedWindow)
	h.start(t, windowOf50k)
	c.say(t, "chat", nil, "hold on") // is already sent with the right size
	c.expectWindow(t, "after the first message", 50_000)
	usage := c.al.contextUsage(c.agent, c.key(t, "chat"))
	if room := c.agent.contextRoom(); usage.TotalTokens != 50_000 || usage.SummarizeAtTokens != room.limit || room.usable != 50_000-4096 {
		t.Errorf("the meter says %+v", usage)
	}
	h.body.Store(`{"data":[{"id":"local","context_length":60000}]}`)
	before := h.asked.Load()
	c.aMinuteLater()
	c.say(t, "chat", nil, "again")
	if asked := h.asked.Load() - before; asked != 0 {
		t.Errorf("asked %d more times for what is known", asked)
	}
}

func TestContextIsFoundAfterAnAnswer(t *testing.T) {
	h := newHomeServer(t)
	c := newGuessTest(t, h, nil)
	c.sendRaw(t, "", "chat", "hold", nil)
	<-c.model.started
	h.start(t, windowOf50k)
	c.expectWindow(t, "during the answer", guessedWindow)
	close(c.model.release)
	waitUntil(t, "the size was not found after the answer", func() bool {
		return c.agent.ModelSnapshot().ContextWindow == 50_000
	})
	c.waitQuiet(t, 1)
	c.expectWindow(t, "after the answer", 50_000)
}

// A turn counts with one size from its start to its end.
func TestContextDoesNotChangeDuringATurn(t *testing.T) {
	h := newHomeServer(t)
	c := newGuessTest(t, h, nil)
	c.sendRaw(t, "", "chat", "hold", nil)
	<-c.model.started
	h.start(t, windowOf50k)
	c.aMinuteLater()
	c.agent.findContextWindow(t.Context())
	c.expectWindow(t, "during the turn", guessedWindow)
	close(c.model.release)
	c.waitQuiet(t, 1)
	c.expectWindow(t, "after the turn", 50_000)
}

func TestServerThatIsOffDoesNotDelayEveryMessage(t *testing.T) {
	h := newHomeServer(t)
	c := newGuessTest(t, h, nil)
	h.start(t, "") // takes the connection and says nothing
	took := func() time.Duration {
		start := time.Now()
		c.agent.findContextWindow(t.Context())
		return time.Since(start)
	}
	if first := took(); first < 900*time.Millisecond || first > 2*time.Second {
		t.Errorf("the first message waits %v, want 1s", first)
	}
	for range 3 {
		if next := took(); next > 100*time.Millisecond {
			t.Errorf("the next message waits %v", next)
		}
	}
	if asked := h.asked.Load(); asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	c.aMinuteLater()
	h.body.Store(windowOf50k)
	waitUntil(t, "the size was not found a minute later", func() bool {
		c.agent.findContextWindow(t.Context())
		return c.agent.ModelSnapshot().ContextWindow == 50_000
	})
}

func TestServerThatDoesNotSayItsContextIsLeftAlone(t *testing.T) {
	h := newHomeServer(t)
	h.start(t, `{"data":[{"id":"local"}]}`)
	c := newGuessTest(t, h, nil)
	for range 4 {
		c.say(t, "chat", nil, "question")
		c.aMinuteLater()
	}
	waitUntil(t, "it is still asked", func() bool { return c.agent.contextGuess.Load() == nil })
	c.expectWindow(t, "without an answer", guessedWindow)
	if asked := h.asked.Load(); asked > 3 { // at the start, before the first request and after its answer
		t.Errorf("asked %d times", asked)
	}
}

func TestContextOfTheUserIsNeverReplaced(t *testing.T) {
	for name, change := range map[string]func(cfg *config.Config){
		"model":    func(cfg *config.Config) { cfg.ModelList[0].ContextWindow = 30_000 },
		"defaults": func(cfg *config.Config) { cfg.Agents.Defaults.ContextWindow = 30_000 },
	} {
		h := newHomeServer(t)
		h.start(t, windowOf50k)
		c := newGuessTest(t, h, change)
		c.say(t, "chat", nil, "question")
		c.expectWindow(t, name, 30_000)
		if asked := h.asked.Load(); asked != 0 {
			t.Errorf("%s: asked %d times", name, asked)
		}
	}
}

func TestContextAfterAChangeOfTheModel(t *testing.T) {
	h := newHomeServer(t)
	c := newGuessTest(t, h, nil)
	old := c.agent.contextGuess.Load()
	if _, err := c.agent.SwitchModel(c.cfg, "known"); err != nil {
		t.Fatal(err)
	}
	h.start(t, windowOf50k)
	old.ask(time.Now()) // an answer that comes late is about the other model
	waitUntil(t, "no answer", func() bool { old.mu.Lock(); defer old.mu.Unlock(); return old.window > 0 })
	c.agent.adoptContextWindow(old)
	c.agent.findContextWindow(t.Context())
	c.expectWindow(t, "with a known model", 70_000)
}
