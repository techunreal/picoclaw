//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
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

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// doTool runs a function of the test in the middle of a turn: call: do {"what":"<name>"}.
type doTool struct {
	changeTool
	what map[string]func()
}

func (*doTool) Name() string { return "do" }
func (d *doTool) Execute(_ context.Context, args map[string]any) *tools.ToolResult {
	name, _ := args["what"].(string)
	d.what[name]()
	return tools.SilentResult("did " + name)
}

// switchTest has the agents main and research, which can work for each other, and a second
// model, which counts its requests.
type switchTest struct {
	*stepTest
	do      *doTool
	next    atomic.Int32 // requests to the second model
	spawned atomic.Bool  // it got the task of TestSpawnDuringAModelChange
	writers sync.WaitGroup
}

func newSwitchTest(t *testing.T) *switchTest {
	t.Helper()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	s := &switchTest{do: &doTool{what: map[string]func(){}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.next.Add(1)
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), "Task: SPAWNED") {
			s.spawned.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"the next model"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(server.Close)
	everybody := &config.SubagentsConfig{AllowAgents: []string{"*"}}
	cfg := &config.Config{
		Session: config.SessionConfig{Dimensions: []string{"chat"}},
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace: filepath.Join(home, "workspace"), ModelName: "test-model", MaxTokens: 4096, ContextWindow: 50_000,
				MaxToolIterations: 20, MaxParallelTurns: 4, ContextManager: "seahorse",
				SubTurn: config.SubTurnConfig{MaxConcurrent: 1},
			},
			List: []config.AgentConfig{{ID: "main", Default: true, Subagents: everybody}, {ID: "research", Subagents: everybody}},
		},
		ModelList: []*config.ModelConfig{{
			ModelName: "next", Model: "openai/next", APIBase: server.URL, APIKeys: config.SimpleSecureStrings("k"), ContextWindow: 60_000,
		}},
	}
	cfg.Tools.Subagent.Enabled = true
	cfg.Tools.Spawn.Enabled = true
	model := &stepProvider{started: make(chan struct{}, 8), release: make(chan struct{})}
	s.stepTest = &stepTest{forgetTest: startForgetTest(t, home, cfg, model), model: model, cfg: cfg}
	for _, id := range []string{"main", "research"} {
		s.agent(id).Tools.Register(s.do)
	}
	t.Cleanup(s.writers.Wait)
	return s
}

func (s *switchTest) agent(id string) *AgentInstance {
	agent, _ := s.al.GetRegistry().GetAgent(id)
	return agent
}

// write starts something that needs the model of an agent for itself, and returns when it
// really waits: then nobody gets a new read lock.
func (s *switchTest) write(t *testing.T, id string, change func() error) (done *atomic.Bool) {
	done = &atomic.Bool{}
	s.writers.Add(1)
	go func() {
		defer s.writers.Done()
		if err := change(); err != nil {
			t.Error(err)
		}
		done.Store(true)
	}()
	mu := s.agent(id).modelStateMutex()
	for end := time.Now().Add(testPatience); mu.TryRLock(); time.Sleep(time.Millisecond) {
		mu.RUnlock()
		if time.Now().After(end) {
			t.Error("nothing waits for the model")
			return done
		}
	}
	return done
}

func (s *switchTest) switchModel(t *testing.T, id string) *atomic.Bool {
	return s.write(t, id, func() error {
		_, err := s.agent(id).SwitchModel(s.cfg, "next")
		return err
	})
}

// expectEnd waits for the end of all turns. When they wait for each other for good, the test
// fails and lets the writer in, or nothing would end any more, not even the test.
func (s *switchTest) expectEnd(t *testing.T, ids ...string) {
	t.Helper()
	idle := func() bool {
		idle := true
		s.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
		return idle
	}
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if idle() {
			s.settle(t)
			return
		}
	}
	t.Error("the turns wait for each other")
	for _, id := range ids {
		mu := s.agent(id).modelStateMutex()
		taken := 0
		for ; !mu.TryRLock(); time.Sleep(50 * time.Millisecond) {
			mu.RUnlock()
			taken++
		}
		mu.RUnlock()
		for range taken {
			mu.RLock()
		}
	}
	waitUntil(t, "the turns did not end", idle)
}

