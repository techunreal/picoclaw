//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

type openChatChannel struct {
	fakeChannel
	open atomic.Bool
}

func (c *openChatChannel) ChatIsOpen(string) bool { return c.open.Load() }

type openChatManager struct {
	recordingChannelManager
	channel *openChatChannel
}

func (m *openChatManager) GetChannel(string) (channels.Channel, bool) { return m.channel, true }

type incognitoCronTest struct {
	*forgetTest
	service *cron.CronService
	tool    *tools.CronTool
	channel *openChatChannel
	results chan error
	chat    string // the incognito chat
}

// withEachIncognitoID runs a test in chats with the ID of a new and of an old page.
func withEachIncognitoID(t *testing.T, test func(t *testing.T, c *incognitoCronTest)) {
	for _, chat := range []string{newGhost, oldGhost} {
		t.Run(chat, func(t *testing.T) {
			c := newIncognitoCronTest(t)
			c.chat = chat
			test(t, c)
		})
	}
}

func newIncognitoCronTest(t *testing.T) *incognitoCronTest {
	t.Helper()
	f := newForgetTest(t)
	channel := &openChatChannel{}
	channel.open.Store(true)
	f.al.channelManager = &openChatManager{channel: channel}
	service := cron.NewCronService(cron.StorePath(filepath.Join(f.home, "workspace")), nil)
	tool, err := tools.NewCronTool(service, f.al, f.al.bus.(*bus.MessageBus), f.home, true, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	tool.SetChatWait(50 * time.Millisecond)
	f.al.RegisterTool(tool)
	results := make(chan error, 8)
	service.SetOnJob(func(job *cron.CronJob) (string, error) {
		err := tool.ExecuteJob(context.Background(), job)
		results <- err
		return "", err
	})
	if err := service.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Stop)
	if err := logger.EnableFileLogging(filepath.Join(f.home, "gateway.log")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.DisableFileLogging)
	return &incognitoCronTest{f, service, tool, channel, results, oldGhost}
}

// schedule lets the model of a chat call the cron tool.
func (c *incognitoCronTest) schedule(t *testing.T, incognito bool, args map[string]any) string {
	t.Helper()
	var raw map[string]string
	chat := "normal"
	if incognito {
		chat = c.chat
		raw = map[string]string{"incognito": "true"}
	}
	c.provider.mu.Lock()
	before := len(c.provider.requests)
	c.provider.toolCall = &providers.ToolCall{ID: "t1", Name: "cron", Arguments: args}
	c.provider.mu.Unlock()
	c.sendRaw(t, "", chat, "please", raw)
	c.waitIdle(t, before+2)
	c.provider.mu.Lock()
	defer c.provider.mu.Unlock()
	last := c.provider.requests[len(c.provider.requests)-1]
	return last[len(last)-1].Content
}

func (c *incognitoCronTest) onlyJob(t *testing.T) cron.CronJob {
	t.Helper()
	jobs := c.service.ListJobs(true)
	if len(jobs) != 1 {
		t.Fatalf("jobs = %+v, want one", jobs)
	}
	return jobs[0]
}

func (c *incognitoCronTest) runJob(t *testing.T, want error) {
	t.Helper()
	before := c.onlyJob(t)
	if err := c.service.RunNow(before.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-c.results:
		if got != want {
			t.Fatalf("result = %v, want %v", got, want)
		}
	case <-time.After(testPatience):
		t.Fatal("the task did not run")
	}
	waitUntil(t, "the service did not save the state", func() bool {
		job, exists := c.service.GetJob(before.ID)
		return !exists || job.State.LastRunAtMS != nil &&
			(before.State.LastRunAtMS == nil || *job.State.LastRunAtMS != *before.State.LastRunAtMS)
	})
}

func (c *incognitoCronTest) expectOnDisk(t *testing.T, when string, want ...string) {
	t.Helper()
	// The service may be saving its file, which also exists as a copy for a moment.
	var got []string
	for deadline := time.Now().Add(testPatience); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = filesContainingSecrets(t, c.home); strings.Join(got, ",") == strings.Join(want, ",") {
			return
		}
	}
	t.Errorf("%s: the text is in %v, want %v", when, got, want)
}

func remind(kind string) map[string]any {
	args := map[string]any{"action": "add", "message": secretQuestion}
	args[kind] = float64(3600)
	return args
}

const inTaskFile = "workspace/cron/jobs.json: " + secretQuestion

func TestReminderOfAnIncognitoChatStaysOffTheDisk(t *testing.T) {
	withEachIncognitoID(t, func(t *testing.T, c *incognitoCronTest) {
		answer := c.schedule(t, true, remind("every_seconds"))
		if !strings.Contains(answer, "saved in the task file") {
			t.Errorf("the model is not told that the text is saved: %q", answer)
		}
		job := c.onlyJob(t)
		if !job.Payload.Incognito || job.Name != cron.IncognitoJobName {
			t.Errorf("job = %+v", job)
		}
		c.expectOnDisk(t, "after adding", inTaskFile)
		c.runJob(t, nil)
		c.expectOnDisk(t, "after a run", inTaskFile)
		if seen := c.lastRequest(); !strings.Contains(seen, secretQuestion) {
			t.Errorf("the task did not run:\n%s", seen)
		}
		if !c.service.RemoveJob(job.ID) {
			t.Fatal("not removed")
		}
		c.expectOnDisk(t, "after removing")
	})
}

