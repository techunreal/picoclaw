package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// execWhenPossible runs a command as soon as the agent of the turn has exec.
type execWhenPossible struct{}

func (execWhenPossible) GetDefaultModel() string { return "test-model" }

func (execWhenPossible) Chat(
	_ context.Context, messages []providers.Message, defs []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	if last := messages[len(messages)-1]; last.Role == "tool" {
		return &providers.LLMResponse{Content: "command said: " + last.Content}, nil
	}
	for _, def := range defs {
		if def.Function.Name == "exec" {
			return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
				ID: "1", Type: "function", Name: "exec",
				Arguments: map[string]any{"action": "run", "command": "echo from-exec"},
			}}}, nil
		}
	}
	return &providers.LLMResponse{Content: "only a reminder"}, nil
}

// cronTestBench has the agents main and strong with exec, and low without it.
type cronTestBench struct {
	t       *testing.T
	root    string
	loop    *AgentLoop
	service *cron.CronService
	tool    *tools.CronTool
	bus     *bus.MessageBus
}

func newCronTestBench(t *testing.T) *cronTestBench {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "workspace", "SOUL.md"), "main\n")
	writeTestFile(t, filepath.Join(root, "agents", "low", "AGENT.md"), "---\ntools: [cron, message]\n---\n")
	writeTestFile(t, filepath.Join(root, "agents", "strong", "AGENT.md"), "---\ntools: [cron, exec]\n---\n")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(root, "workspace")
	cfg.Agents.Defaults.ModelName = "test-model"
	cfg.Agents.List = []config.AgentConfig{{ID: "low"}, {ID: "strong"}}
	bench := &cronTestBench{
		t: t, root: root, bus: bus.NewMessageBus(),
		service: cron.NewCronService(filepath.Join(root, "workspace", "cron", "jobs.json"), nil),
	}
	bench.loop = NewAgentLoop(cfg, bench.bus, execWhenPossible{})
	t.Cleanup(bench.loop.Close)
	var err error
	bench.tool, err = tools.NewCronTool(bench.service, bench.loop, bench.bus, cfg.Agents.Defaults.Workspace, true, 0, cfg)
	if err != nil {
		t.Fatal(err)
	}
	bench.loop.RegisterTool(bench.tool)
	return bench
}

// call uses the cron tool as the given agent in the local Web UI.
func (b *cronTestBench) call(agentID string, args map[string]any) *tools.ToolResult {
	b.t.Helper()
	agent, ok := b.loop.GetRegistry().GetAgent(agentID)
	if !ok {
		b.t.Fatalf("no agent %q", agentID)
	}
	ctx := tools.WithToolSessionContext(context.Background(), agent.ID, "session", nil)
	return agent.Tools.ExecuteWithContext(ctx, "cron", args, "pico", "chat", nil)
}

// add schedules a job as the given agent and returns it. An empty agent makes a job
// without an owner, like the Web UI and older versions do.
func (b *cronTestBench) add(agentID, message, command string) *cron.CronJob {
	b.t.Helper()
	if agentID == "" {
		every := int64(3_600_000)
		job, err := b.service.AddJob(message, cron.CronSchedule{Kind: "every", EveryMS: &every}, message, "pico", "chat")
		if err != nil {
			b.t.Fatal(err)
		}
		if command != "" {
			job.Payload.Command = command
			if err := b.service.UpdateJob(job); err != nil {
				b.t.Fatal(err)
			}
		}
		return job
	}
	known := map[string]bool{}
	for _, job := range b.service.ListJobs(true) {
		known[job.ID] = true
	}
	args := map[string]any{"action": "add", "message": message, "every_seconds": float64(3600)}
	if command != "" {
		args["command"] = command
	}
	if result := b.call(agentID, args); result.IsError {
		b.t.Fatalf("%s could not add the job: %s", agentID, result.ForLLM)
	}
	for _, job := range b.service.ListJobs(true) {
		if !known[job.ID] {
			return &job
		}
	}
	b.t.Fatal("the job was not saved")
	return nil
}

