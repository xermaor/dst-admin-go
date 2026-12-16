package luajit

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/service/dstConfig"
)

const installLockTimeout = 3 * time.Second

// AcquireInstallLock resolves the DST installation layout and acquires the
// shared installation-root lock used by install/update/uninstall. The returned
// unlock function is safe to call repeatedly.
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
	lock, lockErr := locks.AcquireFileLock(lockCtx, filepath.Join(layout.Root, lockFileName))
	if lockErr != nil {
		if errors.Is(lockErr, context.DeadlineExceeded) {
			return nil, apperrors.Conflict(apperrors.ERR_LEASE_BUSY, "安装或运行操作正在进行中")
		}
		if errors.Is(lockErr, context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, apperrors.Internal("获取安装目录锁失败", lockErr)
	}
	return func() { _ = lock.Release() }, nil
}
