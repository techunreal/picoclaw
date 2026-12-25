package local

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The test binary also plays the other programs of these tests: the Python of a
// voice, and a second PicoClaw process that uses the same voices.
const (
	childEnv = "PICOCLAW_TTS_TEST_CHILD"
	ownerEnv = "PICOCLAW_TTS_TEST_OWNER"
	// A file for the ID of a process that the owner leaves behind.
	bystanderEnv = "PICOCLAW_TTS_TEST_BYSTANDER"
	// The owner installs an environment, and pip does not get further than
	// writing its two process IDs to this file.
	stuckPipEnv = "PICOCLAW_TTS_TEST_STUCK_PIP"

	// Only an upper limit; the tests continue as soon as the event happens.
	eventTimeout = 3 * time.Minute
)

func TestMain(m *testing.M) {
	switch {
	case len(os.Args) > 1 && filepath.Base(os.Args[1]) == "server.py":
		runFakePython()
	case len(os.Args) > 2 && os.Args[1] == "-m":
		runFakeModule(os.Args[2], os.Args[3:])
	case os.Getenv(ownerEnv) != "":
		runOwner(os.Getenv(ownerEnv))
	default:
		os.Exit(m.Run())
	}
}

// runFakePython behaves like the python.exe of a venv on Windows: it starts the
// real interpreter as a child. Files in the model folder control the child.
func runFakePython() {
	args := map[string]string{}
	for i := 2; i+1 < len(os.Args); i += 2 {
		args[os.Args[i]] = os.Args[i+1]
	}
	dir := args["--model-dir"]
	if os.Getenv(childEnv) == "" {
		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		cmd.Env = append(os.Environ(), childEnv+"=1")
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		pids, err := os.OpenFile(filepath.Join(dir, "pids"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			panic(err)
		}
		fmt.Fprintln(pids, os.Getpid(), cmd.Process.Pid)
		pids.Close()
		_ = cmd.Wait()
		return
	}
	// The tests count the starts, so the parent has to write down this one first.
	recorded := func() bool {
		data, _ := os.ReadFile(filepath.Join(dir, "pids"))
		return strings.Contains(string(data), fmt.Sprintf(" %d\n", os.Getpid()))
	}
	for !recorded() || fileExists(filepath.Join(dir, "wait")) {
		time.Sleep(10 * time.Millisecond)
	}
	_ = http.ListenAndServe("127.0.0.1:"+args["--port"], http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			for fileExists(filepath.Join(dir, "silent")) {
				time.Sleep(10 * time.Millisecond)
			}
			if r.Header.Get("Authorization") != "Bearer "+args["--token"] {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "version": sidecarVersion})
		}))
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// newRoot creates a voice folder with installed voices that use the fake Python.
func newRoot(t *testing.T, ids ...string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "tts")
	m := NewManager(root)
	python := pythonIn(m.venvDir())
	for _, dir := range []string{filepath.Dir(python), m.logsDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(os.Args[0], python); err != nil {
		data, readErr := os.ReadFile(os.Args[0])
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(python, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeServerScript(m.serverPath()); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		port, err := freePort()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(m.modelDir(id), "onnx"), 0o755); err != nil {
			t.Fatal(err)
		}
		setFile(t, m, id, "onnx/model.onnx", true)
		if err := m.saveRegistry(Installed{
			RecipeID: id, Dir: m.modelDir(id), Venv: m.venvDir(), Port: port, Token: "token-" + id,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Whatever a failing test left behind; the folder cannot be deleted before.
	t.Cleanup(func() {
		for _, id := range ids {
			for _, pids := range startedPIDs(t, m, id) {
				for _, pid := range pids {
					killProcessTree(pid, func(line string) bool { return strings.Contains(line, root) })
					waitExit(t, pid)
				}
			}
		}
	})
	return root
}

func setFile(t *testing.T, m *Manager, id, name string, exists bool) {
	t.Helper()
	path := filepath.Join(m.modelDir(id), filepath.FromSlash(name))
	var err error
	if exists {
		err = os.WriteFile(path, []byte("x"), 0o644)
	} else {
		err = os.Remove(path)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// startedPIDs returns the two process IDs of every start of a voice.
func startedPIDs(t *testing.T, m *Manager, id string) [][2]int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(m.modelDir(id), "pids"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out [][2]int
	for _, line := range strings.Split(string(data), "\n") {
		var pids [2]int
		if n, _ := fmt.Sscan(line, &pids[0], &pids[1]); n == 2 {
			out = append(out, pids)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(eventTimeout); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for: %s", what)
		}
	}
}

func waitExit(t *testing.T, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		waitFor(t, fmt.Sprintf("exit of process %d", pid), func() bool { return !processAlive(pid) })
	}
}

func use(t *testing.T, m *Manager, id string) (release func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), eventTimeout)
	defer cancel()
	release, err := m.Acquire(ctx, id)
	if err != nil {
		t.Fatalf("Acquire(%s): %v", id, err)
	}
	return release
}

func finish(t *testing.T, what string, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(eventTimeout):
		t.Fatalf("%s waited for a voice that is starting", what)
	}
}

func TestStartingVoiceDoesNotHoldUpTheRest(t *testing.T) {
	m := NewManager(newRoot(t, "slow", "fast"))
	t.Cleanup(m.StopAll)
	m.startTimeout = time.Hour // whoever waits for the slow voice waits too long
	setFile(t, m, "slow", "wait", true)

	started := make(chan struct{})
	go func() {
		defer close(started)
		release, err := m.Acquire(t.Context(), "slow")
		if err != nil {
			t.Errorf("slow voice: %v", err)
			return
		}
		release()
	}()
	waitFor(t, "start of the slow voice", func() bool { return len(startedPIDs(t, m, "slow")) == 1 })

	finish(t, "the status", func() { m.Status(); m.Installed() })
	finish(t, "another voice", func() { use(t, m, "fast")() })

	setFile(t, m, "slow", "wait", false)
	<-started
}

func TestVoiceThatDoesNotGetReadyIsStopped(t *testing.T) {
	m := NewManager(newRoot(t, "voice"))
	t.Cleanup(m.StopAll)
	m.startTimeout = 500 * time.Millisecond
	setFile(t, m, "voice", "wait", true)

	// The process may need longer than the limit to begin on a busy computer.
	waitFor(t, "a start that reached Python", func() bool {
		if _, err := m.Acquire(t.Context(), "voice"); err == nil {
			t.Fatal("a voice that is not ready was accepted")
		}
		m.startTimeout *= 2
		return len(startedPIDs(t, m, "voice")) > 0
	})
	for _, pids := range startedPIDs(t, m, "voice") {
		waitExit(t, pids[0], pids[1])
	}
	if installed, ok := m.InstalledByID("voice"); !ok || installed.PID != 0 {
		t.Errorf("registry entry = %+v, %v; want it without a PID", installed, ok)
	}
}

func TestSimultaneousUsersStartOneVoice(t *testing.T) {
	root := newRoot(t, "voice")
	managers := []*Manager{NewManager(root), NewManager(root)}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() { use(t, managers[i%2], "voice")() })
	}
	wg.Wait()
	if starts := startedPIDs(t, managers[0], "voice"); len(starts) != 1 {
		t.Errorf("the voice was started %d times", len(starts))
	}
	for _, m := range managers {
		m.StopAll()
	}
}

