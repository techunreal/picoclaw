package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Stopping a turn cancels the tool. A child of the shell keeps the output open, so
// it has to end too; otherwise the turn waits for it.
func TestExec_CancelEndsChildProcesses(t *testing.T) {
	dir := t.TempDir()
	tool, err := NewExecTool(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	command := "echo ready > started.txt; sleep 15; echo late > late.txt"
	if runtime.GOOS == "windows" {
		command = "'ready' > started.txt; ping -n 16 127.0.0.1; 'late' > late.txt"
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := make(chan time.Time, 1)
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(filepath.Join(dir, "started.txt")); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(500 * time.Millisecond) // let the child start
		canceled <- time.Now()
		cancel()
	}()
	result := tool.Execute(ctx, map[string]any{"action": "run", "command": command})
	if took := time.Since(<-canceled); took > 5*time.Second {
		t.Errorf("the command ended %v after the cancel", took.Round(time.Millisecond))
	}
	if !result.IsError || strings.Contains(result.ForLLM, "timed out") {
		t.Errorf("result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); err == nil {
		t.Error("the command ran to its end")
	}
}
