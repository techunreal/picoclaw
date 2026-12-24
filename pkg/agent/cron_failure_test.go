//go:build !mipsle && !netbsd && !(freebsd && arm)

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/cron"
	"github.com/sipeed/picoclaw/pkg/providers"
)

const failureDetail = "the provider said ZEBRAFAIL"

// failJobs makes every call of a task fail, with an error that repeats its text.
type failingProvider struct{ *blockingProvider }

func (p failingProvider) Chat(
	context.Context, []providers.Message, []providers.ToolDefinition, string, map[string]any,
) (*providers.LLMResponse, error) {
	return nil, errors.New(failureDetail + ": " + secretQuestion)
}

func (c *incognitoCronTest) breakModel() {
	c.al.GetRegistry().GetDefaultAgent().Provider = failingProvider{c.provider}
}

// runOnce runs the only job and returns its state after the run.
func (c *incognitoCronTest) runOnce(t *testing.T) cron.CronJob {
	t.Helper()
	id := c.onlyJob(t).ID
	if err := c.service.RunNow(id); err != nil {
		t.Fatal(err)
	}
	var job cron.CronJob
	waitUntil(t, "the task has no result", func() bool {
		jobs := c.service.ListJobs(true)
		if len(jobs) == 0 {
			return true
		}
		job = jobs[0]
		return job.State.LastRunAtMS != nil
	})
	return job
}

func TestFailedTaskIsNotOK(t *testing.T) {
	c := newIncognitoCronTest(t)
	c.schedule(t, false, remind("every_seconds"))
	c.breakModel()
	job := c.runOnce(t)
	if job.State.LastStatus != "error" || !strings.Contains(job.State.LastError, failureDetail) || !job.Enabled {
		t.Errorf("job = %+v, want the error of the model", job)
	}
}

func TestFailedOneTimeTaskStaysVisible(t *testing.T) {
	c := newIncognitoCronTest(t)
	c.schedule(t, false, remind("at_seconds"))
	c.breakModel()
	job := c.runOnce(t)
	if job.State.LastStatus != "error" || job.Enabled || job.State.NextRunAtMS != nil || job.Payload.Message == "" {
		t.Errorf("job = %+v, want it to stay with its error", job)
	}
	// It can be tried again, and is gone as soon as it worked.
	c.al.GetRegistry().GetDefaultAgent().Provider = c.provider
	if err := c.service.RunNow(job.ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the task is still there", func() bool { return len(c.service.ListJobs(true)) == 0 })
}

func TestFailedIncognitoTaskKeepsNoDetails(t *testing.T) {
	for _, kind := range []string{"at_seconds", "every_seconds"} {
		t.Run(kind, func(t *testing.T) {
			c := newIncognitoCronTest(t)
			c.schedule(t, true, remind(kind))
			c.breakModel()
			job := c.runOnce(t)
			if job.State.LastStatus != "error" || job.State.LastError != cron.IncognitoJobError {
				t.Errorf("job = %+v, want a general error", job)
			}
			if kind == "at_seconds" {
				if job.Payload.Message != "" || job.Enabled {
					t.Errorf("job = %+v, want only its status", job)
				}
				c.expectOnDisk(t, "after the run")
			} else {
				c.expectOnDisk(t, "after the run", inTaskFile)
			}
			if found := filesContaining(t, c.home, "ZEBRAFAIL"); len(found) > 0 {
				t.Errorf("the error text is on disk: %v", found)
			}
		})
	}
}

func TestFailedCommandTaskIsNotOK(t *testing.T) {
	b := newCronTestBench(t)
	b.service.SetOnJob(func(job *cron.CronJob) (string, error) {
		return "", b.tool.ExecuteJob(context.Background(), job)
	})
	if err := b.service.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.service.Stop)
	every := int64(3_600_000)
	add := func(payload cron.CronPayload) string {
		payload.Channel, payload.To = "cli", "direct"
		job, err := b.service.AddJobWithPayload("job", cron.CronSchedule{Kind: "every", EveryMS: &every}, payload)
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}
	for name, c := range map[string]struct {
		payload cron.CronPayload
		status  string
	}{
		"works":         {cron.CronPayload{Message: "m", Command: "echo fine", AgentID: "main"}, "ok"},
		"fails":         {cron.CronPayload{Message: "m", Command: "exit 3", AgentID: "main"}, "error"},
		"no exec":       {cron.CronPayload{Message: "m", Command: "echo fine"}, "error"},
		"deleted agent": {cron.CronPayload{Message: "m", AgentID: "gone"}, "error"},
	} {
		id := add(c.payload)
		if err := b.service.RunNow(id); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, name+": no result", func() bool { return b.job(id).State.LastRunAtMS != nil })
		state := b.job(id).State
		if state.LastStatus != c.status || (state.LastError == "") != (c.status == "ok") {
			t.Errorf("%s: state = %+v, want %s", name, state, c.status)
		}
	}
	drain(b.bus)
}

func drain(b *bus.MessageBus) {
	for {
		select {
		case <-b.OutboundChan():
		default:
			return
		}
	}
}