func makeIdle(t *testing.T, m *Manager, id string) {
	t.Helper()
	old := time.Now().Add(-2 * m.IdleTimeout())
	if err := os.Chtimes(m.runPath(id, "used"), old, old); err != nil {
		t.Fatal(err)
	}
}

func TestIdleStopKnowsWhatTheOtherProcessDoes(t *testing.T) {
	root := newRoot(t, "voice")
	launcher, gateway := NewManager(root), NewManager(root)
	t.Cleanup(launcher.StopAll)
	t.Cleanup(gateway.StopAll)

	use(t, launcher, "voice")()
	pids := startedPIDs(t, launcher, "voice")[0]
	running := func() bool { return processAlive(pids[0]) && processAlive(pids[1]) }

	release := use(t, gateway, "voice")
	makeIdle(t, launcher, "voice")
	launcher.reapIdle()
	if !running() {
		t.Fatal("the launcher stopped a voice that the gateway is using")
	}
	release()
	launcher.reapIdle()
	if !running() {
		t.Fatal("the launcher stopped a voice that the gateway used just now")
	}
	makeIdle(t, launcher, "voice")
	launcher.reapIdle()
	waitExit(t, pids[0], pids[1])
	if installed, _ := gateway.InstalledByID("voice"); installed.PID != 0 {
		t.Errorf("recorded PID = %d, want 0", installed.PID)
	}
	gateway.reapIdle()

	use(t, gateway, "voice")()
	if starts := startedPIDs(t, gateway, "voice"); len(starts) != 2 {
		t.Errorf("the voice was started %d times, want 2", len(starts))
	}
}

