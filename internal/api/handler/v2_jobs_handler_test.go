package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/worker"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type jobsTestEnv struct {
	engine *gin.Engine
	jobs   *jobs.Service
	runner *worker.Runner
	db     *gorm.DB
}

func newJobsTestEnv(t *testing.T) *jobsTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "jobs.db")), &gorm.Config{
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
	jobsSvc := jobs.NewService(db, nil)
	runner := worker.NewRunner(jobsSvc, 2)
	runner.Start(context.Background())
	t.Cleanup(runner.Stop)

	engine := gin.New()
	NewV2JobsHandler(jobsSvc, runner).RegisterProtected(engine.Group("/api/v2"))
	return &jobsTestEnv{engine: engine, jobs: jobsSvc, runner: runner, db: db}
}

func jobsTestPost(t *testing.T, env *jobsTestEnv, id uint) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/jobs/"+strconv.FormatUint(uint64(id), 10)+"/cancel", nil)
	w := httptest.NewRecorder()
	env.engine.ServeHTTP(w, req)
	var envBody map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &envBody); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return w, envBody
}

func waitJobStatus(t *testing.T, svc *jobs.Service, id uint, want string) *model.OperationJob {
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

func createTestJob(t *testing.T, env *jobsTestEnv, kind string) *model.OperationJob {
	t.Helper()
	job, err := env.jobs.Create(context.Background(), jobs.CreateRequest{
		Kind: kind, ClusterName: "c1", Target: "master", Operator: "tester",
	})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	return job
}

func TestV2JobsCancelPendingAndTerminal(t *testing.T) {
	env := newJobsTestEnv(t)
	job := createTestJob(t, env, "backup")

	w, envBody := jobsTestPost(t, env, job.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("pending cancel status = %d body=%s", w.Code, w.Body.String())
	}
	data, _ := envBody["data"].(map[string]any)
	if data["status"] != jobs.StatusCancelled || data["finishedAt"] == nil || data["cancelable"] != false {
		t.Fatalf("pending cancel data = %+v", data)
	}

	w, envBody = jobsTestPost(t, env, job.ID)
	if w.Code != http.StatusConflict || envBody["errorCode"] != "ERR_JOB_NOT_CANCELABLE" {
		t.Fatalf("repeat cancel status = %d body=%s", w.Code, w.Body.String())
	}

	w, envBody = jobsTestPost(t, env, 999999)
	if w.Code != http.StatusNotFound || envBody["errorCode"] != "ERR_NOT_FOUND" {
		t.Fatalf("missing cancel status = %d body=%s", w.Code, w.Body.String())
	}
}

func TestV2JobsCancelRunningWaitsForWorkerAck(t *testing.T) {
	env := newJobsTestEnv(t)
	job := createTestJob(t, env, "luajit.download")
	started := make(chan struct{})
	release := make(chan struct{})
	err := env.runner.Submit(job.ID, func(ctx context.Context) (any, error) {
		close(started)
		<-ctx.Done()
		<-release
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	<-started
	waitJobStatus(t, env.jobs, job.ID, jobs.StatusRunning)

	w, envBody := jobsTestPost(t, env, job.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel running status = %d body=%s", w.Code, w.Body.String())
	}
	data, _ := envBody["data"].(map[string]any)
	if data["status"] != jobs.StatusCancelling || data["finishedAt"] != nil || data["cancelable"] != false {
		t.Fatalf("cancel running data = %+v", data)
	}
	got, _ := env.jobs.Get(context.Background(), job.ID)
	if got.Status != jobs.StatusCancelling || got.FinishedAt != nil {
		t.Fatalf("row before ack = %+v", got)
	}

	close(release)
	cancelled := waitJobStatus(t, env.jobs, job.ID, jobs.StatusCancelled)
	if cancelled.FinishedAt == nil {
		t.Fatalf("cancelled row missing finishedAt: %+v", cancelled)
	}
}

func TestV2JobsCancelCompletionRace(t *testing.T) {
	env := newJobsTestEnv(t)
	job := createTestJob(t, env, "luajit.download")
	started := make(chan struct{})
	finish := make(chan struct{})
	err := env.runner.Submit(job.ID, func(ctx context.Context) (any, error) {
		close(started)
		// Deliberately ignore cancellation and complete successfully.
		<-finish
		return map[string]any{"completed": true}, nil
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	<-started
	waitJobStatus(t, env.jobs, job.ID, jobs.StatusRunning)

	w, envBody := jobsTestPost(t, env, job.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel race status = %d body=%s", w.Code, w.Body.String())
	}
	data, _ := envBody["data"].(map[string]any)
	if data["status"] != jobs.StatusCancelling {
		t.Fatalf("cancel race data = %+v", data)
	}
	close(finish)
	succeeded := waitJobStatus(t, env.jobs, job.ID, jobs.StatusSucceeded)
	if succeeded.Result == "" {
		t.Fatalf("completion lost result: %+v", succeeded)
	}

	w, envBody = jobsTestPost(t, env, job.ID)
	if w.Code != http.StatusConflict || envBody["errorCode"] != "ERR_JOB_NOT_CANCELABLE" {
		t.Fatalf("cancel after completion status = %d body=%s", w.Code, w.Body.String())
	}
}

func TestV2JobsRejectNonCancelableStage(t *testing.T) {
	env := newJobsTestEnv(t)
	job := createTestJob(t, env, "luajit.download")
	stageReady := make(chan struct{})
	finish := make(chan struct{})
	err := env.runner.Submit(job.ID, func(ctx context.Context) (any, error) {
		_ = env.jobs.UpdateProgress(context.Background(), job.ID, jobs.ProgressUpdate{
			Stage: "commit", Progress: 50, Message: "committing files",
		})
		close(stageReady)
		<-finish
		return map[string]any{"installed": true}, nil
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	<-stageReady
	waitJobStatus(t, env.jobs, job.ID, jobs.StatusRunning)

	w, envBody := jobsTestPost(t, env, job.ID)
	if w.Code != http.StatusConflict || envBody["errorCode"] != "ERR_JOB_NOT_CANCELABLE" {
		t.Fatalf("cancel commit stage status = %d body=%s", w.Code, w.Body.String())
	}
	got, _ := env.jobs.Get(context.Background(), job.ID)
	if got.Status != jobs.StatusRunning || jobs.Cancelable(got) {
		t.Fatalf("noncancelable row = %+v", got)
	}
	close(finish)
	waitJobStatus(t, env.jobs, job.ID, jobs.StatusSucceeded)
}
func TestV2JobsCancelRunnerOwnedQueuedJob(t *testing.T) {
	env := newJobsTestEnv(t)
	blockers := make([]*model.OperationJob, 0, 2)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	for range 2 {
		blocker := createTestJob(t, env, "luajit.download")
		blockers = append(blockers, blocker)
		if err := env.runner.Submit(blocker.ID, func(ctx context.Context) (any, error) {
			started <- struct{}{}
			<-release
			return "blocked", nil
		}); err != nil {
			t.Fatalf("submit blocker: %v", err)
		}
	}
	for range 2 {
		<-started
	}

	queued := createTestJob(t, env, "luajit.download")
	var taskRan atomic.Bool
	cleanupRelease := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-cleanupRelease:
		default:
			close(cleanupRelease)
		}
	})
	if err := env.runner.SubmitWithCleanup(queued.ID, func(ctx context.Context) (any, error) {
		taskRan.Store(true)
		return "unexpected", nil
	}, func() { <-cleanupRelease }); err != nil {
		t.Fatalf("submit queued: %v", err)
	}
	waitJobStatus(t, env.jobs, queued.ID, jobs.StatusPending)

	w, envBody := jobsTestPost(t, env, queued.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("queued cancel status = %d body=%s", w.Code, w.Body.String())
	}
	data, _ := envBody["data"].(map[string]any)
	if data["status"] != jobs.StatusCancelling || data["cancelable"] != false {
		t.Fatalf("queued cancel data = %+v", data)
	}
	close(cleanupRelease)
	got := waitJobStatus(t, env.jobs, queued.ID, jobs.StatusCancelled)
	if got.FinishedAt == nil {
		t.Fatalf("queued cancelled job missing finishedAt: %+v", got)
	}
	if taskRan.Load() {
		t.Fatal("queued task executed after cancellation")
	}
	close(release)
	for _, blocker := range blockers {
		waitJobStatus(t, env.jobs, blocker.ID, jobs.StatusSucceeded)
	}
}

func TestV2JobsRejectRunningJobWithoutRunnerOwner(t *testing.T) {
	env := newJobsTestEnv(t)
	for _, kind := range []string{"luajit.download", "backup.create"} {
		job := createTestJob(t, env, kind)
		if err := env.db.Model(&model.OperationJob{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":     jobs.StatusRunning,
			"started_at": time.Now(),
		}).Error; err != nil {
			t.Fatalf("mark running: %v", err)
		}
		w, envBody := jobsTestPost(t, env, job.ID)
		if w.Code != http.StatusConflict || envBody["errorCode"] != "ERR_JOB_NOT_CANCELABLE" {
			t.Fatalf("%s unowned cancel status = %d body=%s", kind, w.Code, w.Body.String())
		}
		got, err := env.jobs.Get(context.Background(), job.ID)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		if got.Status != jobs.StatusRunning || got.FinishedAt != nil {
			t.Fatalf("%s unowned job changed: %+v", kind, got)
		}
	}
}
