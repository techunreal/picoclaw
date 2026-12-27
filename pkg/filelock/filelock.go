// Package filelock has a lock that works between processes.
package filelock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// ErrLocked reports that another holder, in this or another process, has the lock.
var ErrLocked = errors.New("the file is locked")

// Lock works between processes. The system releases it when the process ends, however
// that happens. Two locks of the same process also exclude each other.
type Lock struct{ file *os.File }

// Try takes the lock or returns ErrLocked. Shared locks exclude only the others.
func Try(path string, shared bool) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := lockFile(file, shared); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Lock{file}, nil
}

// Wait takes the lock as soon as it is free, or returns the error of ctx.
func Wait(ctx context.Context, path string, shared bool) (*Lock, error) {
	for {
		lock, err := Try(path, shared)
		if !errors.Is(err, ErrLocked) {
			return lock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (l *Lock) Unlock() {
	unlockFile(l.file)
	_ = l.file.Close()
}