func TestSilentVoiceIsReplacedOnlyWhenNobodyUsesIt(t *testing.T) {
	root := newRoot(t, "voice")
	launcher, gateway := NewManager(root), NewManager(root)
	t.Cleanup(launcher.StopAll)
	t.Cleanup(gateway.StopAll)
	launcher.silentAfter = 100 * time.Millisecond

	release := use(t, gateway, "voice")
	old := startedPIDs(t, gateway, "voice")[0]
	setFile(t, gateway, "voice", "silent", true)

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if _, err := launcher.Acquire(ctx, "voice"); err == nil {
		t.Fatal("a silent voice was accepted")
	}
	if !processAlive(old[0]) || !processAlive(old[1]) {
		t.Fatal("the launcher stopped a voice that the gateway is using")
	}

	release()
	result := make(chan error, 1)
	go func() {
		release, err := launcher.Acquire(t.Context(), "voice")
		if err == nil {
			release()
		}
		result <- err
	}()
	waitExit(t, old[0], old[1])
	setFile(t, gateway, "voice", "silent", false)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestVoiceFoldersDoNotShareProcesses(t *testing.T) {
	first, second := NewManager(newRoot(t, "voice")), NewManager(newRoot(t, "voice"))
	t.Cleanup(second.StopAll)
	use(t, first, "voice")()
	use(t, second, "voice")()
	pids := startedPIDs(t, first, "voice")[0]
	first.StopAll()
	waitExit(t, pids[0], pids[1])
	other := startedPIDs(t, second, "voice")[0]
	if !processAlive(other[0]) || !processAlive(other[1]) {
		t.Error("closing one PicoClaw stopped the voice of another")
	}
}

func TestReinstallWhileTheVoiceIsUsed(t *testing.T) {
	m := NewManager(newRoot(t, "voice", "other"))
	t.Cleanup(m.StopAll)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { use(t, m, "voice")() })
		wg.Go(func() { use(t, m, "other")() })
		wg.Go(func() { m.Stop("other") })
	}
	installed, _ := m.InstalledByID("voice")
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	installed.Port, installed.Token = port, "new-token"
	if err := m.startInstalled(t.Context(), &installed); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if got, _ := m.InstalledByID("voice"); got.Token != "new-token" {
		t.Errorf("token = %q, want the new one", got.Token)
	}
	use(t, m, "voice")()
}

