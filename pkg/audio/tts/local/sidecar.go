package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/filelock"
	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
)

// The launcher and the gateway are two processes that use the same voices. What
// they have to know about each other is in files below <root>/run:
//
//	<voice>.start  locked while a voice is started or stopped
//	<voice>.busy   locked, shared, by every request that uses the voice
//	<voice>.used   its time is the last use
//
// A running voice is stopped only with both locks, so never while the other
// process starts or uses it.

const (
	sidecarVersion = "3"

	defaultIdleTimeout  = 10 * time.Minute
	defaultStartTimeout = 90 * time.Second
	// A busy computer can delay an answer; only a longer silence is a failure.
	defaultSilentAfter = 10 * time.Second
	exitTimeout        = 5 * time.Second
	removeTimeout      = 15 * time.Second
	forceTimeout       = 2 * time.Minute
)

var errShuttingDown = errors.New("PicoClaw is shutting down")

func (m *Manager) runPath(id, kind string) string {
	return filepath.Join(m.root, "run", filepath.Base(strings.TrimSpace(id))+"."+kind)
}

// Acquire makes sure that the voice runs and keeps it running until release is
// called.
func (m *Manager) Acquire(ctx context.Context, id string) (release func(), err error) {
	if _, ok := m.InstalledByID(id); !ok {
		return nil, fmt.Errorf("local TTS model %q is not installed", id)
	}
	m.markUsed(id)
	if busy, err := filelock.Try(m.runPath(id, "busy"), true); err == nil {
		// Read again: nobody restarts the voice from now on.
		installed, _ := m.InstalledByID(id)
		if m.keeps(installed) && m.healthy(installed) {
			return m.releaseFunc(id, busy), nil
		}
		busy.Unlock()
	}

	starting, err := filelock.Wait(ctx, m.runPath(id, "start"), false)
	if err != nil {
		return nil, err
	}
	defer starting.Unlock()
	if err := m.ensureRunning(ctx, id); err != nil {
		return nil, err
	}
	busy, err := filelock.Wait(ctx, m.runPath(id, "busy"), true)
	if err != nil {
		return nil, err
	}
	return m.releaseFunc(id, busy), nil
}

func (m *Manager) releaseFunc(id string, busy *filelock.Lock) func() {
	return sync.OnceFunc(func() {
		m.markUsed(id)
		busy.Unlock()
	})
}

func (m *Manager) markUsed(id string) {
	path, now := m.runPath(id, "used"), time.Now()
	if os.Chtimes(path, now, now) == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = os.WriteFile(path, nil, 0o644)
	}
}

func (m *Manager) idle(id string) bool {
	info, err := os.Stat(m.runPath(id, "used"))
	return err == nil && time.Since(info.ModTime()) >= m.idleAfter
}

// uses reports whether this process holds any group of the voice.
func (m *Manager) uses(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.groups[id] != nil
}

// keeps reports whether this process keeps the voice running that is recorded
// now, and not only one that ran before.
func (m *Manager) keeps(installed Installed) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	group := m.groups[installed.RecipeID]
	return group != nil && group.id == installed.Job
}

// newGroup returns the group for a new start of the voice.
func (m *Manager) newGroup(id string) (*processGroup, error) {
	group, err := newProcessGroup(m.root, id)
	if err != nil {
		return nil, err
	}
	return group, m.hold(id, group)
}

// join returns the group of the recorded voice and keeps it running from now on.
// The group is nil if the voice does not run or runs outside a group.
func (m *Manager) join(installed Installed) (*processGroup, error) {
	id := installed.RecipeID
	m.mu.Lock()
	group, closed := m.groups[id], m.closed
	m.mu.Unlock()
	if closed {
		return nil, errShuttingDown
	}
	if group != nil && group.id == installed.Job {
		return group, nil
	}
	group, err := joinProcessGroup(m.root, id, installed.Job)
	if err != nil || group == nil {
		return nil, err
	}
	return group, m.hold(id, group)
}

// hold replaces the group that this process keeps for the voice.
func (m *Manager) hold(id string, group *processGroup) error {
	m.mu.Lock()
	previous := m.groups[id]
	closed := m.closed
	if !closed {
		m.groups[id] = group
	}
	m.mu.Unlock()
	if closed {
		group.close(func() {})
		return errShuttingDown
	}
	if previous != nil {
		previous.close(func() {})
	}
	return nil
}

// leave stops keeping the voice running. It ends when nobody else uses it.
func (m *Manager) leave(id string) {
	m.mu.Lock()
	group := m.groups[id]
	delete(m.groups, id)
	m.mu.Unlock()
	if group != nil {
		group.close(func() {
			if installed, ok := m.InstalledByID(id); ok {
				m.killRecordedProcess(installed)
			}
		})
	}
}

