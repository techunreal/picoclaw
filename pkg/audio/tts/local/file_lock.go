package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// errLocked reports that another holder, in this or another process, has the
// lock.
var errLocked = errors.New("the file is locked")

// fileLock is a lock that works between processes. The system releases it when
// the process ends, however that happens. Two locks of the same process also
// exclude each other.
type fileLock struct{ file *os.File }

func tryLock(path string, shared bool) (*fileLock, error) {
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
	return &fileLock{file}, nil
}

func waitLock(ctx context.Context, path string, shared bool) (*fileLock, error) {
	for {
		lock, err := tryLock(path, shared)
		if !errors.Is(err, errLocked) {
			return lock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (l *fileLock) unlock() {
	unlockFile(l.file)
	_ = l.file.Close()
}
