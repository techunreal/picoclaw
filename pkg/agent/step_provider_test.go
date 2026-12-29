//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

// stepProvider does what the last message of the user says: every line "call: <tool>
// <json>" is one tool call, one after another. "hold" as a line waits until release is
// closed or the turn is stopped, "fail" ends with an error, and "too long" is refused once as
// more than the model can read. Then it answers "done".
type stepProvider struct {
	mu       sync.Mutex
	requests []stepRequest
	refused  bool
	started  chan struct{}
	release  chan struct{}
	// usage makes up what the model says that it has read. It gets the estimated size.
	usage func(estimated int) *providers.UsageInfo
	// summarize answers the requests for a summary, which are not in requests.
	summarize func(ctx context.Context, request stepRequest) (*providers.LLMResponse, error)
	summaries []stepRequest
	// refuse is the provider's answer to a request that it does not take. It gets every request.
	refuse func(request stepRequest) error
	// byResults finds the next call by the results that were ever given for the task, not by
	// those that the model still reads.
	byResults bool
	given     map[string]int
}

type stepRequest struct {
	task     string
	system   string
	all      string
	messages []providers.Message
	tools    []providers.ToolDefinition
	opts     map[string]any
}

func (p *stepProvider) Chat(
	ctx context.Context, messages []providers.Message, defs []providers.ToolDefinition, _ string, opts map[string]any,
) (*providers.LLMResponse, error) {
	response, err := p.answer(ctx, messages, defs, opts)
	if response != nil && p.usage != nil {
		response.Usage = p.usage(estimateSent(messages, defs))
	}
	return response, err
}

func (p *stepProvider) answer(
	ctx context.Context, messages []providers.Message, defs []providers.ToolDefinition, opts map[string]any,
) (*providers.LLMResponse, error) {
	task, done := 0, 0
	request := stepRequest{messages: slices.Clone(messages), tools: defs, opts: opts}
	for i, msg := range messages {
		request.all += msg.Role + ": " + msg.Content + "\n"
		switch {
		case msg.Role == "system":
			request.system = msg.Content
		case msg.Role == "user" && !msg.IsSynthetic():
			task, done = i, 0
		case msg.Role == "tool":
			done++
		}
	}
	request.task = unsent(messages[task].Content)
	p.mu.Lock()
	refuse := p.refuse
	p.mu.Unlock()
	var refusal error
	if refuse != nil {
		refusal = refuse(request)
	}
	if strings.Contains(messages[len(messages)-1].Content, summaryHeadings) {
		p.mu.Lock()
		p.summaries = append(p.summaries, request)
		number, summarize := len(p.summaries), p.summarize
		p.mu.Unlock()
		if refusal != nil {
			return nil, refusal
		}
		if summarize != nil {
			return summarize(ctx, request)
		}
		return &providers.LLMResponse{Content: "## Done so far\nSUMMARY" + strconv.Itoa(number), FinishReason: "stop"}, nil
	}
	p.mu.Lock()
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	if refusal != nil {
		return nil, refusal
	}

	if p.byResults {
		p.mu.Lock()
		if p.given == nil {
			p.given = make(map[string]int)
		}
		if messages[len(messages)-1].Role == "tool" {
			p.given[request.task]++
		} else {
			p.given[request.task] = 0
		}
		done = p.given[request.task]
		p.mu.Unlock()
	}

	step := 0
	for _, line := range strings.Split(request.task, "\n") {
		line = strings.TrimSpace(line)
		if call, ok := strings.CutPrefix(line, "call: "); ok {
			if step++; step <= done {
				continue
			}
			name, arguments, _ := strings.Cut(call, " ")
			var args map[string]any
			if err := json.Unmarshal([]byte(arguments), &args); err != nil {
				return nil, err
			}
			return &providers.LLMResponse{ToolCalls: []providers.ToolCall{
				{ID: "call-" + strconv.Itoa(step), Name: name, Arguments: args},
			}}, nil
		}
		if line == "hold" && step == done {
			p.started <- struct{}{}
			select {
			case <-p.release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if line == "too long" && step == done && p.refuseOnce() {
			return nil, errors.New("context_length_exceeded")
		}
		if line == "fail" && step == done {
			return nil, context.DeadlineExceeded
		}
	}
	return &providers.LLMResponse{Content: "done", FinishReason: "stop"}, nil
}

func (p *stepProvider) refuseOnce() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	first := !p.refused
	p.refused = true
	return first
}

func (p *stepProvider) GetDefaultModel() string { return "scripted-model" }

// call writes one tool call for the step provider.
func call(tool string, args map[string]any) string {
	data, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return "call: " + tool + " " + string(data)
}

type stepTest struct {
	*forgetTest
	model *stepProvider
	cfg   *config.Config
}

// newStepTest starts the agents main and research, whose file tools reach all of home.
func newStepTest(t *testing.T) *stepTest {
	t.Helper()
	return newStepTestIn(t, t.TempDir())
}

func newStepTestIn(t *testing.T, home string) *stepTest {
	t.Helper()
	t.Setenv(config.EnvHome, home)
	cfg := &config.Config{
		Session: config.SessionConfig{Dimensions: []string{"chat"}},
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace: filepath.Join(home, "workspace"), ModelName: "test-model", MaxTokens: 4096,
				MaxToolIterations: 20, MaxParallelTurns: 4, ContextManager: "seahorse",
			},
			List: []config.AgentConfig{
				{ID: "main", Default: true, Subagents: &config.SubagentsConfig{AllowAgents: []string{"*"}}},
				{ID: "research"},
			},
		},
	}
	cfg.Tools.WriteFile.Enabled = true
	cfg.Tools.EditFile.Enabled = true
	cfg.Tools.AppendFile.Enabled = true
	cfg.Tools.ReadFile.Enabled = true
	cfg.Tools.Subagent.Enabled = true
	cfg.Tools.Spawn.Enabled = true
	model := &stepProvider{started: make(chan struct{}, 8), release: make(chan struct{})}
	f := startForgetTest(t, home, cfg, model)
	return &stepTest{forgetTest: f, model: model, cfg: cfg}
}

func (s *stepTest) path(parts ...string) string {
	return filepath.Join(append([]string{s.home}, parts...)...)
}

func (s *stepTest) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// read returns the content of a file, or "(none)".
func (s *stepTest) read(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "(none)"
	}
	return string(data)
}

// say sends a message and waits until the agent and its sub-agents are done.
func (s *stepTest) say(t *testing.T, chat string, raw map[string]string, lines ...string) {
	t.Helper()
	s.model.mu.Lock()
	before := len(s.model.requests)
	s.model.mu.Unlock()
	s.sendRaw(t, "", chat, strings.Join(lines, "\n"), raw)
	s.waitQuiet(t, before+1)
}

func (s *stepTest) waitQuiet(t *testing.T, requests int) {
	t.Helper()
	defer s.settle(t)
	waitUntil(t, "the turns did not end", func() bool {
		s.model.mu.Lock()
		count := len(s.model.requests)
		s.model.mu.Unlock()
		idle := count >= requests
		s.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
		return idle
	})
}

// request returns the last request whose task starts with text.
func (s *stepTest) request(t *testing.T, text string) stepRequest {
	t.Helper()
	s.model.mu.Lock()
	defer s.model.mu.Unlock()
	for i := len(s.model.requests) - 1; i >= 0; i-- {
		if strings.HasPrefix(s.model.requests[i].task, text) {
			return s.model.requests[i]
		}
	}
	t.Fatalf("no request for %q", text)
	return stepRequest{}
}
