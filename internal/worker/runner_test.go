package worker

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/jobs"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newRunnerTestEnv(t *testing.T, maxConcurrent int) (*jobs.Service, *Runner) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "runner.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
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
	svc := jobs.NewService(db, nil)
	runner := NewRunner(svc, maxConcurrent)
	runner.Start(context.Background())
	t.Cleanup(runner.Stop)
	return svc, runner
}

func newRunnerJob(t *testing.T, svc *jobs.Service) *model.OperationJob {
	t.Helper()
	job, err := svc.Create(context.Background(), jobs.CreateRequest{
		Kind: "luajit.download", ClusterName: "c1", Target: "master", Operator: "tester",
	})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	return job
}

func waitRunnerJob(t *testing.T, svc *jobs.Service, id uint, want string) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		job, err := svc.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		if job.Status == want {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d status = %s, want %s (%+v)", id, job.Status, want, job)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunnerSubmitAndSucceed(t *testing.T) {
	svc, runner := newRunnerTestEnv(t, 1)
	job := newRunnerJob(t, svc)
	if err := runner.Submit(job.ID, func(ctx context.Context) (any, error) {
		return map[string]any{"ok": true}, nil
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	got := waitRunnerJob(t, svc, job.ID, jobs.StatusSucceeded)
	if got.Result != `{"ok":true}` || got.StartedAt == nil || got.FinishedAt == nil {
		t.Fatalf("after success: %+v", got)
	}
	if runner.Active() != 0 {
		t.Fatalf("active = %d, want 0", runner.Active())
	}
}

func TestRunnerCancelAcknowledgesRunningJob(t *testing.T) {
	svc, runner := newRunnerTestEnv(t, 1)
	job := newRunnerJob(t, svc)
	started := make(chan struct{})
	if err := runner.Submit(job.ID, func(ctx context.Context) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	<-started
	waitRunnerJob(t, svc, job.ID, jobs.StatusRunning)
	if err := svc.Cancel(context.Background(), job.ID); err != nil {
		t.Fatalf("request cancel: %v", err)
	}
	if !runner.Cancel(job.ID) {
		t.Fatal("runner.Cancel returned false for active job")
	}
	got := waitRunnerJob(t, svc, job.ID, jobs.StatusCancelled)
	if got.FinishedAt == nil {
		t.Fatalf("cancelled job missing finishedAt: %+v", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runner.Active() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("active = %d, want 0", runner.Active())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if runner.Cancel(job.ID) {
		t.Fatal("runner.Cancel returned true for completed job")
	}
}

func TestRunnerCancelsQueuedJobWithoutRunningTask(t *testing.T) {
	svc, runner := newRunnerTestEnv(t, 1)
	first := newRunnerJob(t, svc)
	started := make(chan struct{})
	release := make(chan struct{})
	if err := runner.Submit(first.ID, func(ctx context.Context) (any, error) {
		close(started)
		<-release
		return "first", nil
	}); err != nil {
		t.Fatalf("submit first: %v", err)
	}
	<-started
	waitRunnerJob(t, svc, first.ID, jobs.StatusRunning)

	second := newRunnerJob(t, svc)
	var ran atomic.Bool
	if err := runner.Submit(second.ID, func(ctx context.Context) (any, error) {
		ran.Store(true)
		return "second", nil
	}); err != nil {
		t.Fatalf("submit second: %v", err)
	}
	waitRunnerJob(t, svc, second.ID, jobs.StatusPending)
	if err := svc.Cancel(context.Background(), second.ID); err != nil {
		t.Fatalf("cancel pending: %v", err)
	}
	if !runner.Cancel(second.ID) {
		t.Fatal("runner.Cancel returned false for queued job")
	}
	got := waitRunnerJob(t, svc, second.ID, jobs.StatusCancelled)
	if got.FinishedAt == nil {
		t.Fatalf("queued cancelled job missing finishedAt: %+v", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runner.Active() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("active = %d, want 1", runner.Active())
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	waitRunnerJob(t, svc, first.ID, jobs.StatusSucceeded)
	if ran.Load() {
		t.Fatal("queued cancelled task executed")
	}
}

func TestRunnerSubmitWithCleanupRunsExactlyOnce(t *testing.T) {
	svc, runner := newRunnerTestEnv(t, 1)

	// Normal completion: cleanup must run before the terminal row is visible.
	job := newRunnerJob(t, svc)
	var completed atomic.Int32
	var completedStatus atomic.Value
	if err := runner.SubmitWithCleanup(job.ID, func(ctx context.Context) (any, error) {
		return "ok", nil
	}, func() {
		got, err := svc.Get(context.Background(), job.ID)
		if err == nil {
			completedStatus.Store(got.Status)
		}
		completed.Add(1)
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitRunnerJob(t, svc, job.ID, jobs.StatusSucceeded)
	deadline := time.Now().Add(2 * time.Second)
	for completed.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("completed cleanup count = %d, want 1", completed.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	if completed.Load() != 1 {
		t.Fatalf("completed cleanup count = %d, want 1", completed.Load())
	}
	if status, _ := completedStatus.Load().(string); status != jobs.StatusRunning {
		t.Fatalf("cleanup observed status = %q, want running", status)
	}

	// Queued cancellation runs cleanup without invoking the task.
	blocker := newRunnerJob(t, svc)
	started := make(chan struct{})
	release := make(chan struct{})
	if err := runner.Submit(blocker.ID, func(ctx context.Context) (any, error) {
		close(started)
		<-release
		return "blocker", nil
	}); err != nil {
		t.Fatalf("submit blocker: %v", err)
	}
	<-started
	waitRunnerJob(t, svc, blocker.ID, jobs.StatusRunning)

	queued := newRunnerJob(t, svc)
	var ran atomic.Bool
	var cleaned atomic.Int32
	var cleanedStatus atomic.Value
	if err := runner.SubmitWithCleanup(queued.ID, func(ctx context.Context) (any, error) {
		ran.Store(true)
		return "queued", nil
	}, func() {
		got, err := svc.Get(context.Background(), queued.ID)
		if err == nil {
			cleanedStatus.Store(got.Status)
		}
		cleaned.Add(1)
	}); err != nil {
		t.Fatalf("submit queued: %v", err)
	}
	waitRunnerJob(t, svc, queued.ID, jobs.StatusPending)
	if err := svc.MarkCancelling(context.Background(), queued.ID); err != nil {
		t.Fatalf("mark queued cancelling: %v", err)
	}
	if !runner.Cancel(queued.ID) {
		t.Fatal("runner.Cancel returned false for queued job")
	}
	waitRunnerJob(t, svc, queued.ID, jobs.StatusCancelled)
	deadline = time.Now().Add(2 * time.Second)
	for cleaned.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("queued cleanup count = %d, want 1", cleaned.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ran.Load() {
		t.Fatal("queued task ran after cancellation")
	}
	if status, _ := cleanedStatus.Load().(string); status != jobs.StatusCancelling {
		t.Fatalf("queued cleanup observed status = %q, want cancelling", status)
	}
	close(release)
	waitRunnerJob(t, svc, blocker.ID, jobs.StatusSucceeded)

	// Submission failure still releases cleanup exactly once.
	var failedCleanup atomic.Int32
	stopped := NewRunner(svc, 1)
	if err := stopped.SubmitWithCleanup(newRunnerJob(t, svc).ID, func(ctx context.Context) (any, error) {
		return "never", nil
	}, func() { failedCleanup.Add(1) }); err == nil {
		t.Fatal("submit on unstarted runner succeeded")
	}
	if failedCleanup.Load() != 1 {
		t.Fatalf("stopped submit cleanup count = %d, want 1", failedCleanup.Load())
	}
}

func TestRunnerStopCancelsPendingAndRunning(t *testing.T) {
	svc, runner := newRunnerTestEnv(t, 1)
	running := newRunnerJob(t, svc)
	started := make(chan struct{})
	if err := runner.Submit(running.ID, func(ctx context.Context) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}); err != nil {
		t.Fatalf("submit running: %v", err)
	}
	<-started
	waitRunnerJob(t, svc, running.ID, jobs.StatusRunning)

	pending := newRunnerJob(t, svc)
	if err := runner.Submit(pending.ID, func(ctx context.Context) (any, error) {
		return "unexpected", nil
	}); err != nil {
		t.Fatalf("submit pending: %v", err)
	}
	waitRunnerJob(t, svc, pending.ID, jobs.StatusPending)

	runner.Stop()
	waitRunnerJob(t, svc, running.ID, jobs.StatusCancelled)
	waitRunnerJob(t, svc, pending.ID, jobs.StatusCancelled)
}
