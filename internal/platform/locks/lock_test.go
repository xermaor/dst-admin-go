package locks

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestLeaseAcquireConflictExpiryRenewRelease(t *testing.T) {
	m := NewLeaseManager()
	if !m.Acquire("k", "a", 80*time.Millisecond) {
		t.Fatal("first acquire failed")
	}
	if m.Acquire("k", "b", time.Second) {
		t.Fatal("conflicting acquire succeeded")
	}
	if owner, ok := m.Held("k"); !ok || owner != "a" {
		t.Fatalf("held = %q, %v; want a, true", owner, ok)
	}
	if !m.Acquire("k", "a", 80*time.Millisecond) {
		t.Fatal("same owner refresh failed")
	}
	if !m.Renew("k", "a", 80*time.Millisecond) {
		t.Fatal("renew failed")
	}
	if m.Renew("k", "b", time.Second) {
		t.Fatal("renew by other owner succeeded")
	}
	time.Sleep(120 * time.Millisecond)
	if _, ok := m.Held("k"); ok {
		t.Fatal("expired lease still held")
	}
	if m.Renew("k", "a", time.Second) {
		t.Fatal("renew of expired lease succeeded")
	}
	if !m.Acquire("k", "b", time.Second) {
		t.Fatal("acquire after expiry failed")
	}
	m.Release("k", "a")
	if owner, ok := m.Held("k"); !ok || owner != "b" {
		t.Fatalf("release by non-owner affected lease: %q, %v", owner, ok)
	}
	m.Release("k", "b")
	if _, ok := m.Held("k"); ok {
		t.Fatal("lease still held after release")
	}
}

func TestLeaseManagerActive(t *testing.T) {
	m := NewLeaseManager()
	if got := m.Active(); len(got) != 0 {
		t.Fatalf("initial active = %v, want empty", got)
	}
	if !m.Acquire("b", "owner", time.Minute) || !m.Acquire("a", "owner", time.Minute) {
		t.Fatal("acquire failed")
	}
	if !m.Acquire("short", "owner", 20*time.Millisecond) {
		t.Fatal("short acquire failed")
	}
	if got := m.Active(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "short" {
		t.Fatalf("active = %v, want [a b short]", got)
	}
	time.Sleep(40 * time.Millisecond)
	if got := m.Active(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("active after expiry = %v, want [a b]", got)
	}
	m.Release("a", "owner")
	if got := m.Active(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("active after release = %v, want [b]", got)
	}
}

func TestFileLockAcquireContendRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "test.lock")
	ctx := context.Background()
	l1, err := AcquireFileLock(ctx, path)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	t.Cleanup(func() { _ = l1.Release() })

	ctx2, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if l2, err := AcquireFileLock(ctx2, path); err == nil {
		_ = l2.Release()
		t.Fatal("second acquire succeeded while locked")
	}

	if err := l1.Release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("idempotent release: %v", err)
	}

	l3, err := AcquireFileLock(ctx, path)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	if err := l3.Release(); err != nil {
		t.Fatalf("release l3: %v", err)
	}
}
