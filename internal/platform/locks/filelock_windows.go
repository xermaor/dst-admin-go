//go:build windows

package locks

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	fileLockRetryInterval = 50 * time.Millisecond

	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
)

var (
	modKernel32      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = modKernel32.NewProc("LockFileEx")
	procUnlockFileEx = modKernel32.NewProc("UnlockFileEx")
)

func lockFileEx(h syscall.Handle, flags uint32, ol *syscall.Overlapped) error {
	r1, _, e1 := procLockFileEx.Call(
		uintptr(h),
		uintptr(flags),
		0,
		uintptr(1),
		0,
		uintptr(unsafe.Pointer(ol)),
	)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return e1
		}
		return syscall.EINVAL
	}
	return nil
}

func unlockFileEx(h syscall.Handle, ol *syscall.Overlapped) error {
	r1, _, e1 := procUnlockFileEx.Call(
		uintptr(h),
		0,
		uintptr(1),
		0,
		uintptr(unsafe.Pointer(ol)),
	)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return e1
		}
		return syscall.EINVAL
	}
	return nil
}

// FileLock is a lock on a file.
type FileLock struct {
	mu       sync.Mutex
	f        *os.File
	path     string
	ol       syscall.Overlapped
	released bool
}

// AcquireFileLock opens (creating parents and file 0600) and acquires an
// exclusive lock on path, retrying every 50ms until it succeeds or ctx is done.
func AcquireFileLock(ctx context.Context, path string) (*FileLock, error) {
	return acquireFileLock(ctx, path, true)
}

// AcquireSharedFileLock acquires a shared lock on path. Shared locks are
// compatible with other shared locks but block exclusive locks.
func AcquireSharedFileLock(ctx context.Context, path string) (*FileLock, error) {
	return acquireFileLock(ctx, path, false)
}

func acquireFileLock(ctx context.Context, path string, exclusive bool) (*FileLock, error) {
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
	ol := syscall.Overlapped{}
	h := syscall.Handle(f.Fd())
	flags := uint32(lockfileFailImmediately)
	if exclusive {
		flags |= lockfileExclusiveLock
	}
	for {
		err = lockFileEx(h, flags, &ol)
		if err == nil {
			return &FileLock{f: f, path: path, ol: ol}, nil
		}
		if !isLockContended(err) {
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

func isLockContended(err error) bool {
	// ERROR_LOCK_VIOLATION (33), ERROR_IO_PENDING (997), ERROR_ACCESS_DENIED (5)
	switch err {
	case syscall.Errno(33), syscall.Errno(997), syscall.Errno(5):
		return true
	}
	return false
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
	h := syscall.Handle(l.f.Fd())
	unlockErr := unlockFileEx(h, &l.ol)
	closeErr := l.f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
