//go:build !windows

package locks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const fileLockRetryInterval = 50 * time.Millisecond

// FileLock is an advisory lock on a file.
type FileLock struct {
	mu       sync.Mutex
	f        *os.File
	path     string
	released bool
}

// AcquireFileLock opens (creating parents and file 0600) and acquires an
// exclusive lock on path, retrying every 50ms until it succeeds or ctx is done.
func AcquireFileLock(ctx context.Context, path string) (*FileLock, error) {
	return acquireFileLock(ctx, path, syscall.LOCK_EX)
}

// AcquireSharedFileLock acquires a shared lock on path. Shared locks are
// compatible with other shared locks but block exclusive locks.
func AcquireSharedFileLock(ctx context.Context, path string) (*FileLock, error) {
	return acquireFileLock(ctx, path, syscall.LOCK_SH)
}

func acquireFileLock(ctx context.Context, path string, mode int) (*FileLock, error) {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			return &FileLock{f: f, path: path}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(fileLockRetryInterval):
		}
	}
}

// Release unlocks and closes the file. It is idempotent.
func (l *FileLock) Release() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	l.released = true
	unlockErr := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	closeErr := l.f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
