//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

const (
	secretQuestion = "SECRETQUESTION"
	secretAnswer   = "SECRETANSWER"
	secretArgument = "SECRETARGUMENT"
)

// incognitoProvider calls a tool once per turn, then answers.
type incognitoProvider struct {
	mu       sync.Mutex
	requests [][]providers.Message
}

func (p *incognitoProvider) Chat(
	_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, append([]providers.Message(nil), messages...))
	if messages[len(messages)-1].Role == "user" {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID: "call-1", Name: "tool_limit_test_tool", Arguments: map[string]any{"value": secretArgument},
		}}}, nil
	}
	return &providers.LLMResponse{Content: secretAnswer, FinishReason: "stop"}, nil
}

func (p *incognitoProvider) GetDefaultModel() string { return "incognito-model" }

func newIncognitoLoop(t *testing.T) (*AgentLoop, *incognitoProvider, string, func(raw map[string]string, content string)) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
			Workspace: dir, ModelName: "test-model", MaxTokens: 4096, MaxToolIterations: 10,
			ContextManager: "seahorse",
		}},
		Evolution: config.EvolutionConfig{Enabled: true, Mode: "observe", StateDir: filepath.Join(dir, "evolution")},
	}
	provider := &incognitoProvider{}
	al := NewAgentLoop(cfg, bus.NewMessageBus(), provider)
	if _, ok := al.contextManager.(*seahorseContextManager); !ok {
		t.Fatalf("context manager = %T, want seahorse", al.contextManager)
	}
	al.GetRegistry().GetDefaultAgent().Tools.Register(&toolLimitTestTool{})
	send := func(raw map[string]string, content string) {
		t.Helper()
		if _, err := al.processMessage(context.Background(), bus.InboundMessage{
			Context: bus.InboundContext{
				Channel: "pico", ChatID: "pico:ghost", ChatType: "direct", SenderID: "u1", Raw: raw,
			},
			Content: content,
		}); err != nil {
			t.Fatalf("processMessage: %v", err)
		}
	}
	return al, provider, dir, send
}

func filesContainingSecrets(t *testing.T, dir string) []string {
	t.Helper()
	return filesContaining(t, dir, secretQuestion, secretAnswer, secretArgument)
}

func filesContaining(t *testing.T, dir string, texts ...string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		// A file can be replaced at this moment. Windows also refuses to open it then.
		for deadline := time.Now().Add(testPatience); err != nil && time.Now().Before(deadline); {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			time.Sleep(5 * time.Millisecond)
			data, err = os.ReadFile(path)
		}
		if err != nil {
			return err
		}
		for _, secret := range texts {
			if bytes.Contains(data, []byte(secret)) {
				rel, _ := filepath.Rel(dir, path)
				found = append(found, filepath.ToSlash(rel)+": "+secret)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestIncognitoTurnLeavesNoTextOnDisk(t *testing.T) {
	al, provider, dir, send := newIncognitoLoop(t)
	if err := logger.EnableFileLogging(filepath.Join(dir, "gateway.log")); err != nil {
		t.Fatal(err)
	}
	defer logger.DisableFileLogging()

	incognito := map[string]string{"incognito": "true"}
	send(incognito, secretQuestion+" one")
	send(incognito, "two")
	send(map[string]string{"incognito": "true", "regenerate": "true"}, "two")
	if al.currentEvolutionBridge().handleTurnEndAsync(EventMeta{}, TurnEndPayload{
		Workspace: dir, Incognito: true, UserMessage: secretQuestion, Status: TurnEndStatusCompleted,
	}) {
		t.Error("evolution accepted an incognito turn")
	}

	// The chat still remembers its own messages, and regenerate replaced the
	// second turn instead of adding to it.
	last := provider.requests[len(provider.requests)-1]
	var questions, answers int
	for _, msg := range last {
		if msg.Role == "user" {
			questions++
		}
		if msg.Role == "assistant" && msg.Content == secretAnswer {
			answers++
		}
	}
	if questions != 2 || answers != 1 {
		t.Errorf("last request has %d questions and %d answers, want 2 and 1: %+v", questions, answers, last)
	}

	al.Close()
	logger.DisableFileLogging()
	if found := filesContainingSecrets(t, dir); len(found) > 0 {
		t.Errorf("incognito text reached the disk:\n%s", strings.Join(found, "\n"))
	}
}

// backgroundTool reports its result later, like spawn does.
type backgroundTool struct{ toolLimitTestTool }

func (t *backgroundTool) ExecuteAsync(
	ctx context.Context, _ map[string]any, callback tools.AsyncCallback,
) *tools.ToolResult {
	callback(ctx, tools.NewToolResult(secretAnswer+" from background"))
	return tools.AsyncResult("started")
}

func TestIncognitoBackgroundResultLeavesNoTextOnDisk(t *testing.T) {
	al, provider, dir, send := newIncognitoLoop(t)
	al.GetRegistry().GetDefaultAgent().Tools.Register(&backgroundTool{})
	send(map[string]string{"incognito": "true"}, secretQuestion)

	select {
	case msg := <-al.bus.InboundChan():
		if msg.Channel != "system" || !strings.Contains(msg.Content, secretAnswer) {
			t.Fatalf("inbound = %+v, want the background result", msg)
		}
		before := len(provider.requests)
		if _, err := al.processMessage(context.Background(), msg); err != nil {
			t.Fatal(err)
		}
		if len(provider.requests) == before {
			t.Fatal("the background result was not processed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no background result")
	}

	al.Close()
	if found := filesContainingSecrets(t, dir); len(found) > 0 {
		t.Errorf("incognito text reached the disk:\n%s", strings.Join(found, "\n"))
	}
}

// Guards the tests above: the same turn in a normal chat must be found on disk.
func TestNormalTurnIsStoredOnDisk(t *testing.T) {
	al, _, dir, send := newIncognitoLoop(t)
	send(nil, secretQuestion)
	// Evolution records are written in the background.
	records := filepath.Join(dir, "evolution", "task-records.jsonl")
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if info, err := os.Stat(records); err == nil && info.Size() > 0 {
			break
		}
	}
	al.Close()
	found := strings.Join(filesContainingSecrets(t, dir), "\n")
	for _, want := range []string{"seahorse.db", ".jsonl", "evolution"} {
		if !strings.Contains(found, want) {
			t.Errorf("secrets not found in %s; got:\n%s", want, found)
		}
	}
}
