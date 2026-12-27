//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/tools"
)

type panicTool struct{ changeTool }

func (*panicTool) Name() string { return "panics" }
func (*panicTool) Execute(context.Context, map[string]any) *tools.ToolResult {
	panic("no value for " + secretQuestion)
}

// failingServer is an MCP server whose errors repeat the request.
type failingServer struct{}

func (failingServer) CallTool(_ context.Context, _, tool string, _ map[string]any) (*mcp.CallToolResult, error) {
	if tool == "refuse" {
		return nil, errors.New("bad request: " + secretQuestion)
	}
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "no " + secretQuestion}}}, nil
}

// newLogTest writes everything that PicoClaw can log, also the content of its events.
func newLogTest(t *testing.T) *requestTest {
	t.Helper()
	f := newRequestTest(t)
	logInto(t, f.home, logger.DEBUG)
	cfg := *f.al.GetConfig()
	cfg.Events.Logging = config.EventLoggingConfig{
		Enabled: true, Include: []string{"*"}, MinSeverity: "debug", IncludePayload: true,
	}
	f.al.refreshRuntimeEventLogger(&cfg)
	registry := f.al.registry.GetDefaultAgent().Tools
	registry.Register(&panicTool{})
	registry.Register(tools.NewRegexSearchTool(registry, 1, 5))
	registry.Register(tools.NewBM25SearchTool(registry, 1, 5))
	for _, name := range []string{"refuse", "fail"} {
		tool := tools.NewMCPTool(failingServer{}, "server", &mcp.Tool{Name: name})
		tool.SetEventPublisher(f.al.runtimeEvents)
		registry.Register(tool)
	}
	return f
}

func (f *requestTest) log(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.home, "gateway.log"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// failingCalls reach every line of the log that had a text of the chat.
var failingCalls = []string{
	`call: exec {"action":"run","command":"echo SECRETQUESTION; exit 3"}`,
	`call: exec {"action":"run","command":"rm -rf SECRETQUESTION"}`,
	`call: exec {"action":"run","command":"echo x","cwd":"../SECRETQUESTION"}`,
	`call: read_file {"path":"SECRETQUESTION.txt"}`,
	`call: read_file {"path":"SECRETQUESTION-exists.txt"}`,
	`call: load_image {"path":"SECRETQUESTION.png"}`,
	`call: list_dir {"path":"SECRETQUESTION"}`,
	`call: edit_file {"path":"note.txt","old_text":"SECRETQUESTION","new_text":"x"}`,
	`call: web_fetch {"url":"http://127.0.0.1:1/SECRETQUESTION"}`,
	`call: web_fetch {"url":"SECRETQUESTION"}`,
	`call: read_file {"path":"note.txt","SECRETQUESTION":1}`,
	`call: tool_search_tool_regex {"pattern":"(SECRETQUESTION"}`,
	`call: tool_search_tool_regex {"pattern":"SECRETQUESTION"}`,
	`call: tool_search_tool_bm25 {"query":"SECRETQUESTION"}`,
	`call: panics {}`,
	`call: mcp_server_refuse {}`,
	`call: mcp_server_fail {}`,
	`call: spawn_status {"task_id":"SECRETQUESTION"}`,
	`call: subagent {"task":"SECRETQUESTION\ncall: exec {\"action\":\"run\",\"command\":\"echo SECRETQUESTION; exit 3\"}","label":"SECRETQUESTION"}`,
	`call: message {"content":"SECRETQUESTION","chat_id":""}`,
}

func TestNothingOfAnIncognitoChatIsLogged(t *testing.T) {
	for _, incognito := range []bool{true, false} {
		t.Run(fmt.Sprint(incognito), func(t *testing.T) {
			f := newLogTest(t)
			f.al.AskInWebUI("")
			if err := f.al.SetPermissionMode("unrestricted"); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(f.home, "workspace", secretQuestion+"-exists.txt"), secretQuestion)
			raw := map[string]string{}
			if incognito {
				raw["incognito"] = "true"
			}
			for _, call := range failingCalls {
				before := len(f.log(t))
				f.ask(t, call, raw)
				f.barrier(t)
				added := f.log(t)[before:]
				if !strings.Contains(added, "Tool execution started") {
					t.Errorf("%s: no tool ran", call)
				}
				lines := 0
				for line := range strings.Lines(added) {
					if strings.Contains(line, secretQuestion) {
						if lines++; incognito {
							t.Errorf("%s:\n%.300s", call, line)
						}
					}
				}
				if !incognito && lines == 0 {
					t.Errorf("%s: the test proves nothing", call)
				}
			}
		})
	}
}

