package luajit

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	platformconfig "dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/locks"
	"dst-admin-go/internal/service/dstConfig"
)

type runtimeLockTestConfig struct {
	cfg dstConfig.DstConfig
}

func (c runtimeLockTestConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return c.cfg, nil
}

func (c runtimeLockTestConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

func createFakeInstallRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	binary := filepath.Join(root, "bin64", dstServerBinary)
	if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAcquireInstallLockNoLayout(t *testing.T) {
	unlock, err := AcquireInstallLock(context.Background(), &platformconfig.Config{}, runtimeLockTestConfig{})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if unlock == nil {
		t.Fatal("expected no-op unlock function")
	}
	unlock()
}

func TestAcquireInstallLockConflictAndRelease(t *testing.T) {
	root := createFakeInstallRoot(t)
	dstCfg := runtimeLockTestConfig{cfg: dstConfig.DstConfig{Force_install_dir: root}}

	unlock, err := AcquireInstallLock(context.Background(), &platformconfig.Config{}, dstCfg)
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	if unlock == nil {
		t.Fatal("expected unlock function")
	}

	busyCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	secondUnlock, err := AcquireInstallLock(busyCtx, &platformconfig.Config{}, dstCfg)
	if err == nil {
		if secondUnlock != nil {
			secondUnlock()
		}
		t.Fatal("expected lock conflict while first lock is held")
	}
	appErr, ok := apperrors.As(err)
	if !ok || appErr.ErrorCode != apperrors.ERR_LEASE_BUSY {
		t.Fatalf("error = %v, want AppError with code %s", err, apperrors.ERR_LEASE_BUSY)
	}
	if secondUnlock != nil {
		t.Fatal("expected nil unlock on conflict")
	}

	unlock()
	unlock()

	reacquireCtx, cancelReacquire := context.WithTimeout(context.Background(), time.Second)
	defer cancelReacquire()
	reacquired, err := AcquireInstallLock(reacquireCtx, &platformconfig.Config{}, dstCfg)
	if err != nil {
		t.Fatalf("reacquire after release failed: %v", err)
	}
	if reacquired == nil {
		t.Fatal("expected unlock function after reacquire")
	}
	reacquired()
}

func TestAcquireInstallLockAllowsSharedLauncherAndBlocksExclusiveInstaller(t *testing.T) {
	root := createFakeInstallRoot(t)
	dstCfg := runtimeLockTestConfig{cfg: dstConfig.DstConfig{Force_install_dir: root}}
	lockPath := filepath.Join(root, lockFileName)

	unlock, err := AcquireInstallLock(context.Background(), &platformconfig.Config{}, dstCfg)
	if err != nil {
		t.Fatalf("AcquireInstallLock failed: %v", err)
	}
	defer unlock()

	launcherCtx, cancelLauncher := context.WithTimeout(context.Background(), time.Second)
	defer cancelLauncher()
	launcherLock, err := locks.AcquireSharedFileLock(launcherCtx, lockPath)
	if err != nil {
		t.Fatalf("launcher shared lock should coexist with world action lock: %v", err)
	}
	_ = launcherLock.Release()

	installerCtx, cancelInstaller := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelInstaller()
	installerLock, err := locks.AcquireFileLock(installerCtx, lockPath)
	if err == nil {
		_ = installerLock.Release()
		t.Fatal("exclusive installer lock acquired while world action shared lock is held")
	}

	unlock()
	afterCtx, cancelAfter := context.WithTimeout(context.Background(), time.Second)
	defer cancelAfter()
	installerLock, err = locks.AcquireFileLock(afterCtx, lockPath)
	if err != nil {
		t.Fatalf("exclusive installer lock failed after action unlock: %v", err)
	}
	_ = installerLock.Release()
}