func TestOneTimeReminderOfAnIncognitoChatLeavesNothing(t *testing.T) {
	withEachIncognitoID(t, func(t *testing.T, c *incognitoCronTest) {
		c.schedule(t, true, remind("at_seconds"))
		c.runJob(t, nil)
		if jobs := c.service.ListJobs(true); len(jobs) != 0 {
			t.Errorf("jobs = %+v, want none", jobs)
		}
		c.expectOnDisk(t, "after the run")
	})
}

func TestReminderOfAClosedIncognitoChatIsDropped(t *testing.T) {
	withEachIncognitoID(t, func(t *testing.T, c *incognitoCronTest) {
		c.schedule(t, true, remind("at_seconds"))
		c.channel.open.Store(false)
		before := c.provider.requestCount()
		c.runJob(t, cron.ErrChatClosed)
		if c.provider.requestCount() != before {
			t.Error("the model was called although nobody can read the answer")
		}
		job := c.onlyJob(t)
		if job.State.LastStatus != cron.StatusChatClosed || job.Enabled || job.Payload.Message != "" || job.Name != cron.IncognitoJobName {
			t.Errorf("job = %+v, want an empty one with its status", job)
		}
		c.expectOnDisk(t, "after the run")
		if err := c.service.RunNow(job.ID); err == nil {
			t.Error("a reminder without text can run")
		}
		if c.service.EnableJob(job.ID, true) != nil {
			t.Error("a reminder without text can be enabled")
		}
		if !c.service.RemoveJob(job.ID) {
			t.Error("the user cannot remove it")
		}
	})
}

func TestRecurringReminderSurvivesAClosedChat(t *testing.T) {
	withEachIncognitoID(t, func(t *testing.T, c *incognitoCronTest) {
		c.schedule(t, true, remind("every_seconds"))
		c.channel.open.Store(false)
		c.runJob(t, cron.ErrChatClosed)
		job := c.onlyJob(t)
		if job.State.LastStatus != cron.StatusChatClosed || !job.Enabled || job.Payload.Message == "" {
			t.Errorf("job = %+v, want it to go on", job)
		}
		c.channel.open.Store(true)
		c.runJob(t, nil)
		if status := c.onlyJob(t).State.LastStatus; status != "ok" {
			t.Errorf("status = %q", status)
		}
		c.expectOnDisk(t, "at the end", inTaskFile)
	})
}

func TestReminderChatThatClosesDuringTheRun(t *testing.T) {
	withEachIncognitoID(t, func(t *testing.T, c *incognitoCronTest) {
		args := remind("every_seconds")
		args["message"] = "slow " + secretQuestion
		c.schedule(t, true, args)
		if err := c.service.RunNow(c.onlyJob(t).ID); err != nil {
			t.Fatal(err)
		}
		<-c.provider.started
		c.channel.open.Store(false)
		close(c.provider.release)
		if got := <-c.results; got != cron.ErrChatClosed {
			t.Errorf("result = %v", got)
		}
		waitUntil(t, "the service did not save the state", func() bool {
			return c.onlyJob(t).State.LastStatus == cron.StatusChatClosed
		})
		c.expectOnDisk(t, "after the run", inTaskFile)
	})
}

func TestNormalChatDoesNotReadAnIncognitoReminder(t *testing.T) {
	c := newIncognitoCronTest(t)
	c.schedule(t, true, remind("every_seconds"))
	id := c.onlyJob(t).ID
	for _, args := range []map[string]any{
		{"action": "list"},
		{"action": "get", "job_id": id},
		{"action": "update", "job_id": id, "every_seconds": float64(7200)},
	} {
		if answer := c.schedule(t, false, args); strings.Contains(answer, secretQuestion) {
			t.Errorf("%s shows the text to a normal chat: %s", args["action"], answer)
		}
	}
	if job := c.onlyJob(t); !job.Payload.Incognito || job.Payload.Message != secretQuestion {
		t.Errorf("a change of the time changed more: %+v", job)
	}
	// The mark stays when a normal chat rewrites the text, and comes when an incognito
	// chat rewrites a normal task.
	c.schedule(t, false, map[string]any{"action": "update", "job_id": id, "message": "normal text"})
	if !c.onlyJob(t).Payload.Incognito {
		t.Error("a normal chat removed the mark")
	}
	c.service.RemoveJob(id)
	c.schedule(t, false, map[string]any{"action": "add", "message": "normal text", "every_seconds": float64(3600)})
	job := c.onlyJob(t)
	if job.Payload.Incognito || job.Name != "normal text" {
		t.Errorf("job of a normal chat = %+v", job)
	}
	c.schedule(t, true, map[string]any{"action": "update", "job_id": job.ID, "message": secretQuestion, "name": secretQuestion})
	if job := c.onlyJob(t); !job.Payload.Incognito || job.Name != cron.IncognitoJobName {
		t.Errorf("job rewritten by an incognito chat = %+v", job)
	}
	c.runJob(t, nil)
	if found := filesContaining(t, c.home, secretQuestion); len(found) != 1 || found[0] != inTaskFile {
		t.Errorf("the text is in %v, want only the task file", found)
	}
}