// StopAll is for the end of the program: voices that no other PicoClaw process
// uses end, and this manager starts no more of them.
func (m *Manager) StopAll() {
	m.mu.Lock()
	m.closed = true
	ids := make([]string, 0, len(m.groups))
	for id := range m.groups {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.leave(id)
	}
}

// ensureRunning needs the start lock.
func (m *Manager) ensureRunning(ctx context.Context, id string) error {
	// Another process may have changed the entry before it gave up the lock.
	installed, ok := m.InstalledByID(id)
	if !ok {
		return fmt.Errorf("local TTS model %q is not installed", id)
	}
	group, err := m.join(installed)
	if err != nil {
		return err
	}

	recorded := m.isSidecarProcess(installed.PID, installed)
	switch {
	case recorded && !group.contains(installed.PID):
		// Nothing would end it together with PicoClaw.
		logger.InfoCF("tts", "Restarting a voice that an older version left running",
			map[string]any{"model": id, "pid": installed.PID})
	case m.healthy(installed):
		if !recorded {
			// It knows the secret token, so it is a voice of ours, but there is no
			// process that could be stopped safely.
			logger.WarnCF("tts", "The running voice is not the recorded process; using it as it is",
				map[string]any{"model": id, "pid": installed.PID})
		}
		return nil
	case recorded || group.running():
		ready, err := m.waitForAnswer(ctx, installed)
		if ready || err != nil {
			return err
		}
	}

	m.stopProcesses(installed, group)
	if err := writeServerScript(m.serverPath()); err != nil {
		return err
	}
	return m.start(&installed)
}

