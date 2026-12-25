package local

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// anyProgram is for processes that the test itself has started.
func anyProgram(string) bool { return true }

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
		killProcessTree(pid, anyProgram)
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
	killProcessTree(pids[0], anyProgram)
	waitExit(t, pids[0], pids[1])
}

func TestInstallationThatIsKilledCanBeRepeated(t *testing.T) {
	root := newRoot(t, "other")
	m := NewManager(root)
	t.Cleanup(m.StopAll)
	use(t, m, "other")()
	env := filepath.Join(root, "venvs", environmentName("3.13"))

	pidFile := filepath.Join(root, "pip-pids")
	launcher := exec.Command(os.Args[0])
	launcher.Env = append(os.Environ(), ownerEnv+"="+root, stuckPipEnv+"="+pidFile)
	launcher.Stdout, launcher.Stderr = os.Stderr, os.Stderr
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pip", func() bool { return fileExists(pidFile) })
	var pip [2]int
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscan(string(data), &pip[0], &pip[1]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killProcessTree(pip[0], anyProgram); killProcessTree(pip[1], anyProgram) })
	if !processAlive(pip[0]) || !processAlive(pip[1]) || !fileExists(filepath.Join(env, "half-installed")) {
		t.Fatal("the installation is not in the middle of pip")
	}

	_ = launcher.Process.Kill()
	_ = launcher.Wait()
	waitExit(t, pip[0], pip[1])

	got, err := m.ensurePythonEnv(t.Context(), testPython(), Recipe{ID: "voice"})
	if err != nil || got != env {
		t.Fatalf("ensurePythonEnv() = %q, %v; want %q", got, err, env)
	}
	if fileExists(filepath.Join(env, "half-installed")) {
		t.Error("the new installation uses what the old one left behind")
	}
	if calls := pipCalls(t, env); len(calls) != 1 || !strings.Contains(calls[0], "--require-hashes") {
		t.Errorf("pip calls = %q", calls)
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.modelDir("voice"), "onnx"), 0o755); err != nil {
		t.Fatal(err)
	}
	setFile(t, m, "voice", "onnx/model.onnx", true)
	voice := &Installed{RecipeID: "voice", Dir: m.modelDir("voice"), Venv: env, Port: port, Token: "token-voice"}
	if err := m.startInstalled(t.Context(), voice); err != nil {
		t.Fatal(err)
	}
	use(t, m, "voice")()
	if starts := len(startedPIDs(t, m, "other")); starts != 1 {
		t.Errorf("the voice that was already installed was started %d times", starts)
	}
}

// The IDs of finished processes go to other programs, at any moment.
func TestOnlyRealChildrenAreEnded(t *testing.T) {
	pid, _ := startHelper(t)
	child, err := openForKill(uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(child)
	started, err := startTime(windows.CurrentProcess())
	if err != nil {
		t.Fatal(err)
	}
	childStarted, err := startTime(child)
	if err != nil {
		t.Fatal(err)
	}
	parent := uint32(os.Getpid())
	if !isChild(child, parent, started) {
		t.Error("a child was not recognized")
	}
	if isChild(child, parent+4, started) {
		t.Error("the child of another process was accepted")
	}
	if isChild(child, parent, childStarted+1) {
		t.Error("a process that is older than its parent was accepted")
	}
	if killProcessTree(pid, func(string) bool { return false }) || !processAlive(pid) {
		t.Error("a process was ended although the check refused it")
	}
}

// Windows does not let a job that was used below one job hold processes from
// another one, not even when it is empty again. PicoClaw can run in such jobs,
// for example when a terminal started it.
func TestProcessesInDifferentJobsShareAVoice(t *testing.T) {
	root := newRoot(t, "voice")
	m := NewManager(root)
	t.Cleanup(m.StopAll)
	startInJob := func(name string) *owner {
		job, err := newProcessGroup(t.TempDir(), name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { job.close(nil) })
		return startOwnerWith(t, root, job.start)
	}

	first := startInJob("first") // starts the voice and goes on
	m.Stop("voice")
	second := startInJob("second") // starts it again
	pids := startedPIDs(t, m, "voice")
	if len(pids) != 2 {
		t.Fatalf("the voice was started %d times, want 2", len(pids))
	}
	use(t, m, "voice")()
	first.quit(t)
	second.quit(t)
	if !processAlive(pids[1][0]) || !processAlive(pids[1][1]) {
		t.Error("the voice ended while this process still uses it")
	}
	if starts := startedPIDs(t, m, "voice"); len(starts) != 2 {
		t.Errorf("the voice was started %d times, want 2", len(starts))
	}
	m.StopAll()
	waitExit(t, pids[1][0], pids[1][1])
}
