//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
	"github.com/sipeed/picoclaw/pkg/tools"
)

func (f *forgetTest) addCronTool(t *testing.T) *cron.CronService {
	t.Helper()
	service := cron.NewCronService(cron.StorePath(filepath.Join(f.home, "workspace")), nil)
	tool, err := tools.NewCronTool(service, f.al, f.al.bus.(*bus.MessageBus), f.home, true, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.al.RegisterTool(tool)
	return service
}

func addReminder(t *testing.T, tool tools.Tool, agentID string) *tools.ToolResult {
	t.Helper()
	ctx := tools.WithToolContext(context.Background(), "pico", "pico:gone")
	ctx = tools.WithToolSessionContext(ctx, agentID, "session", nil)
	return tool.Execute(ctx, map[string]any{
		"action": "add", "message": secretQuestion, "every_seconds": float64(3600),
	})
}

func TestDeletedAgentStopsLivingInTheGateway(t *testing.T) {
	f := newForgetTest(t)
	service := f.addCronTool(t)
	research, _ := f.al.GetRegistry().GetAgent("research")
	cronTool, _ := research.Tools.Get("cron")

	f.send(t, "research", "gone", secretQuestion)
	f.waitIdle(t, 1)
	if len(f.chat("gone")) != 1 || f.chat("gone")[0].AgentID() != "research" {
		t.Fatal("research did not answer the first message")
	}
	f.send(t, "research", "gone", "slow "+secretQuestion)
	<-f.provider.started

	if err := f.al.ForgetAgent(context.Background(), "research"); err != nil {
		t.Fatal(err)
	}
	if _, err := sessionpurge.Delete(context.Background(), f.dirs(), f.chat("gone")); err != nil {
		t.Fatal(err)
	}
	close(f.provider.release)
	f.waitIdle(t, 2)

	// No new turn, neither from the chat nor from a task or another agent.
	before := f.provider.requestCount()
	f.send(t, "research", "gone", secretQuestion)
	f.send(t, "research", "new", secretQuestion)
	f.barrier(t)
	f.waitIdle(t, before)
	if _, err := f.al.ProcessAsAgent(context.Background(), "research", secretQuestion, "agent:cron-1-x", "cli", "direct"); err == nil {
		t.Error("a task ran as the deleted agent")
	}
	if _, err := f.al.runAgentLoop(context.Background(), research, processOptions{
		Dispatch: DispatchRequest{SessionKey: "late", UserMessage: secretQuestion},
	}); err == nil {
		t.Error("a turn that was already on its way started after the deletion")
	}
	if got := f.provider.requestCount(); got != before {
		t.Errorf("the model was called %d more times", got-before)
	}
	if f.al.GetRegistry().CanSpawnSubagent("main", "research") {
		t.Error("main can still hand work to the deleted agent")
	}
	if exists, _ := f.al.AgentExecPermission("research"); exists {
		t.Error("the deleted agent still exists for scheduled tasks")
	}

	if result := addReminder(t, cronTool, "research"); !result.IsError {
		t.Error("the deleted agent added a task")
	}
	if jobs := service.ListJobs(true); len(jobs) != 0 {
		t.Errorf("tasks = %+v, want none", jobs)
	}
	research.Sessions.AddMessage("late", "user", secretQuestion)
	f.expectNoSecrets(t)

	if result := addReminder(t, cronTool, "main"); result.IsError {
		t.Errorf("main cannot add a task any more: %s", result.ForLLM)
	}
	f.send(t, "", "kept", "hello")
	f.waitIdle(t, before+1)
	if len(f.chat("kept")) != 1 {
		t.Error("main no longer answers")
	}
}

func TestAgentStaysWhenItsTurnDoesNotStop(t *testing.T) {
	f := newForgetTest(t)
	f.provider.stubborn = true
	release := sync.OnceFunc(func() { close(f.provider.release) })
	defer release()
	f.send(t, "research", "busy", "slow")
	<-f.provider.started
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := f.al.ForgetAgent(ctx, "research"); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("error = %v, want a refusal", err)
	}
	release()
	f.waitIdle(t, 1)
	f.send(t, "research", "busy", "hello")
	f.waitIdle(t, 2)
	if chat := f.chat("busy"); len(chat) != 1 || chat[0].AgentID() != "research" {
		t.Error("the agent does not work after a refused deletion")
	}
}
