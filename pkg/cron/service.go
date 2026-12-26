package cron

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adhocore/gronx"

	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/permission"
	"github.com/sipeed/picoclaw/pkg/routing"
)

type CronSchedule struct {
	Kind    string `json:"kind"`
	AtMS    *int64 `json:"atMs,omitempty"`
	EveryMS *int64 `json:"everyMs,omitempty"`
	Expr    string `json:"expr,omitempty"`
	TZ      string `json:"tz,omitempty"`
}

type CronPayload struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Command string `json:"command,omitempty"`
	Channel string `json:"channel,omitempty"`
	To      string `json:"to,omitempty"`
	// AgentID is the agent that scheduled the job. The job runs with its permissions.
	// Jobs from the Web UI and from versions before 0.1.66.1 have none.
	AgentID string `json:"agentId,omitempty"`
	// Incognito is set when an incognito chat wrote the job. Its runs stay in memory.
	// The text has to be in the job file, or a restart would lose the job.
	Incognito bool `json:"incognito,omitempty"`
	// Allowed is what the task may do without a question, because nobody is there to
	// answer one. Only the user sets it, in the Web UI.
	Allowed []permission.Kind `json:"allowed,omitempty"`
}

// IncognitoJobName replaces the name of such a job, which would otherwise be the start
// of its text. Names are written to the log.
const IncognitoJobName = "Incognito reminder"

// StatusChatClosed is the LastStatus of a job whose incognito chat was not open.
const StatusChatClosed = "chat_closed"

// IncognitoJobError is the LastError of a failed incognito job. The real one can repeat
// its text.
const IncognitoJobError = "The details are not saved, because an incognito chat scheduled this task."

// ErrChatClosed is returned by a JobHandler when nobody could get the result.
var ErrChatClosed = errors.New("the incognito chat is closed")

// isSpent reports whether the text of the job was erased. It only shows how it ended.
func (job CronJob) isSpent() bool {
	return job.Payload.Incognito && job.Payload.Message == "" && job.Payload.Command == ""
}