// turns returns the running turns, the one of the chat first.
func (s *switchTest) turns() []*turnState {
	var turns []*turnState
	s.al.activeTurnStates.Range(func(_, value any) bool {
		if ts := value.(*turnState); ts.depth > 0 || ts.agent != nil {
			turns = append(turns, ts)
		}
		return true
	})
	slices.SortFunc(turns, func(a, b *turnState) int { return a.depth - b.depth })
	return turns
}

// sub writes the call that gives the lines to a sub-agent. agentID can be empty.
func sub(tool, agentID string, lines ...string) string {
	args := map[string]any{"task": "go\n" + strings.Join(lines, "\n")}
	if agentID != "" {
		args["agent_id"] = agentID
	}
	return call(tool, args)
}

func do(what string) string { return call("do", map[string]any{"what": what}) }

// The main turn keeps its model to the end. A change waits for that, and Go gives nobody else
// the model while a change waits: not even the sub-agent that the main turn waits for.
func TestSubAgentDuringAModelChange(t *testing.T) {
	for name, task := range map[string]string{
		"sub-agent":              do("change") + "\n" + sub("subagent", ""),
		"sub-agent twice":        do("change") + "\n" + sub("subagent", "", sub("subagent", "")),
		"back through others":    do("change") + "\n" + sub("delegate", "research", sub("delegate", "main")),
		"changed by a sub-agent": sub("delegate", "research", do("change"), sub("delegate", "main")) + "\n" + sub("subagent", ""),
	} {
		for _, closing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, close=%v", name, closing), func(t *testing.T) {
				s := newSwitchTest(t)
				var done *atomic.Bool
				s.do.what["change"] = func() {
					if closing {
						done = s.write(t, "main", s.agent("main").Close)
						return
					}
					done = s.switchModel(t, "main")
				}
				s.send(t, "main", "chat", task)
				waitUntil(t, "the turn did not start", func() bool { return len(s.model.requestsNow()) > 0 })
				s.expectEnd(t, "main")
				waitUntil(t, "the change did not come", done.Load)
				if n := s.next.Load(); n != 0 {
					t.Errorf("the model changed during the answer: %d requests", n)
				}
				if closing {
					return
				}
				if got := s.agent("main"); got.Model != "next" || got.ContextWindow != 60_000 {
					t.Errorf("model %q, context %d", got.Model, got.ContextWindow)
				}
				s.send(t, "main", "chat", "hello")
				waitUntil(t, "the next answer does not use the new model", func() bool { return s.next.Load() == 1 })
				s.expectEnd(t, "main")
			})
		}
	}
}

func (p *stepProvider) requestsNow() []stepRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]stepRequest(nil), p.requests...)
}

// While a sub-agent asks the user, nobody holds the model, and afterwards everybody who had it
// has it again.
func TestModelChangeDuringTheQuestionOfASubAgent(t *testing.T) {
	work := []string{do("nothing"), do("change"), sub("subagent", "")} // the first one asks
	for name, task := range map[string]string{
		"sub-agent":           sub("subagent", "", work...),
		"back through others": sub("delegate", "research", sub("delegate", "main", work...)),
	} {
		t.Run(name, func(t *testing.T) {
			s := newSwitchTest(t)
			gate := &gateTest{requestTest: &requestTest{forgetTest: s.forgetTest}}
			s.al.AskInWebUI("")
			var again *atomic.Bool
			s.do.what["read"] = func() { s.turns()[0].outside.seenHere.Store(true) }
			s.do.what["nothing"] = func() {}
			s.do.what["change"] = func() {
				again = s.write(t, "main", func() error {
					s.agent("main").modelStateMutex().Lock()
					defer s.agent("main").modelStateMutex().Unlock()
					return nil
				})
			}
			s.send(t, "main", "chat", do("read")+"\n"+task)
			question := gate.question(t)
			if _, err := s.agent("main").SwitchModel(s.cfg, "next"); err != nil {
				t.Fatal(err)
			}
			gate.answer(t, question.ID, permission.AllowAnswer)
			s.expectEnd(t, "main")
			waitUntil(t, "the second change did not come", func() bool { return again != nil && again.Load() })
			for _, id := range []string{"main", "research"} {
				if !s.agent(id).modelStateMutex().TryLock() {
					t.Fatalf("somebody still holds the model of %s", id)
				}
				s.agent(id).modelStateMutex().Unlock()
			}
		})
	}
}

