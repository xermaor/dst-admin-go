package luajit

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/service/dstConfig"
)

const installLockTimeout = 3 * time.Second

// AcquireInstallLock resolves the DST installation layout and acquires a shared
// lock on the installation root. Shared locks are compatible with running
// worlds (the LuaJIT launcher holds the same shared lock) but block package
// writes. A separate exclusive operation lock serializes panel actions. The
// returned unlock function is safe to call repeatedly.
//
// If the layout cannot be resolved (for example before DST is configured),
// a no-op unlock and nil error are returned so room/world actions still work.
func AcquireInstallLock(ctx context.Context, cfg *config.Config, dstCfg dstConfig.Config) (unlock func(), err error) {
	layout, resolveErr := ResolveLayout(cfg, dstCfg)
	if resolveErr != nil {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lockCtx, cancel := context.WithTimeout(ctx, installLockTimeout)
	defer cancel()
	shared, lockErr := locks.AcquireSharedFileLock(lockCtx, filepath.Join(layout.Root, lockFileName))
	if lockErr != nil {
		return nil, acquireLockError(ctx, lockErr)
	}
	opLock, lockErr := locks.AcquireFileLock(lockCtx, filepath.Join(layout.Root, opsLockFileName))
	if lockErr != nil {
		_ = shared.Release()
		return nil, acquireLockError(ctx, lockErr)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = opLock.Release()
			_ = shared.Release()
		})
	}, nil
}

func acquireLockError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return apperrors.Conflict(apperrors.ERR_LEASE_BUSY, "安装或运行操作正在进行中")
	}
	if errors.Is(err, context.Canceled) {
		return ctx.Err()
	}
	return apperrors.Internal("获取安装目录锁失败", err)
}