type CronJobState struct {
	NextRunAtMS *int64 `json:"nextRunAtMs,omitempty"`
	LastRunAtMS *int64 `json:"lastRunAtMs,omitempty"`
	LastStatus  string `json:"lastStatus,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	// Skipped are the steps of the last run that would have needed permission.
	Skipped []permission.Skipped `json:"skipped,omitempty"`
}

type CronJob struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Enabled        bool         `json:"enabled"`
	Schedule       CronSchedule `json:"schedule"`
	Payload        CronPayload  `json:"payload"`
	State          CronJobState `json:"state"`
	CreatedAtMS    int64        `json:"createdAtMs"`
	UpdatedAtMS    int64        `json:"updatedAtMs"`
	DeleteAfterRun bool         `json:"deleteAfterRun"`
}

type CronStore struct {
	Version int       `json:"version"`
	Jobs    []CronJob `json:"jobs"`
}

type JobHandler func(job *CronJob) (string, error)

const (
	maxConcurrentCronJobs = 4
	cronShutdownTimeout   = 5 * time.Second
	// MinEveryIntervalMS is the smallest accepted recurring interval. Very
	// small intervals can hammer the agent and the store file.
	MinEveryIntervalMS int64 = 60_000
)

var (
	// ErrJobNotFound is returned when a job ID does not exist.
	ErrJobNotFound = errors.New("cron job not found")
	// ErrNotRunning is returned when an action needs the scheduler loop.
	ErrNotRunning = errors.New("cron service is not running")
)

// ValidateSchedule checks a schedule before it is persisted.
func ValidateSchedule(schedule CronSchedule, now time.Time) error {
	switch strings.TrimSpace(schedule.Kind) {
	case "at":
		if schedule.AtMS == nil {
			return errors.New("schedule.at_ms is required")
		}
		if *schedule.AtMS <= now.UnixMilli() {
			return errors.New("schedule.at_ms must be in the future")
		}
	case "every":
		if schedule.EveryMS == nil {
			return errors.New("schedule.every_ms is required")
		}
		if *schedule.EveryMS < MinEveryIntervalMS {
			return fmt.Errorf("schedule.every_ms must be at least %d seconds", MinEveryIntervalMS/1000)
		}
	case "cron":
		expr := strings.TrimSpace(schedule.Expr)
		if expr == "" {
			return errors.New("schedule.expr is required")
		}
		if !gronx.IsValid(expr) {
			return errors.New("schedule.expr is not a valid cron expression")
		}
		if tz := strings.TrimSpace(schedule.TZ); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return errors.New("schedule.tz is not a valid time zone")
			}
		}
	default:
		return errors.New("schedule.kind must be one of: at, every, cron")
	}
	return nil
}

type CronService struct {
	storePath string
	store     *CronStore
	onJob     JobHandler
	onRemove  func(jobID string)
	mu        sync.RWMutex
	running   bool
	stopChan  chan struct{}
	wakeChan  chan struct{}
	gronx     *gronx.Gronx
	jobWG     sync.WaitGroup
	jobSem    chan struct{}
}

// StorePath is the file with the scheduled tasks. They live in the workspace of the
// main agent.
func StorePath(workspace string) string {
	return filepath.Join(workspace, "cron", "jobs.json")
}

func NewCronService(storePath string, onJob JobHandler) *CronService {
	cs := &CronService{
		storePath: storePath,
		onJob:     onJob,
		gronx:     gronx.New(),
		wakeChan:  make(chan struct{}),
		jobSem:    make(chan struct{}, maxConcurrentCronJobs),
	}
	// Initialize and load store on creation
	cs.loadStore()
	return cs
}

func (cs *CronService) Start() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	if cs.running {
		return nil
	}

	if err := cs.loadStore(); err != nil {
		return fmt.Errorf("failed to load store: %w", err)
	}

	cs.recomputeNextRuns()
	if err := cs.saveStoreUnsafe(); err != nil {
		return fmt.Errorf("failed to save store: %w", err)
	}

	cs.stopChan = make(chan struct{})
	if cs.wakeChan == nil {
		cs.wakeChan = make(chan struct{})
	}
	if cs.jobSem == nil {
		cs.jobSem = make(chan struct{}, maxConcurrentCronJobs)
	}
	cs.running = true
	go cs.runLoop(cs.stopChan)

	return nil
}

func (cs *CronService) Stop() {
	cs.mu.Lock()
	if !cs.running {
		cs.mu.Unlock()
		return
	}

	cs.running = false
	if cs.stopChan != nil {
		close(cs.stopChan)
		cs.stopChan = nil
	}
	cs.mu.Unlock()

	// Wait for running jobs outside the lock: job completion needs the lock
	// to update state. Bound the wait so a hung handler cannot block shutdown
	// forever.
	done := make(chan struct{})
	go func() {
		cs.jobWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(cronShutdownTimeout):
		log.Printf("[cron] timed out waiting for running jobs to stop")
	}
}

func (cs *CronService) runLoop(stopChan chan struct{}) {
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()

	for {
		// every loop, recalculate the next wake time
		cs.mu.RLock()
		nextWake := cs.getNextWakeMS()
		cs.mu.RUnlock()

		var delay time.Duration
		now := time.Now().UnixMilli()

		if nextWake == nil {
			// no jobs, sleep for a long time (or until a new job is added)
			delay = time.Hour
		} else {
			diff := *nextWake - now
			if diff <= 0 {
				delay = 0
			} else {
				delay = time.Duration(diff) * time.Millisecond
			}
		}

		timer.Reset(delay)

		select {
		case <-stopChan:
			return
		case <-cs.wakeChan: // wake on new job or update
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			continue
		case <-timer.C:
			cs.checkJobs()
		}
	}
}

func (cs *CronService) checkJobs() {
	cs.mu.Lock()

	if !cs.running {
		cs.mu.Unlock()
		return
	}

	now := time.Now().UnixMilli()
	var dueJobIDs []string

	// Collect jobs that are due (we need to copy them to execute outside lock)
	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.Enabled && job.State.NextRunAtMS != nil && *job.State.NextRunAtMS <= now {
			dueJobIDs = append(dueJobIDs, job.ID)
		}
	}

	// Reset next run for due jobs before unlocking to avoid duplicate execution.
	dueMap := make(map[string]bool, len(dueJobIDs))
	for _, jobID := range dueJobIDs {
		dueMap[jobID] = true
	}
	for i := range cs.store.Jobs {
		if dueMap[cs.store.Jobs[i].ID] {
			cs.store.Jobs[i].State.NextRunAtMS = nil
		}
	}

	if err := cs.saveStoreUnsafe(); err != nil {
		log.Printf("[cron] failed to save store: %v", err)
	}

	if cs.jobSem == nil {
		cs.jobSem = make(chan struct{}, maxConcurrentCronJobs)
	}
	stopChan := cs.stopChan

	// Execute due jobs concurrently and outside the lock. A slow job must not
	// delay the scheduler or other due jobs.
	for _, jobID := range dueJobIDs {
		cs.jobWG.Add(1)
		go func(id string) {
			defer cs.jobWG.Done()

			select {
			case cs.jobSem <- struct{}{}:
				defer func() { <-cs.jobSem }()
			case <-stopChan:
				return
			}

			cs.executeJobByID(id)
		}(jobID)
	}

	cs.mu.Unlock()
}

// RunNow schedules a job for immediate execution without changing its normal
// schedule. The call returns as soon as the job is queued; status is visible on
// the job state once the run finishes.
func (cs *CronService) RunNow(jobID string) error {
	cs.mu.Lock()
	if !cs.running || cs.stopChan == nil {
		cs.mu.Unlock()
		return ErrNotRunning
	}

	found := false
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID && !cs.store.Jobs[i].isSpent() {
			found = true
			break
		}
	}
	if !found {
		cs.mu.Unlock()
		return ErrJobNotFound
	}

	// Add while holding the lock so Stop's WaitGroup.Wait cannot race with a
	// manual run that starts right as the service shuts down.
	cs.jobWG.Add(1)
	stopChan := cs.stopChan
	sem := cs.jobSem
	cs.mu.Unlock()

	go func() {
		defer cs.jobWG.Done()
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-stopChan:
			return
		}
		cs.executeJobByID(jobID)
	}()

	return nil
}

func (cs *CronService) executeJobByID(jobID string) {
	startTime := time.Now().UnixMilli()

	cs.mu.RLock()
	var callbackJob *CronJob
	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.ID == jobID {
			jobCopy := *job
			callbackJob = &jobCopy
			break
		}
	}
	cs.mu.RUnlock()

	if callbackJob == nil {
		log.Printf("[cron] job %s not found, skipping", jobID)
		return
	}

	// Log job execution start
	log.Printf("[cron] ▶ executing job '%s' (id: %s, schedule: %s, channel: %s)",
		callbackJob.Name, jobID, callbackJob.Schedule.Kind, callbackJob.Payload.Channel)

	var err error
	if cs.onJob != nil {
		_, err = cs.onJob(callbackJob)
	}

	execDuration := time.Now().UnixMilli() - startTime

	// Now acquire lock to update state
	cs.mu.Lock()
	defer cs.mu.Unlock()

	var job *CronJob
	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID {
			job = &cs.store.Jobs[i]
			break
		}
	}
	if job == nil {
		log.Printf("[cron] job %s disappeared before state update", jobID)
		return
	}

	job.State.LastRunAtMS = &startTime
	job.UpdatedAtMS = time.Now().UnixMilli()

	closed := errors.Is(err, ErrChatClosed)
	if closed {
		job.State.LastStatus = StatusChatClosed
		job.State.LastError = ""
	} else if err != nil {
		job.State.LastStatus = "error"
		job.State.LastError = err.Error()
		if job.Payload.Incognito {
			job.State.LastError = IncognitoJobError
		}
		log.Printf("[cron] ✗ job '%s' failed after %dms: %s", job.Name, execDuration, job.State.LastError)
	} else {
		job.State.LastStatus = "ok"
		job.State.LastError = ""
	}

	// Compute next run time
	var nextRunStr string
	if job.Schedule.Kind == "at" {
		if job.DeleteAfterRun && (err != nil || len(job.State.Skipped) > 0) {
			// Deleting it would hide that it failed, that it left something out or that
			// the result reached nobody.
			// Of an incognito job only the text goes.
			if job.Payload.Incognito {
				job.Payload.Message, job.Payload.Command = "", ""
			}
			job.Enabled = false
			job.State.NextRunAtMS = nil
		} else if job.DeleteAfterRun {
			cs.removeJobUnsafe(job.ID)
			nextRunStr = "(deleted)"
		} else {
			job.Enabled = false
			job.State.NextRunAtMS = nil
			nextRunStr = "(disabled)"
		}
	} else {
		nextRun := cs.computeNextRun(&job.Schedule, time.Now().UnixMilli())
		job.State.NextRunAtMS = nextRun
		if nextRun != nil {
			nextRunStr = time.UnixMilli(*nextRun).Format("2006-01-02 15:04:05")
		} else {
			nextRunStr = "(none)"
		}
	}

	if err == nil {
		log.Printf("[cron] ✓ job '%s' completed in %dms, next run: %s", job.Name, execDuration, nextRunStr)
	}

	if err := cs.saveStoreUnsafe(); err != nil {
		log.Printf("[cron] failed to save store: %v", err)
	}
}

func (cs *CronService) computeNextRun(schedule *CronSchedule, nowMS int64) *int64 {
	switch schedule.Kind {
	case "at":
		if schedule.AtMS != nil && *schedule.AtMS > nowMS {
			return schedule.AtMS
		}
		return nil
	case "every":
		if schedule.EveryMS == nil || *schedule.EveryMS <= 0 {
			return nil
		}
		next := nowMS + *schedule.EveryMS
		return &next
	case "cron":
		if schedule.Expr == "" {
			return nil
		}

		// Use gronx to calculate next run time
		now := time.UnixMilli(nowMS)
		nextTime, err := gronx.NextTickAfter(schedule.Expr, now, false)
		if err != nil {
			log.Printf("[cron] failed to compute next run for expr '%s': %v", schedule.Expr, err)
			return nil
		}

		nextMS := nextTime.UnixMilli()
		return &nextMS
	default:
		log.Printf("[cron] unknown schedule kind '%s'", schedule.Kind)
		return nil
	}
}

// wake up the loop to re-evaluate next wake time immediately (e.g. after add/update/remove jobs)
func (cs *CronService) notify() {
	select {
	case cs.wakeChan <- struct{}{}:
	default:
		// if the channel is full, it means the loop will wake up soon anyway, so we can skip sending
	}
}

func (cs *CronService) recomputeNextRuns() {
	now := time.Now().UnixMilli()
	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.Enabled {
			job.State.NextRunAtMS = cs.computeNextRun(&job.Schedule, now)
		}
	}
}

func (cs *CronService) getNextWakeMS() *int64 {
	var nextWake *int64
	for _, job := range cs.store.Jobs {
		if job.Enabled && job.State.NextRunAtMS != nil {
			if nextWake == nil || *job.State.NextRunAtMS < *nextWake {
				nextWake = job.State.NextRunAtMS
			}
		}
	}
	return nextWake
}

func (cs *CronService) Load() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.loadStore()
}

func (cs *CronService) SetOnJob(handler JobHandler) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.onJob = handler
}

func (cs *CronService) loadStore() error {
	cs.store = &CronStore{
		Version: 1,
		Jobs:    []CronJob{},
	}

	data, err := os.ReadFile(cs.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	return json.Unmarshal(data, cs.store)
}

func (cs *CronService) saveStoreUnsafe() error {
	data, err := json.MarshalIndent(cs.store, "", "  ")
	if err != nil {
		return err
	}

	// Use unified atomic write utility with explicit sync for flash storage reliability.
	return fileutil.WriteFileAtomic(cs.storePath, data, 0o600)
}

func (cs *CronService) AddJob(
	name string,
	schedule CronSchedule,
	message string,
	channel, to string,
) (*CronJob, error) {
	return cs.AddJobWithPayload(name, schedule, CronPayload{Message: message, Channel: channel, To: to})
}

// AddJobWithPayload adds a job that also has an owner or a command. It is saved in
// one step, so it never exists without them.
func (cs *CronService) AddJobWithPayload(name string, schedule CronSchedule, payload CronPayload) (*CronJob, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	now := time.Now().UnixMilli()

	// One-time tasks (at) should be deleted after execution
	deleteAfterRun := (schedule.Kind == "at")

	payload.Kind = "agent_turn"
	job := CronJob{
		ID:       generateID(),
		Name:     name,
		Enabled:  true,
		Schedule: schedule,
		Payload:  payload,
		State: CronJobState{
			NextRunAtMS: cs.computeNextRun(&schedule, now),
		},
		CreatedAtMS:    now,
		UpdatedAtMS:    now,
		DeleteAfterRun: deleteAfterRun,
	}

	cs.store.Jobs = append(cs.store.Jobs, job)
	if err := cs.saveStoreUnsafe(); err != nil {
		return nil, err
	}

	cs.notify()

	return &job, nil
}

func (cs *CronService) GetJob(jobID string) (*CronJob, bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == jobID {
			jobCopy := cloneCronJob(cs.store.Jobs[i])
			return &jobCopy, true
		}
	}
	return nil, false
}

func (cs *CronService) UpdateJob(job *CronJob) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	for i := range cs.store.Jobs {
		if cs.store.Jobs[i].ID == job.ID {
			previous := cs.store.Jobs[i]
			updated := cloneCronJob(*job)
			now := time.Now().UnixMilli()
			updated.UpdatedAtMS = now
			if updated.Enabled {
				if previous.Enabled != updated.Enabled || !sameSchedule(previous.Schedule, updated.Schedule) {
					updated.State.NextRunAtMS = cs.computeNextRun(&updated.Schedule, now)
				}
			} else {
				updated.State.NextRunAtMS = nil
			}
			cs.store.Jobs[i] = updated

			cs.notify()

			return cs.saveStoreUnsafe()
		}
	}
	return fmt.Errorf("job not found")
}

// SetAllowed changes what a task may do without a question.
func (cs *CronService) SetAllowed(jobID string, allowed []permission.Kind) (*CronJob, error) {
	return cs.changeJob(jobID, func(job *CronJob) {
		job.Payload.Allowed = slices.Clone(allowed)
		job.State.Skipped = slices.DeleteFunc(slices.Clone(job.State.Skipped), func(s permission.Skipped) bool {
			return slices.Contains(allowed, s.Kind)
		})
	})
}

// ClearSkipped is called when a run starts.
func (cs *CronService) ClearSkipped(jobID string) error {
	_, err := cs.changeJob(jobID, func(job *CronJob) { job.State.Skipped = nil })
	return err
}

// AddSkipped remembers a step that the run left out.
func (cs *CronService) AddSkipped(jobID string, step permission.Skipped) error {
	_, err := cs.changeJob(jobID, func(job *CronJob) {
		if len(job.State.Skipped) < maxSkippedSteps {
			job.State.Skipped = append(slices.Clone(job.State.Skipped), step)
		}
	})
	return err
}

// maxSkippedSteps limits the list of a task that tries the same again and again.
const maxSkippedSteps = 50

func (cs *CronService) changeJob(jobID string, apply func(*CronJob)) (*CronJob, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for i := range cs.store.Jobs {
		if job := &cs.store.Jobs[i]; job.ID == jobID {
			apply(job)
			if err := cs.saveStoreUnsafe(); err != nil {
				return nil, err
			}
			changed := cloneCronJob(*job)
			return &changed, nil
		}
	}
	return nil, ErrJobNotFound
}

func cloneCronJob(job CronJob) CronJob {
	clone := job
	if job.Schedule.AtMS != nil {
		atMS := *job.Schedule.AtMS
		clone.Schedule.AtMS = &atMS
	}
	if job.Schedule.EveryMS != nil {
		everyMS := *job.Schedule.EveryMS
		clone.Schedule.EveryMS = &everyMS
	}
	if job.State.NextRunAtMS != nil {
		nextRunAtMS := *job.State.NextRunAtMS
		clone.State.NextRunAtMS = &nextRunAtMS
	}
	if job.State.LastRunAtMS != nil {
		lastRunAtMS := *job.State.LastRunAtMS
		clone.State.LastRunAtMS = &lastRunAtMS
	}
	return clone
}

func sameSchedule(a, b CronSchedule) bool {
	return a.Kind == b.Kind &&
		sameInt64(a.AtMS, b.AtMS) &&
		sameInt64(a.EveryMS, b.EveryMS) &&
		a.Expr == b.Expr &&
		a.TZ == b.TZ
}

func sameInt64(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// RemoveJob removes a job on request. A one-time job that ran is removed without it.
func (cs *CronService) RemoveJob(jobID string) bool {
	cs.mu.Lock()
	removed := cs.removeJobUnsafe(jobID)
	onRemove := cs.onRemove
	cs.mu.Unlock()

	if removed && onRemove != nil {
		onRemove(jobID)
	}
	return removed
}

// SetOnRemove sets a function that is called after RemoveJob removed a job.
func (cs *CronService) SetOnRemove(handler func(jobID string)) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.onRemove = handler
}

// RemoveJobsOfAgent removes the tasks that an agent scheduled and returns their IDs. A
// later agent with the same ID must not inherit them. Tasks without an owner stay.
func (cs *CronService) RemoveJobsOfAgent(agentID string) ([]string, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	var removed []string
	kept := make([]CronJob, 0, len(cs.store.Jobs))
	for _, job := range cs.store.Jobs {
		if job.OwnedBy(agentID) {
			removed = append(removed, job.ID)
		} else {
			kept = append(kept, job)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}
	previous := cs.store.Jobs
	cs.store.Jobs = kept
	if err := cs.saveStoreUnsafe(); err != nil {
		cs.store.Jobs = previous
		return nil, err
	}
	cs.notify()
	return removed, nil
}

// OwnedBy reports whether the agent scheduled the job.
func (job CronJob) OwnedBy(agentID string) bool {
	owner := strings.TrimSpace(job.Payload.AgentID)
	return owner != "" && routing.NormalizeAgentID(owner) == routing.NormalizeAgentID(agentID)
}

func (cs *CronService) removeJobUnsafe(jobID string) bool {
	before := len(cs.store.Jobs)
	var jobs []CronJob
	for _, job := range cs.store.Jobs {
		if job.ID != jobID {
			jobs = append(jobs, job)
		}
	}
	cs.store.Jobs = jobs
	removed := len(cs.store.Jobs) < before

	if removed {
		if err := cs.saveStoreUnsafe(); err != nil {
			log.Printf("[cron] failed to save store after remove: %v", err)
		}
	}

	cs.notify()

	return removed
}

func (cs *CronService) EnableJob(jobID string, enabled bool) *CronJob {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	for i := range cs.store.Jobs {
		job := &cs.store.Jobs[i]
		if job.ID == jobID && !(enabled && job.isSpent()) {
			job.Enabled = enabled
			job.UpdatedAtMS = time.Now().UnixMilli()

			if enabled {
				job.State.NextRunAtMS = cs.computeNextRun(&job.Schedule, time.Now().UnixMilli())
			} else {
				job.State.NextRunAtMS = nil
			}

			if err := cs.saveStoreUnsafe(); err != nil {
				log.Printf("[cron] failed to save store after enable: %v", err)
			}

			cs.notify()

			return job
		}
	}

	return nil
}

func (cs *CronService) ListJobs(includeDisabled bool) []CronJob {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	jobs := make([]CronJob, 0, len(cs.store.Jobs))
	for _, job := range cs.store.Jobs {
		if includeDisabled || job.Enabled {
			jobs = append(jobs, cloneCronJob(job))
		}
	}
	return jobs
}

func (cs *CronService) Status() map[string]any {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	var enabledCount int
	for _, job := range cs.store.Jobs {
		if job.Enabled {
			enabledCount++
		}
	}

	return map[string]any{
		"enabled":      cs.running,
		"jobs":         len(cs.store.Jobs),
		"nextWakeAtMS": cs.getNextWakeMS(),
	}
}

func generateID() string {
	// Use crypto/rand for better uniqueness under concurrent access
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Fallback to time-based if crypto/rand fails
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