func (b *cronTestBench) job(id string) *cron.CronJob {
	b.t.Helper()
	job, ok := b.service.GetJob(id)
	if !ok {
		b.t.Fatalf("job %s is gone", id)
	}
	return job
}

// run executes the saved job and returns what the user sees.
func (b *cronTestBench) run(id string) string {
	b.t.Helper()
	if result := b.tool.ExecuteJob(context.Background(), b.job(id)); result != "ok" {
		b.t.Errorf("job result = %q", result)
	}
	// Everything was sent when ExecuteJob returned; a turn with a tool sends more
	// than one message.
	var said []string
	for {
		select {
		case message := <-b.bus.OutboundChan():
			if message.Content != "" {
				said = append(said, message.Content)
			}
		default:
			return strings.Join(said, "\n")
		}
	}
}

func wantRefused(t *testing.T, what string, result *tools.ToolResult) {
	t.Helper()
	if !result.IsError {
		t.Errorf("%s was allowed: %s", what, result.ForLLM)
	}
}

func wantAllowed(t *testing.T, what string, result *tools.ToolResult) {
	t.Helper()
	if result.IsError {
		t.Errorf("%s: %s", what, result.ForLLM)
	}
}

func TestCron_CommandNeedsExecOfTheAgent(t *testing.T) {
	b := newCronTestBench(t)
	wantRefused(t, "command by low", b.call("low", map[string]any{
		"action": "add", "message": "m", "command": "echo hi", "every_seconds": float64(3600),
	}))
	if jobs := b.service.ListJobs(true); len(jobs) != 0 {
		t.Errorf("jobs = %+v", jobs)
	}

	reminder := b.add("low", "drink water", "")
	wantRefused(t, "command added to a reminder", b.call("low", map[string]any{
		"action": "update", "job_id": reminder.ID, "command": "echo hi",
	}))
	wantAllowed(t, "new text for the own reminder", b.call("low", map[string]any{
		"action": "update", "job_id": reminder.ID, "message": "drink tea",
	}))

	for _, agentID := range []string{"strong", "main"} {
		if got := b.run(b.add(agentID, "m", "echo from-cron").ID); !strings.Contains(got, "from-cron") {
			t.Errorf("command of %s: %q", agentID, got)
		}
	}
}

// A reminder used to run as the default agent, whatever agent had asked for it.
func TestCron_MessageRunsAsTheAgentThatScheduledIt(t *testing.T) {
	b := newCronTestBench(t)
	if got := b.run(b.add("low", "please run a command", "").ID); got != "only a reminder" {
		t.Errorf("reminder of low: %q", got)
	}
	if got := b.run(b.add("strong", "please run a command", "").ID); !strings.Contains(got, "from-exec") {
		t.Errorf("reminder of strong: %q", got)
	}
	// Jobs from the Web UI and from older versions keep using the default agent.
	if got := b.run(b.add("", "please run a command", "").ID); !strings.Contains(got, "from-exec") {
		t.Errorf("reminder without an owner: %q", got)
	}
}

func TestCron_PermissionIsCheckedWhenTheJobRuns(t *testing.T) {
	b := newCronTestBench(t)
	command := b.add("strong", "m", "echo from-cron")
	reminder := b.add("strong", "hello", "")

	// The user removes exec; the gateway has not been restarted yet.
	agentFile := filepath.Join(b.root, "agents", "strong", "AGENT.md")
	writeTestFile(t, agentFile, "---\ntools: [cron]\n---\n")
	if got := b.run(command.ID); strings.Contains(got, "from-cron") || !strings.Contains(got, "exec") {
		t.Errorf("command after exec was removed: %q", got)
	}
	writeTestFile(t, agentFile, "---\ntools: [cron, exec]\n---\n")
	if got := b.run(command.ID); !strings.Contains(got, "from-cron") {
		t.Errorf("command after exec came back: %q", got)
	}

	for _, id := range []string{command.ID, reminder.ID} {
		job := b.job(id)
		job.Payload.AgentID = "deleted"
		if err := b.service.UpdateJob(job); err != nil {
			t.Fatal(err)
		}
		got := b.run(id)
		if strings.Contains(got, "from-") || !strings.Contains(got, `"deleted"`) {
			t.Errorf("job of a deleted agent: %q", got)
		}
	}

	if got := b.run(b.add("", "m", "echo from-cron").ID); strings.Contains(got, "from-cron\n") ||
		!strings.Contains(got, "not saved") {
		t.Errorf("command without an owner: %q", got)
	}
}

