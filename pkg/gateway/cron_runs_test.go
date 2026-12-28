//go:build !mipsle && !netbsd && !(freebsd && arm)

package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// removingProvider lets a task remove itself when its text is "remove <id>".
type removingProvider struct{}

func (removingProvider) Chat(
	_ context.Context, messages []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	last := messages[len(messages)-1]
	text, _, _ := strings.Cut(last.Content, "\n\n[Sent on ")
	if id, ok := strings.CutPrefix(text, "remove "); ok && last.Role == "user" {
		return &providers.LLMResponse{ToolCalls: []providers.ToolCall{{
			ID: "c1", Name: "cron", Arguments: map[string]any{"action": "remove", "job_id": id},
		}}}, nil
	}
	return &providers.LLMResponse{Content: "done", FinishReason: "stop"}, nil
}

func (removingProvider) GetDefaultModel() string { return "test-model" }

type cronRunTest struct {
	t       *testing.T
	home    string
	service *cron.CronService
	dirs    []string
}

func newCronRunTest(t *testing.T) *cronRunTest {
	t.Helper()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = workspace
	cfg.Agents.Defaults.ModelName = "test-model"
	cfg.Agents.Defaults.ContextManager = "seahorse"
	cfg.Agents.List = []config.AgentConfig{{ID: "main", Default: true}, {ID: "research"}}
	msgBus := bus.NewMessageBus()
	loop := agent.NewAgentLoop(cfg, msgBus, removingProvider{})
	service, err := setupCronTool(loop, msgBus, workspace, true, time.Minute, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			select {
			case <-msgBus.OutboundChan():
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() { service.Stop(); cancel(); loop.Close() })
	return &cronRunTest{t: t, home: home, service: service, dirs: agent.SessionDirs(cfg)}
}

func (c *cronRunTest) add(kind, owner, text string) string {
	c.t.Helper()
	schedule := cron.CronSchedule{Kind: kind}
	when := time.Now().Add(time.Hour).UnixMilli()
	schedule.AtMS = &when
	schedule.EveryMS = &when
	job, err := c.service.AddJobWithPayload("job", schedule, cron.CronPayload{Message: text, AgentID: owner})
	if err != nil {
		c.t.Fatal(err)
	}
	return job.ID
}

func (c *cronRunTest) run(jobID string) {
	c.t.Helper()
	job, _ := c.service.GetJob(jobID)
	previous := job.State.LastRunAtMS
	if err := c.service.RunNow(jobID); err != nil {
		c.t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		job, exists := c.service.GetJob(jobID)
		if !exists || (job.State.LastRunAtMS != nil && (previous == nil || *job.State.LastRunAtMS != *previous)) {
			return
		}
	}
	c.t.Fatal("the task did not finish")
}

func (c *cronRunTest) runs(jobID string) int {
	n := 0
	for _, s := range sessionpurge.List(c.dirs).Sessions {
		if s.HasKeyPrefix(session.CronRunPrefix(jobID)) {
			n++
		}
	}
	return n
}

func (c *cronRunTest) filesWith(text string) []string {
	var found []string
	_ = filepath.WalkDir(c.home, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte(text)) {
				found = append(found, filepath.Base(path))
			}
		}
		return nil
	})
	return found
}

func TestRecurringTaskKeepsItsNewestTenRuns(t *testing.T) {
	c := newCronRunTest(t)
	other := c.add("every", "main", "other task")
	c.run(other)
	job := c.add("every", "research", "RUN-0")
	for i := range 12 {
		task, _ := c.service.GetJob(job)
		task.Payload.Message = fmt.Sprintf("RUN-%02d", i)
		if err := c.service.UpdateJob(task); err != nil {
			t.Fatal(err)
		}
		c.run(job)
	}
	if got := c.runs(job); got != 10 {
		t.Errorf("%d runs are stored, want 10", got)
	}
	for i := range 12 {
		found := c.filesWith(fmt.Sprintf("RUN-%02d", i))
		if i < 2 && len(found) > 0 {
			t.Errorf("run %d is still in %v", i, found)
		}
		if i >= 2 && len(found) < 2 {
			t.Errorf("run %d is only in %v, want a file and the database", i, found)
		}
	}
	if c.runs(other) != 1 {
		t.Error("the run of another task is gone")
	}

	if !c.service.RemoveJob(job) {
		t.Fatal("the task was not removed")
	}
	if found := c.filesWith("RUN-"); c.runs(job) != 0 || len(found) > 0 {
		t.Errorf("runs of the removed task: %d, text in %v", c.runs(job), found)
	}
	if c.runs(other) != 1 {
		t.Error("the run of another task is gone")
	}
}

func TestOneTimeTaskKeepsItsRun(t *testing.T) {
	c := newCronRunTest(t)
	job := c.add("at", "main", "ONCE")
	c.run(job)
	if _, exists := c.service.GetJob(job); exists {
		t.Fatal("the one-time task is still there")
	}
	if c.runs(job) != 1 || len(c.filesWith("ONCE")) < 2 {
		t.Errorf("runs = %d, text in %v, want the run to stay", c.runs(job), c.filesWith("ONCE"))
	}
}

func TestTaskThatRemovesItselfLeavesNoRun(t *testing.T) {
	c := newCronRunTest(t)
	job := c.add("every", "main", "later")
	c.run(job)
	task, _ := c.service.GetJob(job)
	task.Payload.Message = "remove " + job
	if err := c.service.UpdateJob(task); err != nil {
		t.Fatal(err)
	}
	c.run(job)
	// The task is gone while its run is still ending.
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Millisecond) {
		if c.runs(job) == 0 && len(c.filesWith(job)) == 0 {
			break
		}
	}
	c.service.Stop() // waits for the end of the run, which must not store anything again
	if found := c.filesWith(job); c.runs(job) != 0 || len(found) > 0 {
		t.Errorf("runs = %d, the ID is in %v", c.runs(job), found)
	}
}
