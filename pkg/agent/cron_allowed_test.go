//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/tools"
	toolshared "github.com/sipeed/picoclaw/pkg/tools/shared"
)

// The test model makes all calls of a message at once, so the page is read first and the
// change comes after it.
const pageThenChange = readsPage + "\ncall: change {}"

func newJobTest(t *testing.T) (*gateTest, *tools.CronTool, *cron.CronService) {
	t.Helper()
	f := newGateTest(t)
	service := cron.NewCronService(filepath.Join(t.TempDir(), "jobs.json"), nil)
	tool, err := tools.NewCronTool(
		service, f.al, f.al.bus.(*bus.MessageBus), f.al.registry.GetDefaultAgent().Workspace, true, 0, config.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	service.SetOnJob(func(job *cron.CronJob) (string, error) { return "", tool.ExecuteJob(context.Background(), job) })
	return f, tool, service
}

func addJob(t *testing.T, service *cron.CronService, message string) *cron.CronJob {
	t.Helper()
	every := int64(3_600_000)
	job, err := service.AddJobWithPayload("x", cron.CronSchedule{Kind: "every", EveryMS: &every},
		cron.CronPayload{Message: message, Channel: "pico", To: "pico:chat", AgentID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestScheduledTaskSkipsWhatIsNotAllowed(t *testing.T) {
	f, tool, service := newJobTest(t)
	job := addJob(t, service, pageThenChange)
	run := func() *cron.CronJob {
		t.Helper()
		job, _ := service.GetJob(job.ID)
		if err := tool.ExecuteJob(context.Background(), job); err != nil {
			t.Fatal(err)
		}
		if len(f.questions()) != 0 {
			t.Fatal("a scheduled task asked")
		}
		job, _ = service.GetJob(job.ID)
		return job
	}

	for range 2 { // the second run does not add to the first
		got := run()
		if len(got.State.Skipped) != 1 || got.State.Skipped[0].Kind != permission.Tools {
			t.Errorf("skipped = %+v", got.State.Skipped)
		}
	}
	f.expectRuns(t, 0)
	if results := f.lastResults(t); results[len(results)-1] != toolshared.PermissionNobodyThere {
		t.Errorf("results = %q", results)
	}

	changed, err := service.SetAllowed(job.ID, []permission.Kind{permission.Tools})
	if err != nil || len(changed.State.Skipped) != 0 {
		t.Errorf("changed = %+v, %v", changed, err)
	}
	if got := run(); len(got.State.Skipped) != 0 {
		t.Errorf("skipped = %+v", got.State.Skipped)
	}
	f.expectRuns(t, 1)
}

func TestScheduledTaskWithoutTheInternetSkipsNothing(t *testing.T) {
	f, tool, service := newJobTest(t)
	job := addJob(t, service, "call: change {}")
	if err := tool.ExecuteJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	f.expectRuns(t, 1)
}

// The sub-agent of a task goes on after the run. It may do what the task may do.
func TestBackgroundWorkOfAScheduledTask(t *testing.T) {
	f, tool, service := newJobTest(t)
	job := addJob(t, service, `call: spawn {"task":"go\ncall: web_fetch {\"url\":\"http://127.0.0.1:1/\"}\ncall: change {}","label":"x"}`)
	if err := tool.ExecuteJob(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "nothing was skipped", func() bool {
		job, _ := service.GetJob(job.ID)
		return len(job.State.Skipped) == 1
	})
	f.waitForEnd(t)
	f.expectRuns(t, 0)
	waitUntil(t, "the permissions of the run stay in memory", func() bool {
		left := 0
		f.al.permissions.jobs.Range(func(any, any) bool { left++; return true })
		return left == 0
	})
}

// An agent could otherwise write a new text into a task that the user trusts.
func TestAgentCannotKeepThePermissionsOfATask(t *testing.T) {
	_, tool, service := newJobTest(t)
	job := addJob(t, service, "old text")
	if _, err := service.SetAllowed(job.ID, permission.JobKinds); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithToolSessionContext(tools.WithToolContext(context.Background(), "pico", "pico:chat"), "main", "s", nil)
	update := func(args map[string]any) *cron.CronJob {
		t.Helper()
		args["action"], args["job_id"] = "update", job.ID
		if result := tool.Execute(ctx, args); result.IsError {
			t.Fatal(result.ForLLM)
		}
		got, _ := service.GetJob(job.ID)
		return got
	}
	if got := update(map[string]any{"every_seconds": float64(7200)}); len(got.Payload.Allowed) == 0 {
		t.Error("a new time took the permissions away")
	}
	if got := update(map[string]any{"message": "new text"}); len(got.Payload.Allowed) != 0 {
		t.Errorf("allowed = %v", got.Payload.Allowed)
	}
	result := tool.Execute(ctx, map[string]any{
		"action": "add", "message": "x", "every_seconds": float64(3600), "allowed": []any{"commands"},
	})
	if result.IsError && !strings.Contains(result.ForLLM, "allowed") {
		t.Fatal(result.ForLLM)
	}
	for _, job := range service.ListJobs(true) {
		if len(job.Payload.Allowed) != 0 {
			t.Errorf("the agent gave its task %v", job.Payload.Allowed)
		}
	}
}

func TestHeartbeatSkips(t *testing.T) {
	f := newGateTest(t)
	if _, err := f.al.ProcessHeartbeat(context.Background(), pageThenChange, "", ""); err != nil {
		t.Fatal(err)
	}
	f.expectRuns(t, 0)
	if len(f.questions()) != 0 {
		t.Error("the heartbeat asked")
	}
}