func TestRegistryKeepsEveryEntry(t *testing.T) {
	root := t.TempDir()
	managers := []*Manager{NewManager(root), NewManager(root)}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if err := managers[i%2].saveRegistry(Installed{RecipeID: strconv.Itoa(i)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := len(managers[0].Installed()); got != 40 {
		t.Errorf("%d of 40 entries are left", got)
	}

	path := managers[0].registryPath()
	if err := os.WriteFile(path, []byte("{damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := managers[0].saveRegistry(Installed{RecipeID: "new"}); err == nil {
		t.Error("a registry that cannot be read was replaced")
	}
	if data, _ := os.ReadFile(path); string(data) != "{damaged" {
		t.Errorf("registry = %q", data)
	}
}

// owner is another PicoClaw process that uses the voices of a folder.
type owner struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func startOwner(t *testing.T, root string) *owner {
	t.Helper()
	return startOwnerWith(t, root, (*exec.Cmd).Start)
}

func startOwnerWith(t *testing.T, root string, start func(*exec.Cmd) error) *owner {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), ownerEnv+"="+root)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := start(cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("the other process said %q, %v", line, err)
	}
	return &owner{cmd, stdin}
}

// runOwner uses the voice once and then waits: a closed stdin is a normal exit.
func runOwner(root string) {
	m := NewManager(root)
	if os.Getenv(stuckPipEnv) != "" {
		_, err := m.ensurePythonEnv(context.Background(), testPython(), Recipe{ID: "voice"})
		fmt.Println("the installation ended:", err)
		os.Exit(1)
	}
	release, err := m.Acquire(context.Background(), "voice")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	release()
	if os.Getenv(bystanderEnv) != "" {
		// Any other program that PicoClaw runs, with inherited output.
		cmd := exec.Command(os.Args[0], "-test.run=^TestSidecarHelperProcess$")
		cmd.Env = append(os.Environ(), ownerEnv+"=", "PICOCLAW_TTS_TEST_HELPER=1")
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			panic(err)
		}
		_ = os.WriteFile(os.Getenv(bystanderEnv), []byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
	m.StopAll()
}

func (o *owner) quit(t *testing.T) {
	t.Helper()
	o.stdin.Close()
	if err := o.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceEndsWithTheLastProcessThatUsesIt(t *testing.T) {
	for _, starterFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("starter first %v", starterFirst), func(t *testing.T) {
			root := newRoot(t, "voice")
			m := NewManager(root)
			first := startOwner(t, root)
			second := startOwner(t, root)
			pids := startedPIDs(t, m, "voice")
			if len(pids) != 1 {
				t.Fatalf("the voice was started %d times", len(pids))
			}
			if !starterFirst {
				first, second = second, first
			}
			first.quit(t)
			installed, _ := m.InstalledByID("voice")
			if !m.healthy(installed) || !processAlive(pids[0][0]) {
				t.Fatal("the voice ended while another process still uses it")
			}
			second.quit(t)
			waitExit(t, pids[0][0], pids[0][1])
		})
	}
}

func TestDeletingAVoiceThatIsInUse(t *testing.T) {
	root := newRoot(t, "voice", "neighbor", "separate")
	m := NewManager(root)
	t.Cleanup(m.StopAll)
	// One of the voices that stay shares the environment, one has its own.
	separateEnv := filepath.Join(root, "venvs", "separate")
	if err := os.CopyFS(separateEnv, os.DirFS(m.venvDir())); err != nil {
		t.Fatal(err)
	}
	separate, _ := m.InstalledByID("separate")
	separate.Venv = separateEnv
	if err := os.Chmod(pythonIn(separateEnv), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.saveRegistry(separate); err != nil {
		t.Fatal(err)
	}

	gateway := startOwner(t, root) // keeps the voice running as well
	release := use(t, m, "voice")  // a request that is not finished
	defer release()
	use(t, m, "neighbor")()
	use(t, m, "separate")()
	deleted := startedPIDs(t, m, "voice")[0]
	stay := map[string][2]int{}
	for _, id := range []string{"neighbor", "separate"} {
		stay[id] = startedPIDs(t, m, id)[0]
	}

	if err := m.Uninstall(t.Context(), "voice"); err != nil {
		t.Fatal(err)
	}
	waitExit(t, deleted[0], deleted[1])
	if fileExists(m.modelDir("voice")) {
		t.Error("the files of the voice are still there")
	}
	if _, ok := m.InstalledByID("voice"); ok {
		t.Error("the voice is still in the registry")
	}
	if _, err := m.Acquire(t.Context(), "voice"); err == nil {
		t.Error("a deleted voice can be used")
	}
	for id, pids := range stay {
		installed, ok := m.InstalledByID(id)
		if !ok || installed.PID != pids[0] || !processAlive(pids[0]) || !processAlive(pids[1]) {
			t.Errorf("%s does not run any more: %+v, %v", id, installed, ok)
		}
		if !fileExists(pythonIn(installed.Venv)) || !fileExists(filepath.Join(installed.Dir, "onnx", "model.onnx")) {
			t.Errorf("files of %s are missing", id)
		}
		use(t, m, id)()
		if starts := len(startedPIDs(t, m, id)); starts != 1 {
			t.Errorf("%s was started %d times", id, starts)
		}
	}
	gateway.quit(t)
}
