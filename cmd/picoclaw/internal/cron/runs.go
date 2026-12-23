package cron

import (
	"context"
	"fmt"

	"github.com/sipeed/picoclaw/cmd/picoclaw/internal"
	"github.com/sipeed/picoclaw/pkg/agent"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// removeRuns deletes the stored runs of a removed job.
func removeRuns(jobID string) {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("✗ Could not delete the stored runs: %v\n", err)
		return
	}
	dirs := agent.SessionDirs(cfg)
	var runs []sessionpurge.Session
	for _, s := range sessionpurge.List(dirs).Sessions {
		if s.HasKeyPrefix(session.CronRunPrefix(jobID)) {
			runs = append(runs, s)
		}
	}
	if _, err := sessionpurge.Delete(context.Background(), dirs, runs); err != nil {
		fmt.Printf("✗ Could not delete the stored runs: %v\n", err)
	}
}
