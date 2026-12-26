//go:build windows

package tools

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/sipeed/picoclaw/pkg/isolation"
	"github.com/sipeed/picoclaw/pkg/winproc"
)

// processTree is a shell command with everything it starts. The processes are members
// of a job object, so none is missed because its parent has already ended.
//
// The job does not end them when it is closed: a program that a finished command left
// open stays open.
type processTree struct {
	mu   sync.Mutex
	job  windows.Handle
	root windows.Handle
	// ended is set by end, which can come while the command is still being started.
	ended bool
}

// beforeJoin is called when the process exists and is not in the job yet. For tests.
var beforeJoin = func(*exec.Cmd) {}

func newProcessTree() (*processTree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create the job object: %w", err)
	}
	return &processTree{job: job}, nil
}

// start runs cmd as a member of the job. It does not run before it is a member, so
// everything it starts is a member too. An isolated command is already in the job of
// the isolation, and this one is nested in it.
func (p *processTree) start(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := isolation.Start(cmd); err != nil {
		return err
	}
	beforeJoin(cmd)
	err := p.join(uint32(cmd.Process.Pid))
	if err == nil {
		err = winproc.Resume(uint32(cmd.Process.Pid))
	}
	if err != nil {
		_ = cmd.Process.Kill()
		if p.wasEnded() {
			return nil // stopped, or out of time: Wait reports it
		}
		_ = cmd.Wait()
		return fmt.Errorf("run the command in its job object: %w", err)
	}
	return nil
}

func (p *processTree) join(pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job == 0 || p.ended {
		_ = windows.CloseHandle(process)
		return errors.New("the command was already stopped")
	}
	if err := windows.AssignProcessToJobObject(p.job, process); err != nil {
		_ = windows.CloseHandle(process)
		return err
	}
	p.root = process
	return nil
}

// end ends all processes. The shell is the first: when a program that it waits for ends
// before it, the shell goes on with the next step of the command.
func (p *processTree) end() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ended = true
	if p.root != 0 {
		_ = windows.TerminateProcess(p.root, 1)
	}
	if p.job != 0 {
		_ = windows.TerminateJobObject(p.job, 1)
	}
}

func (p *processTree) wasEnded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended
}

// close releases the job object. Its processes keep running.
func (p *processTree) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.root != 0 {
		_ = windows.CloseHandle(p.root)
		p.root = 0
	}
	if p.job != 0 {
		_ = windows.CloseHandle(p.job)
		p.job = 0
	}
}
