//go:build !windows

package local

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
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

// killProcessTree ends a process and everything it started, but only if isOurs
// accepts its command line.
func killProcessTree(pid int, isOurs func(commandLine string) bool) bool {
	if pid <= 0 {
		return false
	}
	if line, err := processCommandLine(pid); err != nil || !isOurs(line) {
		return false
	}
	// The voice leads a group with its children; one of an older version does not.
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	return true
}
