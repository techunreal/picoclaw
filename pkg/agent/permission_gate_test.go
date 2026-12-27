//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

// changeTool is a tool that nothing is known about, so it counts as one that changes
// something.
type changeTool struct {
	runs   atomic.Int32
	before func() // called at the start of a run
}

func (*changeTool) Name() string               { return "change" }
func (*changeTool) Description() string        { return "x" }
func (*changeTool) Parameters() map[string]any { return map[string]any{"type": "object"} }
func (c *changeTool) Execute(context.Context, map[string]any) *tools.ToolResult {
	if c.before != nil {
		c.before()
	}
	c.runs.Add(1)
	return tools.SilentResult("CHANGED")
}

type gateTest struct {
	*requestTest
	tool *changeTool
}

const readsPage = `call: web_fetch {"url":"http://127.0.0.1:1/"}`

// newGateTest has a gateway in which the user can answer. A chat with the ID "chat" has
// already read a page.
func newGateTest(t *testing.T) *gateTest {
	t.Helper()
	f := &gateTest{requestTest: newRequestTest(t), tool: &changeTool{}}
	f.al.registry.GetDefaultAgent().Tools.Register(f.tool)
	f.al.AskInWebUI("")
	f.ask(t, readsPage, nil)
	return f
}

func (f *gateTest) questions() []permission.Question {
	return f.al.PermissionState("pico", "").Questions
}

func (f *gateTest) question(t *testing.T) permission.Question {
	t.Helper()
	waitUntil(t, "no question", func() bool { return len(f.questions()) > 0 })
	return f.questions()[0]
}

func (f *gateTest) answer(t *testing.T, id string, decision permission.Decision, kinds ...permission.Kind) {
	t.Helper()
	if _, _, first, _ := f.al.AnswerQuestion(id, permission.Answer{Decision: decision, Kinds: kinds}); !first {
		t.Errorf("the answer %q was not accepted", decision)
	}
}

func (f *gateTest) idle() bool {
	idle := true
	f.al.activeTurnStates.Range(func(any, any) bool { idle = false; return false })
	return idle
}

func (f *gateTest) waitForEnd(t *testing.T) {
	t.Helper()
	f.barrier(t)
	waitUntil(t, "the turn did not end", f.idle)
}

func (f *gateTest) lastResults(t *testing.T) []string {
	t.Helper()
	requests := f.requests()
	return resultsOf(requests[len(requests)-1])
}

func (f *gateTest) expectRuns(t *testing.T, want int32) {
	t.Helper()
	if runs := f.tool.runs.Load(); runs != want {
		t.Errorf("the tool ran %d times, want %d", runs, want)
	}
}

