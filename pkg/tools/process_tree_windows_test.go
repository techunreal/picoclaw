//go:build windows

package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/isolation"
)

// stepsCommand waits for a child and would then write late.txt. The other children
// start after that one. Ending the processes one by one from the leaves then takes long
// enough for PowerShell to reach the next step, as it can on a busy computer.
func stepsCommand(dir string) string {
	return `$p = [powershell]::Create().AddScript("1..25 | ForEach-Object { ` +
		`Start-Process ping -NoNewWindow -ArgumentList '-n','60','127.0.0.1' }; ` +
		`[IO.File]::WriteAllText('` + filepath.Join(dir, "started.txt") + `','x')"); ` +
		`$null = $p.BeginInvoke(); ` +
		`ping -n 60 127.0.0.1; [IO.File]::WriteAllText('` + filepath.Join(dir, "late.txt") + `','x')`
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Errorf("%s was not written", filepath.Base(path))
}

// commandProcess is a process that the test may end. The handle keeps its ID from being
// used again.
type commandProcess struct {
	pid    uint32
	name   string
	handle windows.Handle
}

// openTree opens the running processes of a command. Windows uses process IDs again, so
// a process counts only when it is younger than the one that is said to have started it.
func openTree(t *testing.T, root uint32) []commandProcess {
	t.Helper()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snapshot)
	children := map[uint32][]windows.ProcessEntry32{}
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry)
	}
	type node struct {
		pid     uint32
		started int64
	}
	first, started := openProcess(t, root, "powershell.exe", 0)
	if first == nil {
		t.Fatal("the command does not run")
	}
	found := []commandProcess{*first}
	for queue := []node{{root, started}}; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0].pid] {
			process, started := openProcess(t, child.ProcessID, windows.UTF16ToString(child.ExeFile[:]), queue[0].started)
			if process != nil {
				found = append(found, *process)
				queue = append(queue, node{child.ProcessID, started})
			}
		}
	}
	return found
}

// openProcess returns nil for a process that has ended or is older than notBefore.
func openProcess(t *testing.T, pid uint32, name string, notBefore int64) (*commandProcess, int64) {
	t.Helper()
	handle, err := windows.OpenProcess(
		windows.SYNCHRONIZE|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil, 0
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil ||
		created.Nanoseconds() < notBefore {
		_ = windows.CloseHandle(handle)
		return nil, 0
	}
	t.Cleanup(func() {
		_ = windows.TerminateProcess(handle, 1)
		_ = windows.CloseHandle(handle)
	})
	return &commandProcess{pid, name, handle}, created.Nanoseconds()
}

func requireEnded(t *testing.T, processes []commandProcess) {
	t.Helper()
	for _, process := range processes {
		if event, _ := windows.WaitForSingleObject(process.handle, 20_000); event != windows.WAIT_OBJECT_0 {
			t.Errorf("%s of the stopped command still runs", process.name)
		}
	}
}

func requireNoLateStep(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); err == nil {
		t.Error("the step after the stopped one ran")
	}
}

func TestExec_StopRunsNoFurtherStep(t *testing.T) {
	const runs = 3
	for name, stop := range map[string]func(t *testing.T, tool *ExecTool, dir string){
		"stopped by the user": func(t *testing.T, tool *ExecTool, dir string) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				waitForFile(t, filepath.Join(dir, "started.txt"))
				cancel()
			}()
			tool.Execute(ctx, map[string]any{"action": "run", "command": stepsCommand(dir)})
		},
		"timeout": func(t *testing.T, tool *ExecTool, dir string) {
			for timeout := 4 * time.Second; timeout < time.Minute; timeout *= 2 {
				tool.SetTimeout(timeout)
				result := tool.Execute(context.Background(), map[string]any{"action": "run", "command": stepsCommand(dir)})
				if !strings.Contains(result.ForLLM, "timed out") {
					t.Errorf("result = %q", result.ForLLM)
				}
				if _, err := os.Stat(filepath.Join(dir, "started.txt")); err == nil {
					return
				}
			}
			t.Error("the command did not start its children in time")
		},
		"background command": func(t *testing.T, tool *ExecTool, dir string) {
			pid, id := startInBackground(t, tool, stepsCommand(dir))
			waitForFile(t, filepath.Join(dir, "started.txt"))
			processes := openTree(t, uint32(pid))
			if result := tool.Execute(context.Background(), map[string]any{"action": "kill", "sessionId": id}); result.IsError {
				t.Error(result.ForLLM)
			}
			requireEnded(t, processes)
		},
	} {
		t.Run(name, func(t *testing.T) {
			for range runs {
				dir := t.TempDir()
				tool, err := NewExecTool(dir, false)
				if err != nil {
					t.Fatal(err)
				}
				stop(t, tool, dir)
				requireNoLateStep(t, dir)
			}
		})
	}
}

