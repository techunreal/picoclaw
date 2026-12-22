//go:build !windows

package local

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

func isWindows() bool { return false }

func hideWindow(_ *exec.Cmd) {}

func shortPath(path string) string { return path }

// processCommandLine returns the full command line of a running process.
func processCommandLine(pid int) (string, error) {
	// Linux; other systems have no /proc and use ps.
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		return string(bytes.ReplaceAll(data, []byte{0}, []byte{' '})), nil
	}
	out, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	return string(out), err
}

func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Kill()
	}
}