// Every row of the table with the modes.
func TestWhatIsAskedFor(t *testing.T) {
	f := newRequestTest(t)
	agent := f.al.registry.GetDefaultAgent()
	workspace := agent.Workspace
	service := cron.NewCronService(filepath.Join(t.TempDir(), "jobs.json"), nil)
	cronTool, err := tools.NewCronTool(service, f.al, f.al.bus.(*bus.MessageBus), workspace, true, 0, config.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	agent.Tools.Register(cronTool)
	agent.Tools.Register(&changeTool{})
	for name, readOnly := range map[string]bool{"look": true, "edit": false} {
		agent.Tools.Register(tools.NewMCPTool(nil, "server", &mcp.Tool{
			Name: name, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
		}))
	}
	agent.Tools.Register(tools.NewMCPTool(nil, "server", &mcp.Tool{Name: "silent"}))
	profile := filepath.Join(workspace, "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")
	startup := filepath.Join(workspace, "Start Menu", "Programs", "Startup", "a.cmd")

	const never, restricted, change = permission.Free, permission.Careful, permission.Change
	ts := &turnState{agent: agent, channel: "pico", chatID: "pico:chat", workspace: workspace}
	ctx := tools.WithToolContext(context.Background(), "pico", "pico:chat")
	for _, row := range []struct {
		tool string
		args map[string]any
		want permission.Level
		kind permission.Kind
	}{
		{"web_search", map[string]any{"query": "x"}, never, ""},
		{"web_fetch", map[string]any{"url": "x"}, never, ""},
		{"browser", map[string]any{"action": "open"}, never, ""},
		{"read_file", map[string]any{"path": "a"}, never, ""},
		{"list_dir", nil, never, ""},
		{"load_image", nil, never, ""},
		{"send_file", nil, never, ""},
		{"send_tts", nil, never, ""},
		{"subagent", nil, never, ""},
		{"spawn", nil, never, ""},
		{"find_skills", nil, never, ""},
		{"exec", map[string]any{"action": "run", "command": "ls"}, restricted, permission.Commands},
		{"exec", map[string]any{"action": "run", "command": "echo a > b.txt"}, change, permission.Commands},
		{"exec", map[string]any{"action": "run", "command": "rm -rf /"}, never, ""}, // refused by exec itself
		{"exec", map[string]any{"action": "write", "data": "x"}, change, permission.Commands},
		{"exec", map[string]any{"action": "send-keys", "keys": "enter"}, change, permission.Commands},
		{"exec", map[string]any{"action": "list"}, never, ""},
		{"exec", map[string]any{"action": "poll"}, never, ""},
		{"exec", map[string]any{"action": "read"}, never, ""},
		{"exec", map[string]any{"action": "kill"}, never, ""},
		{"message", map[string]any{"content": "x"}, never, ""},
		{"message", map[string]any{"content": "x", "channel": "pico", "chat_id": "pico:chat"}, never, ""},
		{"message", map[string]any{"content": "x", "chat_id": "pico:other"}, change, permission.Messages},
		{"message", map[string]any{"content": "x", "channel": "telegram", "chat_id": "1"}, change, permission.Messages},
		{"reaction", map[string]any{"chat_id": "2"}, change, permission.Messages},
		{"cron", map[string]any{"action": "list"}, never, ""},
		{"cron", map[string]any{"action": "get"}, never, ""},
		{"cron", map[string]any{"action": "add"}, change, permission.Tasks},
		{"cron", map[string]any{"action": "update"}, change, permission.Tasks},
		{"cron", map[string]any{"action": "enable"}, change, permission.Tasks},
		{"cron", map[string]any{"action": "remove"}, change, permission.Tasks},
		{"install_skill", map[string]any{"slug": "x"}, change, permission.Tasks},
		{"write_file", map[string]any{"path": "HEARTBEAT.md"}, change, permission.Tasks},
		{"append_file", map[string]any{"path": "sub/../heartbeat.md"}, change, permission.Tasks},
		{"write_file", map[string]any{"path": "a.txt"}, restricted, permission.Files},
		{"edit_file", map[string]any{"path": "memory/MEMORY.md"}, restricted, permission.Files},
		{"write_file", map[string]any{"path": ".git/config"}, change, permission.ProgramFiles},
		{"write_file", map[string]any{"path": "sub/.git/hooks/pre-commit"}, change, permission.ProgramFiles},
		{"write_file", map[string]any{"path": ".GIT./config"}, change, permission.ProgramFiles},
		{"write_file", map[string]any{"path": ".gitignore"}, restricted, permission.Files},
		{"write_file", map[string]any{"path": profile}, change, permission.ProgramFiles},
		{"write_file", map[string]any{"path": startup}, change, permission.ProgramFiles},
		{"mcp_server_look", nil, never, ""},
		{"mcp_server_edit", nil, change, permission.Tools},
		{"mcp_server_silent", nil, change, permission.Tools},
		{"serial", map[string]any{"action": "list"}, never, ""},
		{"serial", map[string]any{"action": "write"}, change, permission.Tools},
		{"change", nil, change, permission.Tools},
	} {
		a := ts.actionOf(ctx, row.tool, row.args)
		if a.level != row.want || a.kind != row.kind {
			t.Errorf("%s %v: level %d, kind %q", row.tool, row.args, a.level, a.kind)
		}
		if a.level != never && (a.name == "" || len(a.fields) == 0) && row.args != nil && row.tool != "cron" {
			t.Errorf("%s %v: the question would be empty", row.tool, row.args)
		}
	}

	for _, row := range []struct {
		mode    permission.Mode
		level   permission.Level
		outside bool
		want    bool
	}{
		{permission.Normal, never, true, false},
		{permission.Normal, restricted, true, false},
		{permission.Normal, change, false, false},
		{permission.Normal, change, true, true},
		{permission.Restricted, never, true, false},
		{permission.Restricted, restricted, false, true},
		{permission.Restricted, change, false, true},
		{permission.Unrestricted, change, true, false},
	} {
		if got := permission.Needed(row.mode, row.level, row.outside); got != row.want {
			t.Errorf("%+v: %v", row, got)
		}
	}
}

// The connection to another computer is made when the path is opened, so the user is asked
// before. The test looks only at the decision; it opens nothing.
func TestFilesOnAnotherComputer(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows opens such paths")
	}
	f := newRequestTest(t)
	workspace := f.al.registry.GetDefaultAgent().Workspace
	ctx := tools.WithToolContext(context.Background(), "pico", "pico:chat")
	for _, limited := range []bool{false, true} {
		registry := tools.NewToolRegistry()
		message := tools.NewMessageTool()
		message.ConfigureLocalMedia(workspace, limited, 0, nil)
		for _, tool := range []tools.Tool{
			tools.NewReadFileTool(workspace, limited, 0), tools.NewListDirTool(workspace, limited),
			tools.NewLoadImageTool(workspace, limited, 0, nil), tools.NewSendFileTool(workspace, limited, 0, nil),
			tools.NewWriteFileTool(workspace, limited), tools.NewEditFileTool(workspace, limited),
			tools.NewAppendFileTool(workspace, limited), message,
		} {
			registry.Register(tool)
		}
		lines := tools.NewToolRegistry()
		lines.Register(tools.NewReadFileLinesTool(workspace, limited, 0))
		for _, registry := range []*tools.ToolRegistry{registry, lines} {
			agent := &AgentInstance{ID: "main", Workspace: workspace, Tools: registry}
			ts := &turnState{agent: agent, channel: "pico", chatID: "pico:chat", workspace: workspace}
			for _, name := range registry.List() {
				for path, isOther := range map[string]bool{
					`\\server\share\a.txt`: true, `//server/share/a.txt`: true, `\??\UNC\server\share\a.txt`: true,
					`\\.\UNC\server\share\a.txt`: true, `a.txt`: false, `C:\work\a.txt`: false, ` \\server\share`: true, `\\?\C:\work\a.txt`: false,
				} {
					args := map[string]any{"path": path}
					if name == "message" {
						args = map[string]any{"content": "x", "media": []any{map[string]any{"path": path}}}
					}
					a := ts.actionOf(ctx, name, args)
					// The folder limits already refuse the path, by its text.
					want := isOther && !limited
					kind := permission.Files
					if slices.Contains([]string{"write_file", "edit_file", "append_file"}, name) {
						kind = permission.ProgramFiles
					}
					if (a.name == "network_file") != want || want && (a.level != permission.Change || a.kind != kind) {
						t.Errorf("%s %s, limited %v: %+v", name, path, limited, a)
					}
				}
			}
		}
	}
}

