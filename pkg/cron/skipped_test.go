package cron

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/permission"
)

// A task that runs once is deleted afterwards. One that left something out stays, so that
// the user sees it.
func TestOneTimeTaskWithSkippedStepsStays(t *testing.T) {
	for _, skips := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "jobs.json")
		service := NewCronService(path, nil)
		done := make(chan struct{}, 1)
		service.SetOnJob(func(job *CronJob) (string, error) {
			if skips {
				if err := service.AddSkipped(job.ID, permission.Skipped{Kind: permission.Commands, Action: "command"}); err != nil {
					t.Error(err)
				}
			}
			done <- struct{}{}
			return "", nil
		})
		at := time.Now().Add(time.Hour).UnixMilli()
		job, err := service.AddJobWithPayload("x", CronSchedule{Kind: "at", AtMS: &at}, CronPayload{Message: "x"})
		if err != nil {
			t.Fatal(err)
		}
		service.executeJobByID(job.ID)
		<-done
		got, exists := NewCronService(path, nil).GetJob(job.ID)
		if exists != skips {
			t.Fatalf("skips %v: exists %v", skips, exists)
		}
		if skips && (got.Enabled || len(got.State.Skipped) != 1 || got.State.LastStatus != "ok") {
			t.Errorf("job = %+v", got)
		}
	}
}
