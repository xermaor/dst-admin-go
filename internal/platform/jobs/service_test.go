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

	j2, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, j2.ID)
	if err := svc.Cancel(ctx, j2.ID); err != nil {
		t.Fatalf("cancel running: %v", err)
	}
	got, _ = svc.Get(ctx, j2.ID)
	if got.Status != StatusCancelling || got.FinishedAt != nil {
		t.Fatalf("after request cancel: %+v", got)
	}
	if err := svc.AcknowledgeCancel(ctx, j2.ID); err != nil {
		t.Fatalf("ack cancel: %v", err)
	}
	got, _ = svc.Get(ctx, j2.ID)
	if got.Status != StatusCancelled || got.FinishedAt == nil {
		t.Fatalf("after ack cancel: %+v", got)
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
	c, _ := svc.Create(ctx, req("room.start", "c"))
	_ = svc.Start(ctx, c.ID)
	if err := svc.Cancel(ctx, c.ID); err != nil {
		t.Fatalf("request cancel: %v", err)
	}
	done, _ := svc.Create(ctx, req("c", "c"))
	_ = svc.Succeed(ctx, done.ID, nil)

	n, err := svc.ReconcileInterrupted(ctx)
	if err != nil || n != 3 {
		t.Fatalf("reconciled=%d err=%v", n, err)
	}
	for _, id := range []uint{p.ID, r.ID, c.ID} {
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

func TestJobCancelStagesAndPolicy(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()

	j, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, j.ID)
	_ = svc.UpdateProgress(ctx, j.ID, ProgressUpdate{Stage: "verify", Progress: 20})
	if !Cancelable(mustGetJob(t, svc, j.ID)) {
		t.Fatal("running download verify stage should be cancelable")
	}
	if dto := JobDTO(mustGetJob(t, svc, j.ID)); dto["cancelable"] != true || dto["status"] != StatusRunning {
		t.Fatalf("dto before cancel = %+v", dto)
	}
	if err := svc.Cancel(ctx, j.ID); err != nil {
		t.Fatalf("cancel verify: %v", err)
	}
	got := mustGetJob(t, svc, j.ID)
	if got.Status != StatusCancelling || got.FinishedAt != nil {
		t.Fatalf("after cancel request: %+v", got)
	}
	if dto := JobDTO(got); dto["cancelable"] != false || dto["status"] != StatusCancelling {
		t.Fatalf("dto cancelling = %+v", dto)
	}
	if err := svc.Cancel(ctx, j.ID); err != nil {
		t.Fatalf("idempotent cancel request: %v", err)
	}
	if err := svc.AcknowledgeCancel(ctx, j.ID); err != nil {
		t.Fatalf("ack cancel: %v", err)
	}
	got = mustGetJob(t, svc, j.ID)
	if got.Status != StatusCancelled || got.FinishedAt == nil {
		t.Fatalf("after ack: %+v", got)
	}
	if err := svc.Cancel(ctx, j.ID); !errors.Is(err, ErrNotCancelable) {
		t.Fatalf("cancel terminal err = %v", err)
	}

	// Running job already in a file-commit stage is not cancelable.
	commit, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, commit.ID)
	_ = svc.UpdateProgress(ctx, commit.ID, ProgressUpdate{Stage: "install", Progress: 45})
	if Cancelable(mustGetJob(t, svc, commit.ID)) {
		t.Fatal("install stage must not be cancelable")
	}
	if dto := JobDTO(mustGetJob(t, svc, commit.ID)); dto["cancelable"] != false {
		t.Fatalf("commit dto cancelable = %v", dto["cancelable"])
	}
	if err := svc.Cancel(ctx, commit.ID); !errors.Is(err, ErrNotCancelable) {
		t.Fatalf("cancel install stage err = %v", err)
	}
	if got := mustGetJob(t, svc, commit.ID); got.Status != StatusRunning {
		t.Fatalf("noncancelable job changed: %+v", got)
	}

	// Operations whose workers ignore context or mutate files non-interruptibly
	// are not cancelable while running.
	for _, kind := range []string{
		"game.update", "world.create", "world.delete", "world.clean",
		"luajit.install", "luajit.rollback", "luajit.uninstall",
		"backup.create", "map.render", "mod.update",
	} {
		m, _ := svc.Create(ctx, req(kind, "c1"))
		_ = svc.Start(ctx, m.ID)
		if err := svc.Cancel(ctx, m.ID); !errors.Is(err, ErrNotCancelable) {
			t.Fatalf("cancel %s err = %v, want ErrNotCancelable", kind, err)
		}
		if got := mustGetJob(t, svc, m.ID); got.Status != StatusRunning {
			t.Fatalf("%s changed status to %s", kind, got.Status)
		}
	}

	// Queued jobs remain cancelable regardless of kind.
	pending, _ := svc.Create(ctx, req("world.create", "c1"))
	if err := svc.Cancel(ctx, pending.ID); err != nil {
		t.Fatalf("cancel pending world.create: %v", err)
	}
	if got := mustGetJob(t, svc, pending.ID); got.Status != StatusCancelled || got.FinishedAt == nil {
		t.Fatalf("pending world.create after cancel: %+v", got)
	}

	// Runner-owned queued jobs stay cancelling until the worker acknowledges.
	queued, _ := svc.Create(ctx, req("luajit.download", "c1"))
	if err := svc.MarkCancelling(ctx, queued.ID); err != nil {
		t.Fatalf("mark queued cancelling: %v", err)
	}
	if got := mustGetJob(t, svc, queued.ID); got.Status != StatusCancelling || got.FinishedAt != nil {
		t.Fatalf("queued mark cancelling: %+v", got)
	}
	if err := svc.AcknowledgeCancel(ctx, queued.ID); err != nil {
		t.Fatalf("ack queued cancel: %v", err)
	}
	if got := mustGetJob(t, svc, queued.ID); got.Status != StatusCancelled || got.FinishedAt == nil {
		t.Fatalf("queued after ack: %+v", got)
	}
}