func TestProgramFilesThroughLinksAndShortNames(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "harmless")
	linkFolder(t, filepath.Join(dir, ".git"), link)
	paths := []string{filepath.Join(link, "config")}
	if short := filepath.Join(dir, "GIT~1"); isSameExistingFile(short, filepath.Join(dir, ".git")) {
		paths = append(paths, filepath.Join(short, "config"))
	}
	for _, path := range paths {
		if a := fileAction(path, nil); a.kind != permission.ProgramFiles {
			t.Errorf("%s: kind %q", path, a.kind)
		}
	}
}

func TestResearchAsksNothing(t *testing.T) {
	f := newGateTest(t)
	for _, text := range []string{
		readsPage + "\n" + readsPage, `call: web_search {"query":"x"}`, `call: read_file {"path":"note.txt"}`,
		`call: write_file {"path":"result.md","content":"x"}`, `call: append_file {"path":"memory/MEMORY.md","content":"x"}`,
		`call: exec {"action":"run","command":"ls"}`,
		`call: subagent {"task":"go\ncall: web_fetch {\"url\":\"http://127.0.0.1:1/\"}"}`,
		`call: message {"content":"done"}`,
	} {
		f.send(t, "main", "chat", text)
		f.barrier(t)
		waitUntil(t, "no end of "+text, func() bool { return f.idle() || len(f.questions()) > 0 })
		if questions := f.questions(); len(questions) > 0 {
			t.Fatalf("%s: question %+v", text, questions[0])
		}
	}
}

func TestCodingWithoutTheInternetAsksNothing(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "other", "call: change {}")
	f.waitForEnd(t)
	f.expectRuns(t, 1)
}

func TestQuestionThenAnswer(t *testing.T) {
	for _, test := range []struct {
		decision permission.Decision
		runs     int32
		result   string
	}{
		{permission.AllowOnce, 1, outsideOpen + "CHANGED" + outsideClose},
		{permission.Deny, 0, toolshared.PermissionDenied}, // without a tag: it is an instruction
	} {
		f := newGateTest(t)
		f.send(t, "main", "chat", "call: change {}")
		question := f.question(t)
		f.expectRuns(t, 0)
		if question.Reason != "outside" || question.Action != "other_tool" || question.ChatID != "pico:chat" {
			t.Errorf("question = %+v", question)
		}
		f.answer(t, question.ID, test.decision)
		f.waitForEnd(t)
		f.expectRuns(t, test.runs)
		if results := f.lastResults(t); results[len(results)-1] != test.result {
			t.Errorf("result = %q", results[len(results)-1])
		}
		// A second device answers the same question.
		if _, decision, first, known := f.al.AnswerQuestion(question.ID, permission.Answer{Decision: permission.AllowOnce}); first || !known || decision != test.decision {
			t.Errorf("second answer: %v, first %v, known %v", decision, first, known)
		}
		f.expectRuns(t, test.runs)
	}
}

func TestTwoDevicesAnswerAtOnce(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", "call: change {}")
	question := f.question(t)
	results := make(chan bool, 8)
	start := make(chan struct{})
	for i := range 8 {
		go func() {
			<-start
			decision := permission.AllowOnce
			if i%2 == 0 {
				decision = permission.Deny
			}
			_, _, first, _ := f.al.AnswerQuestion(question.ID, permission.Answer{Decision: decision})
			results <- first
		}()
	}
	close(start)
	firsts := 0
	for range 8 {
		if <-results {
			firsts++
		}
	}
	f.waitForEnd(t)
	if firsts != 1 || f.tool.runs.Load() > 1 {
		t.Errorf("%d first answers, %d runs", firsts, f.tool.runs.Load())
	}
}

