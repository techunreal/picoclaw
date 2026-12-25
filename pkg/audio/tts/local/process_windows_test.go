package local

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func processAlive(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	const stillActive = 259
	return windows.GetExitCodeProcess(handle, &code) == nil && code == stillActive
}

func TestVoiceEndsWhenEveryUserIsKilled(t *testing.T) {
	root := newRoot(t, "voice")
	// A program that outlives PicoClaw must not keep the voice alive.
	pidFile := filepath.Join(root, "bystander")
	t.Setenv(bystanderEnv, pidFile)
	t.Cleanup(func() {
		data, _ := os.ReadFile(pidFile)
		pid, err := strconv.Atoi(string(data))
		if err != nil {
			t.Fatal(err)
		}
		if !processAlive(pid) {
			t.Error("the other program ended too")
		}
		killProcessTree(pid)
		waitExit(t, pid)
	})
	m := NewManager(root)
	first := startOwner(t, root)
	t.Setenv(bystanderEnv, "")
	second := startOwner(t, root)
	pids := startedPIDs(t, m, "voice")[0]

	_ = first.cmd.Process.Kill()
	_ = first.cmd.Wait()
	installed, _ := m.InstalledByID("voice")
	if !m.healthy(installed) || !processAlive(pids[0]) || !processAlive(pids[1]) {
		t.Fatal("the voice ended while another process still uses it")
	}
	_ = second.cmd.Process.Kill()
	_ = second.cmd.Wait()
	waitExit(t, pids[0], pids[1])
}

// startOldVoice starts the voice as the versions before 0.1.68 did, outside a job.
func startOldVoice(t *testing.T, m *Manager) {
	t.Helper()
	installed, _ := m.InstalledByID("voice")
	cmd := exec.Command(pythonIn(m.venvDir()), m.serverPath(),
		"--model-dir", installed.Dir, "--port", strconv.Itoa(installed.Port), "--token", installed.Token)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	installed.PID = cmd.Process.Pid
	if err := m.saveRegistry(installed); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the old voice", func() bool {
		return len(startedPIDs(t, m, "voice")) == 1 &&
			(fileExists(filepath.Join(installed.Dir, "wait")) || m.healthy(installed))
	})
}

func TestSlowVoiceOfAnOldVersionIsReplacedToo(t *testing.T) {
	m := NewManager(newRoot(t, "voice"))
	t.Cleanup(m.StopAll)
	m.silentAfter = time.Hour // it must not wait for an answer of the old voice
	setFile(t, m, "voice", "wait", true)
	startOldVoice(t, m)

	used := make(chan struct{})
	go func() {
		defer close(used)
		use(t, m, "voice")()
	}()
	old := startedPIDs(t, m, "voice")[0]
	waitExit(t, old[0], old[1])
	setFile(t, m, "voice", "wait", false)
	<-used
	m.StopAll()
	for _, pids := range startedPIDs(t, m, "voice") {
		waitExit(t, pids[0], pids[1])
	}
}

func TestVoiceOfAnOldVersionIsReplaced(t *testing.T) {
	m := NewManager(newRoot(t, "voice"))
	t.Cleanup(m.StopAll)
	startOldVoice(t, m)

	use(t, m, "voice")()
	starts := startedPIDs(t, m, "voice")
	if len(starts) != 2 {
		t.Fatalf("the voice was started %d times, want 2", len(starts))
	}
	waitExit(t, starts[0][0], starts[0][1])
	m.StopAll()
	waitExit(t, starts[1][0], starts[1][1])
}

func TestUnusedVoiceOfAnOldVersionIsStopped(t *testing.T) {
	m := NewManager(newRoot(t, "voice"))
	startOldVoice(t, m)
	m.reapIdle()
	waitExit(t, startedPIDs(t, m, "voice")[0][0], startedPIDs(t, m, "voice")[0][1])

	// The voice of another process of this version is left alone.
	other := startOwner(t, m.root)
	pids := startedPIDs(t, m, "voice")[1]
	m.reapIdle()
	if !processAlive(pids[0]) || !processAlive(pids[1]) {
		t.Error("the voice of another process was stopped")
	}
	other.quit(t)
}

func TestKillProcessTreeNeedsNoOtherProgram(t *testing.T) {
	m := NewManager(newRoot(t, "voice"))
	setFile(t, m, "voice", "wait", true)
	startOldVoice(t, m)
	pids := startedPIDs(t, m, "voice")[0]
	t.Setenv("PATH", t.TempDir()) // no taskkill
	killProcessTree(pids[0])
	waitExit(t, pids[0], pids[1])
}