// waitForAnswer gives a silent voice time. It returns false once the voice may be
// stopped: it stayed silent and no request, also of another process, uses it.
func (m *Manager) waitForAnswer(ctx context.Context, installed Installed) (bool, error) {
	silentUntil := time.Now().Add(m.silentAfter)
	for {
		if m.healthy(installed) {
			return true, nil
		}
		if time.Now().After(silentUntil) {
			busy, err := filelock.Try(m.runPath(installed.RecipeID, "busy"), false)
			if err == nil {
				// New requests also need the start lock now.
				busy.Unlock()
				return false, nil
			}
			if !errors.Is(err, filelock.ErrLocked) {
				return false, err
			}
		}
		select {
		case <-ctx.Done():
			return false, fmt.Errorf("the local TTS model does not answer: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// start needs the start lock. When it fails nothing is left running.
func (m *Manager) start(installed *Installed) error {
	if _, err := os.Stat(m.serverPath()); err != nil {
		return fmt.Errorf("local TTS server script is missing: %w", err)
	}
	modelRel := localModelFile(installed.Dir)
	if modelRel == "" {
		modelRel = "onnx/model.onnx"
	}
	if _, err := os.Stat(filepath.Join(installed.Dir, filepath.FromSlash(modelRel))); err != nil {
		return fmt.Errorf("model file is missing: %w", err)
	}
	venvPython := m.pythonFor(*installed)
	if _, err := os.Stat(venvPython); err != nil {
		return fmt.Errorf("Python environment is missing: %w", err)
	}
	if err := os.MkdirAll(m.logsDir(), 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(m.logPath(installed.RecipeID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	adapter := strings.TrimSpace(installed.Adapter)
	if adapter == "" {
		adapter = "clarvia"
	}
	cmd := exec.Command(
		venvPython,
		m.serverPath(),
		"--model-dir", installed.Dir,
		"--port", strconv.Itoa(installed.Port),
		"--token", installed.Token,
		"--adapter", adapter,
	)
	if exe, _ := m.espeakAvailable(); exe != "" {
		cmd.Args = append(cmd.Args, "--espeak", exe)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	hideWindow(cmd)
	group, err := m.newGroup(installed.RecipeID)
	if err != nil {
		_ = logFile.Close()
		return err
	}
	if err := group.start(cmd); err != nil {
		_ = logFile.Close()
		m.leave(installed.RecipeID)
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		_ = logFile.Close()
		close(exited)
	}()

	installed.PID, installed.Job = cmd.Process.Pid, group.id
	err = m.recordProcess(*installed)
	if err == nil {
		err = m.waitUntilReady(*installed, exited)
	}
	if err != nil {
		m.stopProcesses(*installed, group)
		// It is still a child of this process, so its ID cannot belong to another.
		_ = cmd.Process.Kill()
		m.leave(installed.RecipeID)
		installed.PID, installed.Job = 0, ""
		return err
	}
	return nil
}

func (m *Manager) waitUntilReady(installed Installed, exited <-chan struct{}) error {
	timeout := time.NewTimer(m.startTimeout)
	defer timeout.Stop()
	for {
		if m.healthy(installed) {
			return nil
		}
		select {
		case <-exited:
			return fmt.Errorf("local TTS server stopped while starting; see %s", m.logPath(installed.RecipeID))
		case <-timeout.C:
			return fmt.Errorf("local TTS server did not become ready; see %s", m.logPath(installed.RecipeID))
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// startInstalled starts a model that was just installed and adds it to the
// registry once it works.
func (m *Manager) startInstalled(ctx context.Context, installed *Installed) error {
	id := installed.RecipeID
	starting, err := filelock.Wait(ctx, m.runPath(id, "start"), false)
	if err != nil {
		return err
	}
	defer starting.Unlock()
	if previous, ok := m.InstalledByID(id); ok {
		group, err := m.join(previous)
		if err != nil {
			return err
		}
		// Let running requests finish, but do not wait forever for them.
		waitCtx, cancel := context.WithTimeout(ctx, forceTimeout)
		busy, err := filelock.Wait(waitCtx, m.runPath(id, "busy"), false)
		cancel()
		if err == nil {
			busy.Unlock()
		}
		m.stopProcesses(previous, group)
	}
	if err := writeServerScript(m.serverPath()); err != nil {
		return err
	}
	m.markUsed(id)
	if err := m.start(installed); err != nil {
		return err
	}
	return m.saveRegistry(*installed)
}

// stopProcesses needs the start lock. It returns when the processes are gone.
func (m *Manager) stopProcesses(installed Installed, group *processGroup) {
	group.terminate()
	m.killRecordedProcess(installed)
	deadline := time.Now().Add(exitTimeout)
	for (group.running() || m.isSidecarProcess(installed.PID, installed)) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if err := m.recordProcess(Installed{RecipeID: installed.RecipeID}); err != nil {
		logger.WarnCF("tts", "Could not clear the process ID of a voice",
			map[string]any{"model": installed.RecipeID, "error": err.Error()})
	}
}

// Stop ends the voice, also when another PicoClaw process uses it.
func (m *Manager) Stop(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), forceTimeout)
	defer cancel()
	_ = m.stopAnd(ctx, id, func() error { return nil })
}

// stopAnd ends the voice and runs then before anybody can start it again.
func (m *Manager) stopAnd(ctx context.Context, id string, then func() error) error {
	starting, err := filelock.Wait(ctx, m.runPath(id, "start"), false)
	if err != nil {
		return err
	}
	defer starting.Unlock()
	if installed, ok := m.InstalledByID(id); ok {
		group, err := m.join(installed)
		if err != nil {
			return err
		}
		m.stopProcesses(installed, group)
	}
	m.leave(id)
	return then()
}

func (m *Manager) startIdleReaper() {
	m.idleOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				m.reapIdle()
			}
		}()
	})
}

func (m *Manager) reapIdle() {
	for _, installed := range m.Installed() {
		switch {
		case m.uses(installed.RecipeID):
			if m.idleAfter > 0 && m.idle(installed.RecipeID) {
				m.stopUnused(installed.RecipeID, m.idle)
			}
		case m.isSidecarProcess(installed.PID, installed):
			m.stopUnused(installed.RecipeID, m.leftByOldVersion)
		}
	}
}

// leftByOldVersion reports whether the voice runs outside its process group, as
// the versions before 0.1.68 started it. Nobody would stop it.
func (m *Manager) leftByOldVersion(id string) bool {
	installed, ok := m.InstalledByID(id)
	if !ok || !m.isSidecarProcess(installed.PID, installed) {
		return false
	}
	group, err := m.join(installed)
	return err == nil && !group.contains(installed.PID)
}

// stopUnused stops the voice if the condition is still true while nobody, also no
// other process, starts or uses it.
func (m *Manager) stopUnused(id string, condition func(string) bool) {
	starting, err := filelock.Try(m.runPath(id, "start"), false)
	if err != nil {
		return
	}
	defer starting.Unlock()
	busy, err := filelock.Try(m.runPath(id, "busy"), false)
	if err != nil {
		return
	}
	defer busy.Unlock()
	keep := m.uses(id)
	if condition(id) {
		installed, _ := m.InstalledByID(id)
		if group, err := m.join(installed); err == nil {
			m.stopProcesses(installed, group)
		}
		keep = false
	}
	if !keep {
		m.leave(id)
	}
}

// healthClient gives up early when nothing listens. Windows needs two seconds to
// refuse such a connection, and even a busy voice accepts one at once.
var healthClient = &http.Client{
	Timeout: 2 * time.Second,
	Transport: &http.Transport{
		DialContext:       (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext,
		DisableKeepAlives: true,
	},
}

func (m *Manager) healthy(installed Installed) bool {
	if installed.Port <= 0 {
		return false
	}
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/health", installed.Port), nil)
	if err != nil {
		return false
	}
	if installed.Token != "" {
		req.Header.Set("Authorization", "Bearer "+installed.Token)
	}
	resp, err := healthClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var payload struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false
	}
	return payload.Status == "ok" && payload.Version == sidecarVersion
}

// isSidecarProcess reports whether pid is the sidecar of this installed model.
// The system reuses process IDs, so a recorded one may belong to any program by
// now. Anything that cannot be verified is treated as not ours.
func (m *Manager) isSidecarProcess(pid int, installed Installed) bool {
	if pid <= 0 {
		return false
	}
	commandLine, err := processCommandLine(pid)
	return err == nil && m.isSidecarCommand(commandLine, installed)
}

func (m *Manager) isSidecarCommand(commandLine string, installed Installed) bool {
	return installed.Dir != "" && installed.Token != "" &&
		strings.Contains(commandLine, filepath.Base(m.serverPath())) &&
		strings.Contains(commandLine, installed.Dir) &&
		strings.Contains(commandLine, installed.Token)
}

// killRecordedProcess stops the process whose ID was saved in the registry,
// possibly by an earlier run of the application.
func (m *Manager) killRecordedProcess(installed Installed) {
	if installed.PID <= 0 {
		return
	}
	if !killProcessTree(installed.PID, func(commandLine string) bool {
		return m.isSidecarCommand(commandLine, installed)
	}) {
		logger.InfoCF("tts", "Recorded sidecar process is gone or not ours; leaving it alone",
			map[string]any{"model": installed.RecipeID, "pid": installed.PID})
	}
}

// runInGroup runs a helper program of an installation. It also ends when
// PicoClaw ends.
func runInGroup(group *processGroup, cmd *exec.Cmd) ([]byte, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	hideWindow(cmd)
	if err := group.start(cmd); err != nil {
		return nil, err
	}
	err := cmd.Wait()
	return out.Bytes(), err
}

// The registry is read and written by several processes. A change takes only
// milliseconds, but much longer on a busy computer.
func (m *Manager) lockRegistry(shared bool) (*filelock.Lock, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return filelock.Wait(ctx, filepath.Join(m.root, "run", "registry.lock"), shared)
}

func (m *Manager) loadRegistry() map[string]Installed {
	if _, err := os.Stat(m.registryPath()); err != nil {
		return map[string]Installed{} // do not create folders just for looking
	}
	if lock, err := m.lockRegistry(true); err == nil {
		defer lock.Unlock()
	}
	registry, err := m.readRegistry()
	if err != nil {
		logger.WarnCF("tts", "Could not read the list of installed voices", map[string]any{"error": err.Error()})
		return map[string]Installed{}
	}
	return registry
}

func (m *Manager) readRegistry() (map[string]Installed, error) {
	registry := map[string]Installed{}
	data, err := os.ReadFile(m.registryPath())
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(data)) == 0) {
		return registry, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &registry); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", m.registryPath(), err)
	}
	if registry == nil {
		registry = map[string]Installed{}
	}
	return registry, nil
}

// updateRegistry changes the registry. A registry that cannot be read is not
// replaced, because that would forget every installed voice.
func (m *Manager) updateRegistry(change func(map[string]Installed) error) error {
	lock, err := m.lockRegistry(false)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	registry, err := m.readRegistry()
	if err != nil {
		return err
	}
	if err := change(registry); err != nil {
		return err
	}
	data, err := json.MarshalIndent(registry, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(m.registryPath(), data, 0o644)
}

func (m *Manager) saveRegistry(installed Installed) error {
	return m.updateRegistry(func(registry map[string]Installed) error {
		registry[installed.RecipeID] = installed
		return nil
	})
}

// recordProcess saves the process ID and group and keeps the rest of the entry. It
// does nothing for a model that is not installed yet.
func (m *Manager) recordProcess(process Installed) error {
	return m.updateRegistry(func(registry map[string]Installed) error {
		if installed, ok := registry[process.RecipeID]; ok {
			installed.PID, installed.Job = process.PID, process.Job
			registry[process.RecipeID] = installed
		}
		return nil
	})
}