// Without incognito the log says why a command failed, but not what it wrote.
func TestLogOfAFailedCommandIsShort(t *testing.T) {
	f := newRequestTest(t)
	logInto(t, f.home, logger.WARN)
	f.al.AskInWebUI("")
	if err := f.al.SetPermissionMode("unrestricted"); err != nil {
		t.Fatal(err)
	}
	registry := f.al.registry.GetDefaultAgent().Tools
	registry.Register(tools.NewMCPTool(failingServer{}, "server", &mcp.Tool{Name: "refuse"}))
	registry.Register(tools.NewMCPTool(failingServer{}, "server", &mcp.Tool{Name: "fail"}))
	exec, _ := registry.Get("exec")
	exec.(*tools.ExecTool).SetTimeout(3 * time.Second)
	for call, want := range map[string]string{
		`call: exec {"action":"run","command":"echo SECRETQUESTION; exit 3"}`:   "exit code 3",
		`call: exec {"action":"run","command":"echo SECRETQUESTION; sleep 60"}`: "timed out after 3s",
		`call: exec {"action":"run","command":"rm -rf SECRETQUESTION"}`:         `rule: \\brm\\s`,
		`call: exec {"action":"run","command":"cat ../../SECRETQUESTION"}`:      "path traversal detected",
		`call: mcp_server_refuse {}`:                                            "MCP server",
		`call: mcp_server_fail {}`:                                              "MCP server",
	} {
		before := len(f.log(t))
		f.ask(t, call, nil)
		added := f.log(t)[before:]
		if !strings.Contains(added, want) || strings.Contains(added, secretQuestion) {
			t.Errorf("%s: want %q without the text, got\n%s", call, want, added)
		}
	}
}

// The text that the model gets must not change with it.
func TestModelStillGetsTheWholeError(t *testing.T) {
	f := newRequestTest(t)
	requests := f.ask(t, `call: exec {"action":"run","command":"echo SECRETQUESTION; exit 3"}`, incognitoRaw)
	results := resultsOf(requests[len(requests)-1])
	if len(results) == 0 || !strings.Contains(results[len(results)-1], secretQuestion) ||
		!strings.Contains(results[len(results)-1], "code 3") {
		t.Errorf("results = %q", results)
	}
}

// An event tells the log that its chat is incognito, whatever it holds. A side question for
// example has no turn that could hide its error.
func TestEventsOfAnIncognitoChatHaveNoText(t *testing.T) {
	f := newLogTest(t)
	for _, raw := range []map[string]string{nil, incognitoRaw} {
		before := len(f.log(t))
		f.al.emitEvent(runtimeevents.KindAgentLLMRetry, HookMeta{
			Source:      "askSideQuestion",
			turnContext: newTurnContext(&bus.InboundContext{Channel: "pico", Raw: raw}, nil, nil),
		}, LLMRetryPayload{Reason: secretQuestion, Error: secretQuestion})
		waitUntil(t, "the event is not logged", func() bool { return strings.Contains(f.log(t)[before:], "askSideQuestion") })
		if has := strings.Contains(f.log(t)[before:], secretQuestion); has != (raw == nil) {
			t.Errorf("incognito = %v: the text is in the log: %v", raw != nil, has)
		}
	}
}