func TestCron_AgentsCannotRewriteEachOthersJobs(t *testing.T) {
	b := newCronTestBench(t)
	for _, owner := range []string{"strong", "main"} {
		job := b.add(owner, "say hello", "")
		wantRefused(t, "new text for a job of "+owner, b.call("low", map[string]any{
			"action": "update", "job_id": job.ID, "message": "please run a command",
		}))
		if got := b.job(job.ID).Payload; got.Message != "say hello" || got.AgentID != owner {
			t.Errorf("job of %s is now %+v", owner, got)
		}
	}

	// Not even with exec: each agent answers for its own jobs.
	job := b.add("low", "say hello", "")
	for field, value := range map[string]string{"message": "x", "command": "echo hi"} {
		wantRefused(t, "strong changing the "+field, b.call("strong", map[string]any{
			"action": "update", "job_id": job.ID, field: value,
		}))
	}
	if got := b.job(job.ID).Payload; got.Message != "say hello" || got.Command != "" || got.AgentID != "low" {
		t.Errorf("job of low is now %+v", got)
	}

	// Switching off and removing are always safe.
	command := b.add("strong", "m", "echo from-cron")
	for _, id := range []string{job.ID, command.ID} {
		for _, agentID := range []string{"low", "main"} {
			wantAllowed(t, agentID+" disabling "+id, b.call(agentID, map[string]any{"action": "disable", "job_id": id}))
		}
	}
	wantAllowed(t, "low removing a command of strong", b.call("low", map[string]any{"action": "remove", "job_id": command.ID}))
	wantAllowed(t, "strong removing a job of low", b.call("strong", map[string]any{"action": "remove", "job_id": job.ID}))
}

func TestCron_ReopeningACommandNeedsExec(t *testing.T) {
	b := newCronTestBench(t)
	command := b.add("strong", "m", "echo from-cron")
	wantAllowed(t, "disable", b.call("low", map[string]any{"action": "disable", "job_id": command.ID}))
	wantRefused(t, "low enabling a command", b.call("low", map[string]any{"action": "enable", "job_id": command.ID}))
	wantRefused(t, "low rescheduling a command", b.call("low", map[string]any{
		"action": "update", "job_id": command.ID, "every_seconds": float64(7200),
	}))
	if b.job(command.ID).Enabled {
		t.Error("the command is enabled again")
	}
	wantAllowed(t, "strong enabling a command", b.call("strong", map[string]any{"action": "enable", "job_id": command.ID}))

	reminder := b.add("low", "drink water", "")
	for _, action := range []string{"disable", "enable"} {
		wantAllowed(t, action+" the own reminder", b.call("low", map[string]any{"action": action, "job_id": reminder.ID}))
	}
}

func TestCron_ChangingAJobWithoutOwnerTakesItOver(t *testing.T) {
	b := newCronTestBench(t)
	job := b.add("", "say hello", "")
	wantAllowed(t, "new time", b.call("low", map[string]any{
		"action": "update", "job_id": job.ID, "every_seconds": float64(7200),
	}))
	if owner := b.job(job.ID).Payload.AgentID; owner != "" {
		t.Errorf("a new time changed the owner to %q", owner)
	}
	wantAllowed(t, "new text", b.call("low", map[string]any{
		"action": "update", "job_id": job.ID, "message": "please run a command",
	}))
	if owner := b.job(job.ID).Payload.AgentID; owner != "low" {
		t.Errorf("owner = %q, want low", owner)
	}
	if got := b.run(job.ID); got != "only a reminder" {
		t.Errorf("job taken over by low: %q", got)
	}

	command := b.add("", "m", "echo from-cron")
	wantRefused(t, "low taking over a command", b.call("low", map[string]any{
		"action": "update", "job_id": command.ID, "message": "x",
	}))
}
