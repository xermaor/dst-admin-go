package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/events"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newTestService(t *testing.T, bus *events.Bus) *Service {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jobs.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db handle: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.OperationJob{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return NewService(db, bus)
}

func req(kind, cluster string) CreateRequest {
	return CreateRequest{
		Kind: kind, ClusterName: cluster, Target: "master",
		TargetID: "t1", InstallationID: "i1", Operator: "alice", Detail: "detail",
	}
}

func TestJobLifecycleAndGuards(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()

	j, err := svc.Create(ctx, req("backup", "c1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if j.Status != StatusPending || j.Progress != 0 {
		t.Fatalf("unexpected initial job: %+v", j)
	}

	if err := svc.Start(ctx, j.ID); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := svc.Start(ctx, j.ID); err != nil {
		t.Fatalf("idempotent start: %v", err)
	}
	got, _ := svc.Get(ctx, j.ID)
	if got.Status != StatusRunning || got.StartedAt == nil {
		t.Fatalf("after start: %+v", got)
	}

	if err := svc.UpdateProgress(ctx, j.ID, ProgressUpdate{
		Stage: "copy", Progress: 40, Message: "working", Detail: "d",
		CurrentBytes: 400, TotalBytes: 1000,
	}); err != nil {
		t.Fatalf("progress: %v", err)
	}
	if err := svc.UpdateProgress(ctx, j.ID, ProgressUpdate{
		Progress: -1, CurrentBytes: -1, TotalBytes: -1,
	}); err != nil {
		t.Fatalf("negative progress: %v", err)
	}
	got, _ = svc.Get(ctx, j.ID)
	if got.Progress != 40 || got.CurrentBytes != 400 || got.TotalBytes != 1000 || got.Stage != "copy" {
		t.Fatalf("progress fields not preserved: %+v", got)
	}

	if err := svc.Succeed(ctx, j.ID, map[string]any{"ok": true}); err != nil {
		t.Fatalf("succeed: %v", err)
	}
	got, _ = svc.Get(ctx, j.ID)
	if got.Status != StatusSucceeded || got.Progress != 100 || got.FinishedAt == nil || got.Result == "" {
		t.Fatalf("after succeed: %+v", got)
	}
	if got.StartedAt == nil || got.StartedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("startedAt invalid: %+v", got.StartedAt)
	}

	// Terminal guards.
	if err := svc.Start(ctx, j.ID); err == nil {
		t.Fatal("start on terminal succeeded")
	}
	if err := svc.UpdateProgress(ctx, j.ID, ProgressUpdate{Progress: 50}); err == nil {
		t.Fatal("progress on terminal succeeded")
	}
	if err := svc.Succeed(ctx, j.ID, nil); err == nil {
		t.Fatal("succeed on terminal succeeded")
	}
	if err := svc.Fail(ctx, j.ID, "E", "msg", nil); err == nil {
		t.Fatal("fail on terminal succeeded")
	}
	if err := svc.Cancel(ctx, j.ID); !errors.Is(err, ErrNotCancelable) {
		t.Fatalf("cancel terminal err = %v, want ErrNotCancelable", err)
	}

	if _, err := svc.Get(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing err = %v", err)
	}
}

func TestJobFailAndCancel(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()

	j1, _ := svc.Create(ctx, req("restore", "c1"))
	if err := svc.Cancel(ctx, j1.ID); err != nil {
		t.Fatalf("cancel pending: %v", err)
	}
	got, _ := svc.Get(ctx, j1.ID)
	if got.Status != StatusCancelled || got.FinishedAt == nil {
		t.Fatalf("after cancel pending: %+v", got)
	}

	j2, _ := svc.Create(ctx, req("restore", "c1"))
	_ = svc.Start(ctx, j2.ID)
	if err := svc.Cancel(ctx, j2.ID); err != nil {
		t.Fatalf("cancel running: %v", err)
	}

	j3, _ := svc.Create(ctx, req("restore", "c1"))
	_ = svc.Start(ctx, j3.ID)
	if err := svc.Fail(ctx, j3.ID, "E_CODE", "boom", []string{"x"}); err != nil {
		t.Fatalf("fail: %v", err)
	}
	got, _ = svc.Get(ctx, j3.ID)
	if got.Status != StatusFailed || got.Error != "boom" || got.ErrorCode != "E_CODE" || got.FinishedAt == nil || got.Result != `["x"]` {
		t.Fatalf("after fail: %+v", got)
	}
}

