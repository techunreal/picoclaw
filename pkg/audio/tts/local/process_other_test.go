//go:build !windows

package local

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
)

func processAlive(pid int) bool {
	// A finished process that nobody waited for still has an ID.
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		return !bytes.Contains(data, []byte(") Z "))
	}
	return syscall.Kill(pid, 0) == nil
}
