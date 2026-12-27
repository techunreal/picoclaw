//go:build !windows

package local

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/sipeed/picoclaw/pkg/filelock"
)

// processGroup counts the PicoClaw processes that use a voice with a shared file
// lock. The last one that closes it normally ends the voice. After a forced end
// of all of them the voice keeps running until PicoClaw uses it again.
type processGroup struct {
	id   string // always empty; Windows needs it
	mu   sync.Mutex
	path string
	hold *filelock.Lock
}

func joinProcessGroup(root, name, _ string) (*processGroup, error) {
	return newProcessGroup(root, name)
}

func newProcessGroup(root, name string) (*processGroup, error) {
	path := filepath.Join(root, "run", name+".users")
	hold, err := filelock.Wait(context.Background(), path, true)
	if err != nil {
		return nil, err
	}
	return &processGroup{path: path, hold: hold}, nil
}

func (g *processGroup) start(cmd *exec.Cmd) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hold == nil {
		return errors.New("PicoClaw is shutting down")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return cmd.Start()
}

// contains and running cannot be answered here: the callers also check the
// recorded process itself.
func (g *processGroup) contains(_ int) bool { return true }

func (g *processGroup) running() bool { return false }

func (g *processGroup) terminate() {}

// close stops using the group and calls onLast if nobody else uses it.
func (g *processGroup) close(onLast func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hold == nil {
		return
	}
	g.hold.Unlock()
	g.hold = nil
	if last, err := filelock.Try(g.path, false); err == nil {
		defer last.Unlock()
		onLast()
	}
}
