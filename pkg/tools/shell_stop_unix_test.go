//go:build !windows

package tools

import (
	"context"
	"os/exec"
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
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the stop took %v", took.Round(time.Second))
	}
	if !result.IsError {
		t.Errorf("result = %+v", result)
	}
}