func TestJobListFilteringAndPaging(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()
	for range 4 {
		if _, err := svc.Create(ctx, req("backup", "c1")); err != nil {
			t.Fatal(err)
		}
	}
	j, _ := svc.Create(ctx, req("update", "c2"))
	_ = svc.Succeed(ctx, j.ID, nil)

	all, total, err := svc.List(ctx, "", "", "", 0, 0)
	if err != nil || total != 5 || len(all) != 5 {
		t.Fatalf("list all: total=%d len=%d err=%v", total, len(all), err)
	}
	if all[0].ID <= all[len(all)-1].ID {
		t.Fatalf("list not newest first")
	}

	backups, total, _ := svc.List(ctx, "", "backup", "", 1, 2)
	if total != 4 || len(backups) != 2 {
		t.Fatalf("paged backups: total=%d len=%d", total, len(backups))
	}
	succeeded, total, _ := svc.List(ctx, StatusSucceeded, "", "c2", 1, 20)
	if total != 1 || len(succeeded) != 1 || succeeded[0].Kind != "update" {
		t.Fatalf("filtered: total=%d len=%d", total, len(succeeded))
	}
}

func TestJobReconcileInterrupted(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()
	p, _ := svc.Create(ctx, req("a", "c"))
	r, _ := svc.Create(ctx, req("b", "c"))
	_ = svc.Start(ctx, r.ID)
	done, _ := svc.Create(ctx, req("c", "c"))
	_ = svc.Succeed(ctx, done.ID, nil)

	n, err := svc.ReconcileInterrupted(ctx)
	if err != nil || n != 2 {
		t.Fatalf("reconciled=%d err=%v", n, err)
	}
	for _, id := range []uint{p.ID, r.ID} {
		got, _ := svc.Get(ctx, id)
		if got.Status != StatusInterrupted || got.Message != "interrupted by restart" || got.FinishedAt == nil {
			t.Fatalf("job %d: %+v", id, got)
		}
	}
	got, _ := svc.Get(ctx, done.ID)
	if got.Status != StatusSucceeded {
		t.Fatalf("finished job changed: %+v", got)
	}
}

func TestJobBusEventsAndDTO(t *testing.T) {
	bus := events.NewBus(events.Options{BufferSize: 32})
	defer bus.Close()
	svc := newTestService(t, bus)
	ctx := context.Background()
	sub := bus.Subscribe("job")
	defer sub.Cancel()

	j, _ := svc.Create(ctx, req("backup", "c1"))
	_ = svc.Start(ctx, j.ID)
	_ = svc.UpdateProgress(ctx, j.ID, ProgressUpdate{Progress: 10})
	_ = svc.Succeed(ctx, j.ID, map[string]any{"n": 1})

	var dtos []map[string]any
	for range 4 {
		ev := <-sub.C
		if ev.Topic != "job" {
			t.Fatalf("topic = %q", ev.Topic)
		}
		dtos = append(dtos, ev.Payload.(map[string]any))
	}
	last := dtos[3]
	if last["status"] != StatusSucceeded || last["progress"] != 100 || last["cancelable"] != false {
		t.Fatalf("last dto: %+v", last)
	}
	if raw, ok := last["result"].(json.RawMessage); !ok || string(raw) != `{"n":1}` {
		t.Fatalf("result = %#v", last["result"])
	}
	if last["startedAt"] == nil || last["finishedAt"] == nil || last["createdAt"] == "" {
		t.Fatalf("times missing: %+v", last)
	}

	// Non-JSON result stays a string; empty result is nil.
	if v := resultValue("plain text"); v != "plain text" {
		t.Fatalf("plain result = %#v", v)
	}
	if v := resultValue(""); v != nil {
		t.Fatalf("empty result = %#v", v)
	}
}