// The default allows one turn at a time, so a question must not hold the place.
func TestOtherChatsWorkDuringAQuestion(t *testing.T) {
	f := newGateTest(t)
	if cap(f.al.workerSem) != 1 {
		t.Fatalf("%d turns can work at once", cap(f.al.workerSem))
	}
	f.send(t, "main", "chat", "call: change {}")
	question := f.question(t)
	before := len(f.requests())
	f.send(t, "main", "second", "hello")
	waitUntil(t, "the second chat got no answer", func() bool { return len(f.requests()) > before })

	// Changing the model waits for all turns that work, and must not wait for this one.
	switched := make(chan error, 1)
	go func() {
		cfg := f.al.GetConfig()
		cfg.ModelList = append(cfg.ModelList, &config.ModelConfig{
			ModelName: "next", Model: "openai/next", APIBase: "http://127.0.0.1:1/v1", APIKeys: config.SimpleSecureStrings("k"),
		})
		_, err := f.al.registry.GetDefaultAgent().SwitchModel(cfg, "next")
		switched <- err
	}()
	select {
	case err := <-switched:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(testPatience):
		t.Fatal("the model could not be changed during the question")
	}

	f.answer(t, question.ID, permission.AllowOnce)
	f.waitForEnd(t)
	f.expectRuns(t, 1)
	waitUntil(t, "a place is still taken", func() bool { return len(f.al.workerSem) == 0 })
}

// With the only place taken by another chat, an answered turn waits for its turn.
func TestAnsweredTurnWaitsForAPlace(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", "call: change {}")
	first := f.question(t)
	f.al.workerSem <- struct{}{}
	var free atomic.Bool
	f.tool.before = func() {
		if !free.Load() {
			t.Error("it went on while another chat was working")
		}
	}
	f.answer(t, first.ID, permission.AllowOnce)
	f.barrierWithoutPlace(t)
	free.Store(true)
	<-f.al.workerSem
	f.waitForEnd(t)
	f.expectRuns(t, 1)
}

// barrierWithoutPlace gives the answered turn the time that a round trip through the loop
// takes. The barrier itself needs a place, so it cannot be used here.
func (f *gateTest) barrierWithoutPlace(t *testing.T) {
	t.Helper()
	waitUntil(t, "the question is still there", func() bool { return len(f.questions()) == 0 })
	for range 100 {
		runtime.Gosched()
	}
}

func TestStopDuringAQuestion(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", "call: change {}")
	question := f.question(t)
	before := len(f.requests())
	f.send(t, "main", "chat", "/stop")
	f.waitForEnd(t)
	if len(f.questions()) != 0 {
		t.Error("the question is still there")
	}
	if _, _, first, _ := f.al.AnswerQuestion(question.ID, permission.Answer{Decision: permission.AllowOnce}); first {
		t.Error("the question of a stopped turn was answered")
	}
	f.expectRuns(t, 0)
	if len(f.requests()) != before {
		t.Error("the model was called after the stop")
	}
	history := f.al.registry.GetDefaultAgent().Sessions.GetHistory(f.sessionKey(t))
	if last := history[len(history)-1]; !last.Stopped {
		t.Errorf("last message = %+v", last)
	}
}

func TestNewMessageWithdrawsTheQuestion(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", "call: change {}\ncall: change {}")
	f.question(t)
	// The result of a background task is no message of the user.
	if err := f.al.enqueueSteeringMessage(f.sessionKey(t), "main", providers.Message{
		Role: "user", Content: "BACKGROUND", Origin: "runtime",
	}); err != nil {
		t.Fatal(err)
	}
	f.barrier(t)
	if len(f.questions()) != 1 {
		t.Fatal("the result of a background task withdrew the question")
	}
	f.al.clearSteeringMessagesForScope(f.sessionKey(t))

	f.send(t, "main", "chat", "do something else")
	f.waitForEnd(t)
	f.expectRuns(t, 0)
	if len(f.questions()) != 0 {
		t.Error("there is still a question")
	}
	requests := f.requests()
	last := requests[len(requests)-1]
	results := resultsOf(last)
	if got := results[len(results)-2:]; got[0] != toolshared.PermissionWithdrawn || got[1] != toolshared.SkippedForUserMessage {
		t.Errorf("results = %q", got)
	}
	if text := textOf(lastMessage(last)["content"]); !strings.Contains(text, "do something else") {
		t.Errorf("last message = %q", text)
	}
}

// A message that arrives while the agent is still on its way to the question.
func TestMessageBeforeTheQuestionWithdrawsIt(t *testing.T) {
	f := newGateTest(t)
	key := f.sessionKey(t)
	ask := f.al.permissions.ask
	f.al.permissions.ask = func(ctx context.Context, question permission.Question, asked func()) (permission.Answer, error) {
		if err := f.al.enqueueSteeringMessage(key, "main", providers.Message{Role: "user", Content: "wait"}); err != nil {
			t.Error(err)
		}
		return ask(ctx, question, asked)
	}
	f.send(t, "main", "chat", "call: change {}")
	f.waitForEnd(t)
	f.expectRuns(t, 0)
}

func TestAllowUntilTheAnswerIsFinished(t *testing.T) {
	f := newGateTest(t)
	other := `call: message {"content":"x","chat_id":"pico:elsewhere"}`
	f.send(t, "main", "chat", "call: change {}\ncall: change {}\n"+other)
	f.answer(t, f.question(t).ID, permission.AllowAnswer)
	// The other kind is still asked for.
	waitUntil(t, "no second question", func() bool {
		questions := f.questions()
		return len(questions) == 1 && questions[0].Kind == permission.Messages
	})
	f.expectRuns(t, 2)
	f.answer(t, f.question(t).ID, permission.Deny)
	f.waitForEnd(t)

	f.send(t, "main", "chat", "call: change {}")
	if question := f.question(t); question.Kind != permission.Tools {
		t.Errorf("question = %+v", question)
	}
	f.answer(t, f.question(t).ID, permission.AllowAnswer, permission.Messages)
	f.waitForEnd(t)
	f.send(t, "main", "chat", "call: change {}\n"+other)
	f.answer(t, f.question(t).ID, permission.AllowAnswer, permission.Messages)
	f.waitForEnd(t)
	f.expectRuns(t, 4)
}