func TestJobCompletionAndCancelRaces(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()

	// Completion wins before cancel reaches the row.
	completed, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, completed.ID)
	if err := svc.Succeed(ctx, completed.ID, map[string]any{"ok": true}); err != nil {
		t.Fatalf("succeed: %v", err)
	}
	if err := svc.Cancel(ctx, completed.ID); !errors.Is(err, ErrNotCancelable) {
		t.Fatalf("cancel after succeed err = %v", err)
	}
	if err := svc.Fail(ctx, completed.ID, "E", "late", nil); !errors.Is(err, ErrTerminal) {
		t.Fatalf("fail after succeed err = %v", err)
	}
	if err := svc.AcknowledgeCancel(ctx, completed.ID); !errors.Is(err, ErrTerminal) {
		t.Fatalf("ack after succeed err = %v", err)
	}
	got := mustGetJob(t, svc, completed.ID)
	if got.Status != StatusSucceeded || got.Progress != 100 || got.Result == "" {
		t.Fatalf("succeeded job overwritten: %+v", got)
	}

	// Cancel request wins, then the task completes successfully anyway.
	racing, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, racing.ID)
	if err := svc.Cancel(ctx, racing.ID); err != nil {
		t.Fatalf("cancel racing: %v", err)
	}
	if got := mustGetJob(t, svc, racing.ID); got.Status != StatusCancelling {
		t.Fatalf("racing status = %s, want cancelling", got.Status)
	}
	if err := svc.Succeed(ctx, racing.ID, map[string]any{"done": true}); err != nil {
		t.Fatalf("succeed during cancelling: %v", err)
	}
	if err := svc.AcknowledgeCancel(ctx, racing.ID); !errors.Is(err, ErrTerminal) {
		t.Fatalf("ack after completion err = %v", err)
	}
	if got := mustGetJob(t, svc, racing.ID); got.Status != StatusSucceeded || got.Result != `{"done":true}` {
		t.Fatalf("completion during cancelling: %+v", got)
	}

	// Cancel request wins and worker acknowledges; late worker writes cannot overwrite.
	cancelled, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, cancelled.ID)
	if err := svc.Cancel(ctx, cancelled.ID); err != nil {
		t.Fatalf("cancel cancelled: %v", err)
	}
	if err := svc.AcknowledgeCancel(ctx, cancelled.ID); err != nil {
		t.Fatalf("ack cancelled: %v", err)
	}
	finished := mustGetJob(t, svc, cancelled.ID).FinishedAt
	if err := svc.Succeed(ctx, cancelled.ID, nil); !errors.Is(err, ErrTerminal) {
		t.Fatalf("succeed after cancelled err = %v", err)
	}
	if err := svc.Fail(ctx, cancelled.ID, "E", "late", nil); !errors.Is(err, ErrTerminal) {
		t.Fatalf("fail after cancelled err = %v", err)
	}
	if err := svc.UpdateProgress(ctx, cancelled.ID, ProgressUpdate{Progress: 80}); !errors.Is(err, ErrTerminal) {
		t.Fatalf("progress after cancelled err = %v", err)
	}
	if err := svc.Start(ctx, cancelled.ID); !errors.Is(err, ErrTerminal) {
		t.Fatalf("start after cancelled err = %v", err)
	}
	got = mustGetJob(t, svc, cancelled.ID)
	if got.Status != StatusCancelled || got.FinishedAt == nil || !got.FinishedAt.Equal(*finished) {
		t.Fatalf("cancelled job overwritten: %+v", got)
	}
	if err := svc.AcknowledgeCancel(ctx, cancelled.ID); err != nil {
		t.Fatalf("idempotent ack err = %v", err)
	}
}

func TestJobFailDuringCancelling(t *testing.T) {
	svc := newTestService(t, nil)
	ctx := context.Background()
	j, _ := svc.Create(ctx, req("luajit.download", "c1"))
	_ = svc.Start(ctx, j.ID)
	if err := svc.Cancel(ctx, j.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := svc.Fail(ctx, j.ID, "E_FAIL", "boom", nil); err != nil {
		t.Fatalf("fail during cancelling: %v", err)
	}
	if got := mustGetJob(t, svc, j.ID); got.Status != StatusFailed || got.Error != "boom" {
		t.Fatalf("after fail during cancelling: %+v", got)
	}
}

func mustGetJob(t *testing.T, svc *Service, id uint) *model.OperationJob {
	t.Helper()
	j, err := svc.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("get job %d: %v", id, err)
	}
	return j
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
