//go:build !windows

package relaunch

import (
	"os"
	"os/exec"
)

type execProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *execProcess) pid() int                { return p.cmd.Process.Pid }
func (p *execProcess) exited() <-chan struct{} { return p.done }
func (p *execProcess) kill()                   { _ = p.cmd.Process.Kill() }

func startDetached(command Command) (process, string, error) {
	cmd := exec.Command(command.Exe, command.Args...)
	cmd.Dir, cmd.Env = command.Dir, command.Env
	if command.Console {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	p := &execProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, "direct", nil
}
