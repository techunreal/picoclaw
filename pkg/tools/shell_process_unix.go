//go:build !windows

package tools

import (
	"errors"
	"os/exec"
	"sync/atomic"
	"syscall"

	"github.com/sipeed/picoclaw/pkg/isolation"
)

// processTree is a shell command with everything it starts. The processes share the
// process group of the shell.
type processTree struct {
	pid atomic.Int64
}

func newProcessTree() (*processTree, error) { return &processTree{}, nil }

func (p *processTree) start(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if !cmd.SysProcAttr.Setsid { // a new session is a new process group as well
		cmd.SysProcAttr.Setpgid = true
	}
	if err := isolation.Start(cmd); err != nil {
		return err
	}
	p.pid.Store(int64(cmd.Process.Pid))
	return nil
}

// end ends all processes at once. The group outlives the shell. When it is gone, the ID of
// the shell may already belong to another program.
func (p *processTree) end() {
	pid := int(p.pid.Load())
	if pid <= 0 {
		return
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func (p *processTree) close() {}