// expectWaiting returns the sub-agent that waits for a model. Its work time stands still, and
// others can have its place.
func (s *switchTest) expectWaiting(t *testing.T) *turnState {
	t.Helper()
	var child *turnState
	waitUntil(t, "no sub-agent waits", func() bool {
		turns := s.turns()
		child = turns[len(turns)-1]
		if child.depth == 0 {
			return false
		}
		child.workTime.mu.Lock()
		defer child.workTime.mu.Unlock()
		return child.workTime.paused == 1
	})
	waitUntil(t, "it keeps its place", func() bool { return len(child.parentTurnState.concurrencySem) == 0 })
	return child
}

func (s *switchTest) gone(ts *turnState) func() bool {
	return func() bool { return s.al.getActiveTurnState(ts.sessionKey) == nil }
}

// Nobody waits for a sub-agent in the background, so it waits for the change like a turn of its
// own. The agent can give work to another one meanwhile, although only one may work at a time.
func TestSpawnDuringAModelChange(t *testing.T) {
	for _, from := range []string{"the chat", "a sub-agent"} {
		t.Run(from, func(t *testing.T) {
			s := newSwitchTest(t)
			s.cfg.Agents.Defaults.SubTurn.ConcurrencyTimeoutSec = 600
			s.do.what["change"] = func() { s.switchModel(t, "main") }
			s.do.what["look"] = func() { s.expectWaiting(t) }
			lines := []string{do("change"), call("spawn", map[string]any{"task": "SPAWNED"}), do("look"), sub("subagent", "")}
			if from == "a sub-agent" {
				lines = []string{sub("subagent", "", lines...)}
			}
			s.send(t, "main", "chat", strings.Join(lines, "\n"))
			waitUntil(t, "the sub-agent in the background does not have the new model", s.spawned.Load)
			s.expectEnd(t, "main")
			for _, request := range s.model.requestsNow() {
				if strings.Contains(request.all, "Task: SPAWNED") {
					t.Error("the old model got the task")
				}
			}
		})
	}
}

func TestEndOfASubAgentThatWaitsForItsModel(t *testing.T) {
	// A long turn of the agent research, and a change of its model that waits for it.
	busy := func(t *testing.T, s *switchTest) (end func()) {
		mu := s.agent("research").modelStateMutex()
		mu.RLock()
		s.switchModel(t, "research")
		return mu.RUnlock
	}
	background := call("spawn", map[string]any{"task": "SPAWNED", "agent_id": "research"})
	t.Run("stop in the chat", func(t *testing.T) {
		s := newSwitchTest(t)
		defer busy(t, s)()
		s.send(t, "main", "chat", sub("delegate", "research"))
		waitUntil(t, "no sub-agent", func() bool { return len(s.turns()) == 2 })
		s.expectWaiting(t)
		s.send(t, "main", "chat", "/stop")
		s.expectEnd(t)
	})
	t.Run("stop of the sub-agent", func(t *testing.T) {
		s := newSwitchTest(t)
		defer busy(t, s)()
		s.do.what["cancel"] = func() {
			child := s.expectWaiting(t)
			if !s.al.CancelSubTurn(child.sessionKey) {
				t.Error("it cannot be stopped")
			}
			waitUntil(t, "it goes on", s.gone(child))
		}
		s.send(t, "main", "chat", background+"\n"+do("cancel"))
		waitUntil(t, "it did not start", func() bool { return len(s.al.ListSubagentRuns()) == 1 })
		waitUntil(t, "it is not shown as stopped", func() bool { return s.al.ListSubagentRuns()[0].Status == "canceled" })
		s.expectEnd(t)
	})
	t.Run("the agent is deleted", func(t *testing.T) {
		s := newSwitchTest(t)
		end := busy(t, s)
		s.send(t, "main", "chat", background)
		waitUntil(t, "no sub-agent", func() bool { return len(s.al.ListSubagentRuns()) == 1 })
		child := s.expectWaiting(t)
		deleted := make(chan error, 1)
		go func() { deleted <- s.al.ForgetAgent(context.Background(), "research") }()
		waitUntil(t, "it goes on", s.gone(child))
		end()
		if err := <-deleted; err != nil {
			t.Error(err)
		}
		s.expectEnd(t)
	})
}
