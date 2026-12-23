package gateway

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/sessionpurge"
)

// keptCronRuns is how many runs of a recurring task stay stored.
const keptCronRuns = 10

// cronRunLoop is the part of agent.AgentLoop that cronRuns needs.
type cronRunLoop interface {
	DropSessions(sessionKeys []string)
	SessionHasWork(sessionKey string) bool
}

// cronRuns deletes stored runs of scheduled tasks. Nobody sees them in the Web UI, so
// without this they would pile up for good.
type cronRuns struct {
	loop cronRunLoop
	dirs func() []string
	mu   sync.Mutex
}

// keepNewest deletes all but the newest runs of a recurring task. A run that is still
// working stays until the next time.
func (c *cronRuns) keepNewest(jobID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	runs := c.list(jobID)
	if len(runs) <= keptCronRuns {
		return
	}
	var old []sessionpurge.Session
	for _, run := range runs[keptCronRuns:] {
		if !c.loop.SessionHasWork(run.Meta.Key) {
			old = append(old, run)
		}
	}
	c.delete(jobID, old, sessionpurge.Prune)
}

// removeAll deletes every run of a removed task. A run that is still working goes on,
// but stores nothing any more.
func (c *cronRuns) removeAll(jobID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	runs := c.list(jobID)
	keys := make([]string, len(runs))
	for i, run := range runs {
		keys[i] = run.Meta.Key
	}
	c.loop.DropSessions(keys)
	c.delete(jobID, runs, sessionpurge.Delete)
}

// list returns the runs of a task, newest first.
func (c *cronRuns) list(jobID string) []sessionpurge.Session {
	var runs []sessionpurge.Session
	for _, s := range sessionpurge.List(c.dirs()).Sessions {
		if s.HasKeyPrefix(session.CronRunPrefix(jobID)) {
			runs = append(runs, s)
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Meta.CreatedAt.After(runs[j].Meta.CreatedAt) })
	return runs
}

func (c *cronRuns) delete(
	jobID string, runs []sessionpurge.Session,
	remove func(context.Context, []string, []sessionpurge.Session) (sessionpurge.Result, error),
) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := remove(ctx, c.dirs(), runs); err != nil {
		logger.WarnCF("cron", "Could not delete old runs of a scheduled task",
			map[string]any{"job_id": jobID, "error": err.Error()})
	}
}
