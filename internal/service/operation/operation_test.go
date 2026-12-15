package operation

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"errors"
	"testing"
)

func TestLeaseManager(t *testing.T) {
	m := NewLeaseManager()
	if !m.Acquire("k", "owner1") {
		t.Fatal("first acquire failed")
	}
	if m.Acquire("k", "owner2") {
		t.Fatal("second acquire should fail")
	}
	if owner, ok := m.Holder("k"); !ok || owner != "owner1" {
		t.Fatalf("holder = %q, %v", owner, ok)
	}
	m.Release("k", "owner2")
	if _, ok := m.Holder("k"); !ok {
		t.Fatal("release by wrong owner must not release")
	}
	m.Release("k", "owner1")
	if err := m.WithLease("k", "owner2", func() error { return nil }); err != nil {
		t.Fatalf("WithLease failed: %v", err)
	}
	err := m.WithLease("k", "owner1", func() error {
		return m.WithLease("k", "nested", func() error { return nil })
	})
	if !errors.Is(err, ErrLeaseBusy) {
		t.Fatalf("expected ErrLeaseBusy, got %v", err)
	}
}

func TestJobServiceRunSync(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	jobs := NewJobService(db)
	job, err := jobs.RunSync("backup.create", "Cluster_1", "test.zip", func(update func(int, string)) (interface{}, error) {
		update(50, "half")
		return map[string]string{"file": "test.zip"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != JobStatusSucceeded || job.Progress != 100 {
		t.Fatalf("unexpected job: %+v", job)
	}
	if job.Result == "" {
		t.Fatal("result not persisted")
	}

	failed, err := jobs.RunSync("backup.create", "Cluster_1", "bad.zip", func(update func(int, string)) (interface{}, error) {
		update(20, "starting")
		return nil, errors.New("boom")
	})
	if err == nil || failed == nil {
		t.Fatal("expected failure")
	}
	got, err := jobs.Get(failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != JobStatusFailed || got.Error != "boom" {
		t.Fatalf("unexpected failed job: %+v", got)
	}
	list, err := jobs.List(10)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %v, err = %v", list, err)
	}
}