func startInBackground(t *testing.T, tool *ExecTool, command string) (pid int, id string) {
	t.Helper()
	result := tool.Execute(context.Background(), map[string]any{
		"action": "run", "background": "true", "command": command,
	})
	var started ExecResponse
	if err := json.Unmarshal([]byte(result.ForLLM), &started); err != nil {
		t.Fatalf("%v: %s", err, result.ForLLM)
	}
	session, err := tool.sessionManager.Get(started.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return session.PID, started.SessionID
}

// A child that starts before the command is in its job object would not be stopped with it.
func TestExec_CommandWaitsForItsJobObject(t *testing.T) {
	for _, isolated := range []bool{false, true} {
		t.Run("isolation "+strconv.FormatBool(isolated), func(t *testing.T) {
			dir := t.TempDir()
			if isolated {
				isolateCommands(t, dir)
			}
			suspended := false
			previous := beforeJoin
			beforeJoin = func(cmd *exec.Cmd) { suspended = isSuspended(t, uint32(cmd.Process.Pid)) }
			t.Cleanup(func() { beforeJoin = previous })

			tool, err := NewExecTool(dir, false)
			if err != nil {
				t.Fatal(err)
			}
			result := tool.Execute(context.Background(), map[string]any{"action": "run", "command": "echo done"})
			if !suspended {
				t.Error("the command ran before it was in its job object")
			}
			if result.IsError || strings.TrimSpace(result.ForLLM) != "done" {
				t.Errorf("result = %q", result.ForLLM)
			}
		})
	}
}

// The time can be over, or the user can stop, while the command is still being started.
func TestExec_StoppedWhileStarting(t *testing.T) {
	previous := beforeJoin
	t.Cleanup(func() { beforeJoin = previous })
	for name, timeout := range map[string]time.Duration{"timeout": time.Millisecond, "stopped": 0} {
		tool, err := NewExecTool(t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		tool.SetTimeout(timeout)
		ctx, cancel := context.WithCancel(context.Background())
		beforeJoin = func(cmd *exec.Cmd) {
			if timeout == 0 {
				cancel()
			}
			process, _ := openProcess(t, uint32(cmd.Process.Pid), "the command", 0)
			if process != nil { // or it has already ended
				requireEnded(t, []commandProcess{*process})
			}
		}
		result := tool.Execute(ctx, map[string]any{"action": "run", "command": "'ran'"})
		cancel()
		if !result.IsError || strings.Contains(result.ForLLM, "failed to start") ||
			strings.Contains(result.ForLLM, "timed out") != (timeout > 0) {
			t.Errorf("%s: result = %q", name, result.ForLLM)
		}
	}
}

func isSuspended(t *testing.T, pid uint32) bool {
	t.Helper()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(thread)
		// Both return how often the thread was suspended before the call.
		before, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("SuspendThread").Call(uintptr(thread))
		if _, err := windows.ResumeThread(thread); err != nil {
			t.Fatal(err)
		}
		return before == 1
	}
	t.Fatal("the command has no thread")
	return false
}

// A program whose parent already ended belongs to the command as well.
func TestExec_KillEndsOrphans(t *testing.T) {
	for _, isolated := range []bool{false, true} {
		t.Run("isolation "+strconv.FormatBool(isolated), func(t *testing.T) {
			dir := t.TempDir()
			if isolated {
				isolateCommands(t, dir)
			}
			tool, err := NewExecTool(dir, false)
			if err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(dir, "started.txt")
			// cmd starts the orphan, which writes its process ID, and ends.
			script := filepath.Join(dir, "orphan.ps1")
			if err := os.WriteFile(script, []byte(`[IO.File]::WriteAllText('`+marker+`', $PID); Start-Sleep 60`), 0o600); err != nil {
				t.Fatal(err)
			}
			pid, id := startInBackground(t, tool, `cmd /c start /b powershell -NoProfile -ExecutionPolicy Bypass -File '`+
				script+`'; ping -n 60 127.0.0.1`)
			waitForFile(t, marker)
			data, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal(err)
			}
			orphan, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			processes := openTree(t, uint32(pid))
			process, _ := openProcess(t, uint32(orphan), "orphan", 0)
			if process == nil {
				t.Fatal("the orphan has already ended")
			}
			processes = append(processes, *process)
			if result := tool.Execute(context.Background(), map[string]any{"action": "kill", "sessionId": id}); result.IsError {
				t.Error(result.ForLLM)
			}
			requireEnded(t, processes)
		})
	}
}

// isolateCommands switches the isolation on, which puts every command in a job object of
// its own. Isolated commands may only write where low integrity is enough.
func isolateCommands(t *testing.T, dir string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	for _, path := range []string{home, dir} {
		if out, err := exec.Command("icacls", path, "/setintegritylevel", "(OI)(CI)low").CombinedOutput(); err != nil {
			t.Fatalf("icacls: %v: %s", err, out)
		}
	}
	cfg := config.DefaultConfig()
	cfg.Isolation.Enabled = true
	isolation.Configure(cfg)
	t.Cleanup(func() { isolation.Configure(nil) })
}

// A program that a finished command left open, such as an editor, stays open.
func TestExec_FinishedCommandLeavesProgramsOpen(t *testing.T) {
	dir := t.TempDir()
	tool, err := NewExecTool(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	result := tool.Execute(context.Background(), map[string]any{
		"action": "run", "command": `(Start-Process ping -WindowStyle Hidden -PassThru -ArgumentList '-n','60','127.0.0.1').Id`,
	})
	pid, err := strconv.Atoi(strings.TrimSpace(result.ForLLM))
	if err != nil {
		t.Fatalf("result = %q", result.ForLLM)
	}
	program, _ := openProcess(t, uint32(pid), "ping", 0)
	if program == nil {
		t.Fatal("the program ended with the command")
	}
	if event, _ := windows.WaitForSingleObject(program.handle, 1000); event == windows.WAIT_OBJECT_0 {
		t.Error("the program ended with the command")
	}
}