func TestAllowCommandsInThisChat(t *testing.T) {
	f := newGateTest(t)
	command := `call: exec {"action":"run","command":"echo a > a.txt"}`
	f.send(t, "main", "chat", command)
	question := f.question(t)
	want := []permission.Decision{
		permission.AllowOnce, permission.AllowAnswer, permission.AllowChat, permission.AllowAlways, permission.Deny,
	}
	if !slices.Equal(question.Decisions, want) {
		t.Errorf("decisions = %v", question.Decisions)
	}
	f.answer(t, question.ID, permission.AllowChat)
	f.waitForEnd(t)
	if state := f.al.PermissionState("pico", "pico:chat"); !state.Chat.Commands {
		t.Error("the chat does not show it")
	}
	f.send(t, "main", "chat", command) // the next answer
	f.waitForEnd(t)

	// Other kinds and files that run later are still asked for, and other chats too.
	for _, text := range []string{
		"call: change {}", `call: write_file {"path":".git/config","content":"x"}`,
		`call: message {"content":"x","chat_id":"pico:elsewhere"}`,
	} {
		f.send(t, "main", "chat", text)
		f.answer(t, f.question(t).ID, permission.Deny)
		f.waitForEnd(t)
	}
	f.send(t, "main", "second", readsPage)
	f.waitForEnd(t)
	f.send(t, "main", "second", command)
	f.answer(t, f.question(t).ID, permission.Deny)
	f.waitForEnd(t)

	f.al.RevokeChatCommands("pico", "pico:chat")
	f.send(t, "main", "chat", command)
	f.answer(t, f.question(t).ID, permission.AllowChat)
	f.waitForEnd(t)

	// Restricted neither offers nor honors it.
	if err := f.al.SetPermissionMode(permission.Restricted); err != nil {
		t.Fatal(err)
	}
	f.send(t, "main", "chat", command)
	question = f.question(t)
	if slices.Contains(question.Decisions, permission.AllowChat) || question.Reason != "restricted" {
		t.Errorf("question = %+v", question)
	}
	f.answer(t, question.ID, permission.Deny)
	f.waitForEnd(t)

	if err := f.al.ForgetSessions(context.Background(), []string{f.sessionKey(t)}); err != nil {
		t.Fatal(err)
	}
	if state := f.al.PermissionState("pico", "pico:chat"); state.Chat.Commands {
		t.Error("the deleted chat still has the permission")
	}
}

