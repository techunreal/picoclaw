//go:build !windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A program that left the process group is not ended with the command and keeps its output
// open. On Windows, a program that hangs in the system does the same. Stop must not wait
// for it.
func TestExec_StopDoesNotWaitForOutput(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is not installed")
	}
	tool, err := NewExecTool(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	tool.SetTimeout(time.Second)
	start := time.Now()
	result := tool.Execute(context.Background(), map[string]any{
		"action": "run", "command": "echo before; setsid sleep 40 & sleep 40",
	})
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("the stop took %v", took.Round(time.Second))
	}
	if !result.IsError {
		t.Errorf("result = %+v", result)
	}
}

// Until Stop or the time limit, the output of a program that the command left in the
// background belongs to the command, also when the shell itself has already ended.
func TestExec_WaitsForOutputAfterTheShell(t *testing.T) {
	for command, want := range map[string]string{
		"sleep 6 & echo ready":                "ready",
		"(sleep 4; echo late) & echo ready":   "ready\nlate",
		"(sleep 4; echo late >&2) & echo out": "out\n\nSTDERR:\nlate",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			tool, err := NewExecTool(t.TempDir(), false)
			if err != nil {
				t.Fatal(err)
			}
			result := tool.Execute(context.Background(), map[string]any{"action": "run", "command": command})
			if result.IsError || strings.TrimSpace(result.ForLLM) != want {
				t.Errorf("error = %v, output = %q, want %q", result.IsError, result.ForLLM, want)
			}
		})
	}
}

// Stop and the time limit also end a program that the shell left behind.
func TestExec_StopAfterTheShellEnded(t *testing.T) {
	for _, stop := range []string{"stopped by the user", "timeout"} {
		t.Run(stop, func(t *testing.T) {
			dir := t.TempDir()
			tool, err := NewExecTool(dir, false)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if stop == "timeout" {
				tool.SetTimeout(5 * time.Second)
			}
			pids := filepath.Join(dir, "pids.txt")
			left := make(chan int, 1)
			go func() {
				var shell, program int
				waitUntil(t, "the command wrote its process IDs", func() bool {
					data, _ := os.ReadFile(pids)
					n, _ := fmt.Sscanf(string(data), "%d %d\n", &shell, &program)
					return n == 2
				})
				left <- program
				waitUntil(t, "the shell ended", func() bool { return processEnded(shell) })
				if stop != "timeout" {
					cancel()
				}
			}()
			result := tool.Execute(ctx, map[string]any{
				"action": "run", "command": "sleep 60 & echo $$ $! > tmp.txt; mv tmp.txt pids.txt; echo ready",
			})
			if !result.IsError || !strings.Contains(result.ForLLM, "ready") ||
				strings.Contains(result.ForLLM, "timed out") != (stop == "timeout") {
				t.Errorf("error = %v, output = %q", result.IsError, result.ForLLM)
			}
			program := <-left
			waitUntil(t, "the program ended", func() bool { return program != 0 && processEnded(program) })
		})
	}
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Errorf("not reached: %s", what)
			return
		}
	}
}

// processEnded also counts a process that only waits to be collected by its parent.
func processEnded(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return strings.Contains(string(stat), ") Z ")
}