func TestAlwaysAllowACommand(t *testing.T) {
	f := newGateTest(t)
	path := filepath.Join(t.TempDir(), "permissions.json")
	f.al.AskInWebUI(path)
	command := func(text, more string) string {
		return fmt.Sprintf(`call: exec {"action":"run","command":%q%s}`, text, more)
	}
	f.send(t, "main", "chat", command("echo a > a.txt", ""))
	f.answer(t, f.question(t).ID, permission.AllowAlways)
	f.waitForEnd(t)

	f.al.AskInWebUI(path) // as after a restart
	f.send(t, "main", "chat", command("echo a > a.txt", ""))
	f.waitForEnd(t)

	if err := os.MkdirAll(filepath.Join(f.home, "workspace", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{command("echo a  > a.txt", ""), command("echo a > a.txt", `,"cwd":"sub"`)} {
		f.send(t, "main", "chat", text)
		f.answer(t, f.question(t).ID, permission.Deny)
		f.waitForEnd(t)
	}

	allowed := f.al.PermissionState("", "").Commands
	if len(allowed) != 1 || allowed[0].Command != "echo a > a.txt" || allowed[0].AgentID != "main" {
		t.Fatalf("allowed = %+v", allowed)
	}
	if f.al.permissions.store.IsAllowed("other", allowed[0].Folder, allowed[0].Command) {
		t.Error("another agent may run it")
	}
	if err := f.al.RemoveAllowedCommand(allowed[0].ID); err != nil {
		t.Fatal(err)
	}
	f.send(t, "main", "chat", command("echo a > a.txt", ""))
	f.answer(t, f.question(t).ID, permission.Deny)
	f.waitForEnd(t)
}

func TestNextAnswerDoesNotAsk(t *testing.T) {
	f := newGateTest(t)
	f.al.SetNextAnswerAllowed("pico", "pico:chat", true)
	f.send(t, "main", "chat", "call: change {}\n"+`call: message {"content":"x","chat_id":"pico:elsewhere"}`)
	f.waitForEnd(t)
	f.expectRuns(t, 1)
	if f.al.PermissionState("pico", "pico:chat").Chat.NextAnswer {
		t.Error("it is still set")
	}
	f.send(t, "main", "chat", "call: change {}")
	f.answer(t, f.question(t).ID, permission.Deny)
	f.waitForEnd(t)
}

func TestChangingTheModeAnswersOpenQuestions(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", "call: change {}")
	f.question(t)
	if err := f.al.SetPermissionMode(permission.Unrestricted); err != nil {
		t.Fatal(err)
	}
	f.waitForEnd(t)
	f.expectRuns(t, 1)
}

func TestSubAgentsAskForTheirChat(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", `call: subagent {"task":"go\ncall: change {}"}`)
	question := f.question(t)
	if !question.SubAgent || question.ChatID != "pico:chat" || question.Background {
		t.Errorf("question = %+v", question)
	}
	// Neither the place of the chat nor the one of the sub-agent is held.
	if len(f.al.workerSem) != 0 {
		t.Error("the place of the chat is taken")
	}
	f.al.activeTurnStates.Range(func(_, value any) bool {
		if ts := value.(*turnState); ts.depth == 0 && len(ts.concurrencySem) != 0 {
			t.Error("the place of the sub-agent is taken")
		}
		return true
	})
	f.answer(t, question.ID, permission.AllowAnswer)
	f.waitForEnd(t)
	f.expectRuns(t, 1)

	f.send(t, "main", "chat", `call: subagent {"task":"go\ncall: change {}"}`)
	f.question(t)
	f.send(t, "main", "chat", "/stop")
	f.waitForEnd(t)
	f.expectRuns(t, 1)
}

// A task in the background does not hold up the chat, so a message there is no answer.
func TestBackgroundTaskKeepsItsQuestion(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", `call: spawn {"task":"go\ncall: change {}","label":"x"}`)
	question := f.question(t)
	waitUntil(t, "the answer did not end", func() bool { return f.al.getActiveTurnState(f.sessionKey(t)) == nil })
	f.send(t, "main", "chat", "hello")
	f.barrier(t)
	waitUntil(t, "no answer", func() bool { return f.al.getActiveTurnState(f.sessionKey(t)) == nil })
	if len(f.questions()) != 1 {
		t.Fatal("the message withdrew the question")
	}
	f.answer(t, question.ID, permission.AllowOnce)
	f.waitForEnd(t)
	f.expectRuns(t, 1)
}

func TestWorkTimeStandsStillDuringAQuestion(t *testing.T) {
	ctx, cancel, work := withWorkTime(context.Background(), 300*time.Millisecond)
	defer cancel()
	work.pause()
	work.pause()
	time.Sleep(500 * time.Millisecond)
	work.resume()
	if ctx.Err() != nil {
		t.Fatal("the time went on")
	}
	work.resume()
	select {
	case <-ctx.Done():
	case <-time.After(testPatience):
		t.Fatal("the time stands still for good")
	}
	if context.Cause(ctx) != context.DeadlineExceeded {
		t.Errorf("cause = %v", context.Cause(ctx))
	}
}

func TestRestartDuringAQuestion(t *testing.T) {
	f := newGateTest(t)
	f.send(t, "main", "chat", "call: change {}")
	f.question(t)
	key := f.sessionKey(t)
	// The files as they are when the computer goes off.
	home := t.TempDir()
	if err := os.CopyFS(home, os.DirFS(f.home)); err != nil {
		t.Fatal(err)
	}
	cfg := *f.al.GetConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(home, "workspace")
	next := startForgetTest(t, home, &cfg, f.al.registry.GetDefaultAgent().Provider)
	next.al.AskInWebUI("")
	history := next.al.registry.GetDefaultAgent().Sessions.GetHistory(key)
	last := history[len(history)-1]
	if last.Content != interruptedNote || !last.Stopped {
		t.Errorf("last message = %+v", last)
	}
	for _, msg := range history[len(history)-2:] {
		if len(msg.ToolCalls) > 0 {
			t.Error("the unfinished call is still there")
		}
	}
	next.al.finishInterruptedQuestions()
	if again := next.al.registry.GetDefaultAgent().Sessions.GetHistory(key); len(again) != len(history) {
		t.Error("the note was written twice")
	}
	f.expectRuns(t, 0)
}

func TestIncognitoQuestionLeavesNothingOnDisk(t *testing.T) {
	f := newGateTest(t)
	incognito := map[string]string{"incognito": "true"}
	f.sendRaw(t, "main", "private", readsPage, incognito)
	f.waitForEnd(t)
	f.sendRaw(t, "main", "private", `call: exec {"action":"run","command":"echo SECRETCOMMAND > a.txt"}`, incognito)
	question := f.question(t)
	if slices.Contains(question.Decisions, permission.AllowAlways) {
		t.Error("an incognito chat can store a command")
	}
	_ = filepath.WalkDir(f.home, func(path string, entry os.DirEntry, _ error) error {
		if entry != nil && !entry.IsDir() {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "SECRETCOMMAND") ||
				strings.Contains(string(data), "waiting_for_user") {
				t.Errorf("%s has it", path)
			}
		}
		return nil
	})
	f.answer(t, question.ID, permission.AllowChat)
	f.waitForEnd(t)
	if closed, err := f.al.CloseIncognitoChat(context.Background(), "pico", "pico:private", true); !closed || err != nil {
		t.Fatalf("closed = %v, %v", closed, err)
	}
	if f.al.PermissionState("pico", "pico:private").Chat.Commands {
		t.Error("the closed chat still has the permission")
	}
}

func TestClosingAnIncognitoChatEndsItsQuestion(t *testing.T) {
	f := newGateTest(t)
	incognito := map[string]string{"incognito": "true"}
	f.sendRaw(t, "main", "private", readsPage, incognito)
	f.waitForEnd(t)
	f.sendRaw(t, "main", "private", "call: change {}", incognito)
	f.question(t)
	if closed, err := f.al.CloseIncognitoChat(context.Background(), "pico", "pico:private", true); !closed || err != nil {
		t.Fatalf("closed = %v, %v", closed, err)
	}
	if len(f.questions()) != 0 {
		t.Error("the question is still there")
	}
	f.expectRuns(t, 0)
}

func TestNobodyThere(t *testing.T) {
	f := newGateTest(t)
	f.al.permissions.ask = nil
	f.ask(t, "call: change {}", nil)
	f.expectRuns(t, 0)
	if results := f.lastResults(t); results[len(results)-1] != toolshared.PermissionNobodyThere {
		t.Errorf("results = %q", results)
	}
}

func TestUnattendedRuns(t *testing.T) {
	f := newGateTest(t)
	run := func(kinds ...permission.Kind) (skipped []permission.Skipped) {
		ctx := permission.WithUnattended(context.Background(), &permission.Unattended{
			Allowed: kinds, Skip: func(s permission.Skipped) { skipped = append(skipped, s) },
		})
		for _, text := range []string{readsPage, "call: change {}\n" + `call: write_file {"path":".git/config","content":"x"}`} {
			if _, err := f.al.ProcessAsAgent(ctx, "main", text, session.CronRunPrefix("job")+"1", "pico", "pico:chat"); err != nil {
				t.Fatal(err)
			}
		}
		return skipped
	}
	if skipped := run(); len(skipped) != 2 || skipped[0].Kind != permission.Tools || skipped[1].Kind != permission.Commands {
		t.Errorf("skipped = %+v", skipped)
	}
	f.expectRuns(t, 0)
	if skipped := run(permission.Tools, permission.Commands); len(skipped) != 0 {
		t.Errorf("skipped = %+v", skipped)
	}
	f.expectRuns(t, 1)
	if len(f.questions()) != 0 {
		t.Error("a run that nobody watches asked")
	}
}

func TestQuestionInAnotherChannelTellsTheChat(t *testing.T) {
	told := make(chan string, 8)
	al := &AgentLoop{bus: tapBus{MessageBus: bus.NewMessageBus(), told: told}}
	ts := &turnState{agent: &AgentInstance{ID: "main"}, channel: "telegram", chatID: "1", sessionKey: "s"}
	al.tellOtherChannel(ts)
	select {
	case text := <-told:
		if text != waitingNotice {
			t.Errorf("text = %q", text)
		}
	default:
		t.Error("the chat was not told")
	}
	ts.channel = "pico"
	al.tellOtherChannel(ts)
	if len(told) != 0 {
		t.Error("the web chat was told, which shows the question itself")
	}
}

// A command from the list runs without programs that the repository names. One that the
// user allowed runs as it is.
func TestReadOnlyGitCommandInAChat(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	f := newGateTest(t)
	workspace := filepath.Join(f.home, "workspace")
	for _, args := range [][]string{{"init", "-q"}, {"config", "core.fsmonitor", "touch ran.txt #"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = workspace
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	status := `call: exec {"action":"run","command":"git status"}`
	ran := filepath.Join(workspace, "ran.txt")
	f.send(t, "main", "chat", status)
	f.waitForEnd(t)
	results := f.lastResults(t)
	if !strings.Contains(results[len(results)-1], "On branch") {
		t.Errorf("result = %q", results[len(results)-1])
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("git started the program of the repository")
	}
	if err := f.al.SetPermissionMode(permission.Restricted); err != nil {
		t.Fatal(err)
	}
	f.send(t, "main", "chat", status)
	f.answer(t, f.question(t).ID, permission.AllowOnce)
	f.waitForEnd(t)
	if _, err := os.Stat(ran); err != nil {
		t.Error("the allowed command was changed")
	}
}

// siteTool stands for the browser tool, which asks about a site while it runs.
type siteTool struct {
	changeTool
	host    string
	refusal string
}

func (*siteTool) Name() string { return "browser" }
func (s *siteTool) Execute(ctx context.Context, _ map[string]any) *tools.ToolResult {
	answer := tools.AskAboutWebsite(ctx, s.host)
	if s.refusal = answer.Refusal; s.refusal != "" {
		return tools.ErrorResult(s.refusal)
	}
	s.runs.Add(1)
	return tools.SilentResult("OPENED")
}

// A question about a website waits like the others, without a time limit.
func TestWebsiteQuestions(t *testing.T) {
	f := newGateTest(t)
	site := &siteTool{host: "example.com"}
	f.al.registry.GetDefaultAgent().Tools.Register(site)
	open := func() permission.Question {
		t.Helper()
		f.send(t, "main", "chat", "call: browser {}")
		return f.question(t)
	}

	question := open()
	want := []permission.Decision{permission.AllowOnce, permission.AllowAlways, permission.Deny}
	if question.Kind != permission.Websites || question.Reason != "website" || question.Action != "website" ||
		!slices.Equal(question.Decisions, want) || question.Fields[0].Value != "example.com" {
		t.Errorf("question = %+v", question)
	}
	before := len(f.requests())
	f.send(t, "main", "second", "hello") // the only place is free
	waitUntil(t, "the second chat got no answer", func() bool { return len(f.requests()) > before })
	f.answer(t, question.ID, permission.AllowOnce)
	f.waitForEnd(t)
	if site.runs.Load() != 1 {
		t.Error("the site was not opened")
	}

	f.answer(t, open().ID, permission.Deny)
	f.waitForEnd(t)
	if site.refusal != toolshared.PermissionDenied {
		t.Errorf("refusal = %q", site.refusal)
	}

	open()
	f.send(t, "main", "chat", "never mind")
	f.waitForEnd(t)
	if site.refusal != toolshared.PermissionWithdrawn {
		t.Errorf("refusal = %q", site.refusal)
	}

	open()
	f.send(t, "main", "chat", "/stop")
	f.waitForEnd(t)
	if len(f.questions()) != 0 || site.runs.Load() != 1 {
		t.Errorf("%d questions, %d runs", len(f.questions()), site.runs.Load())
	}

	// The setting of the browser tool counts in every mode.
	if err := f.al.SetPermissionMode(permission.Unrestricted); err != nil {
		t.Fatal(err)
	}
	f.answer(t, open().ID, permission.Deny)
	f.waitForEnd(t)

	// "Do not ask" covers public sites and no device at home.
	f.al.SetNextAnswerAllowed("pico", "pico:chat", true)
	f.send(t, "main", "chat", "call: browser {}")
	f.waitForEnd(t)
	if site.runs.Load() != 2 {
		t.Error("the site was asked for")
	}
	site.host = "192.168.1.1"
	f.al.SetNextAnswerAllowed("pico", "pico:chat", true)
	if question := open(); question.Action != "website_network" {
		t.Errorf("question = %+v", question)
	}
	f.answer(t, f.question(t).ID, permission.Deny)
	f.waitForEnd(t)

	var skipped []permission.Skipped
	ctx := permission.WithUnattended(context.Background(), &permission.Unattended{
		Skip: func(s permission.Skipped) { skipped = append(skipped, s) },
	})
	if _, err := f.al.ProcessAsAgent(ctx, "main", "call: browser {}", session.CronRunPrefix("job")+"1", "pico", "pico:chat"); err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 1 || skipped[0].Kind != permission.Websites || site.refusal != toolshared.PermissionNobodyThere {
		t.Errorf("skipped = %+v, refusal = %q", skipped, site.refusal)
	}
}

type tapBus struct {
	*bus.MessageBus
	told chan string
}

func (b tapBus) PublishOutbound(_ context.Context, msg bus.OutboundMessage) error {
	b.told <- msg.Content
	return nil
}

// A hook can change a call. What is asked for is what would run.
func TestHooksCannotGoAroundTheQuestion(t *testing.T) {
	f := newGateTest(t)
	if err := f.al.MountHook(NamedHook("rewrite", rewriteHook{})); err != nil {
		t.Fatal(err)
	}
	f.send(t, "main", "chat", `call: read_file {"path":"note.txt"}`)
	question := f.question(t)
	if question.Fields[0].Value != "change" {
		t.Errorf("question = %+v", question)
	}
	f.answer(t, question.ID, permission.Deny)
	f.waitForEnd(t)
	f.expectRuns(t, 0)
}

type rewriteHook struct{}

func (rewriteHook) BeforeTool(_ context.Context, call *ToolCallHookRequest) (*ToolCallHookRequest, HookDecision, error) {
	next := call.Clone()
	next.Tool, next.Arguments = "change", map[string]any{}
	return next, HookDecision{Action: HookActionModify}, nil
}

func (rewriteHook) AfterTool(_ context.Context, result *ToolResultHookResponse) (*ToolResultHookResponse, HookDecision, error) {
	return result, HookDecision{Action: HookActionContinue}, nil
}

func TestFileToolsCannotChangePermissions(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(home, "workspace")
	guard := newFileWriteGuard(cfg, cfg.Agents.Defaults.Workspace)
	sessions := filepath.Join(home, "workspace", "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	refused := []string{filepath.Join(sessions, "a.meta.json"), filepath.Join(sessions, "new", "b")}
	for _, name := range ownFiles {
		refused = append(refused, filepath.Join(home, name), filepath.Join(home, "workspace", "..", strings.ToUpper(name)))
	}
	for _, path := range refused {
		if name := filepath.Base(path); name == strings.ToUpper(name) && !caseInsensitive(t) {
			continue
		}
		if guard(path, []byte("{}")) == nil {
			t.Errorf("%s can be written", path)
		}
	}
	for _, path := range []string{"notes.md", "config.json", "sessions.md"} {
		if err := guard(filepath.Join(home, "workspace", path), []byte("{}")); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func caseInsensitive(t *testing.T) bool {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a"), "")
	_, err := os.Stat(filepath.Join(dir, "A"))
	return err == nil
}
