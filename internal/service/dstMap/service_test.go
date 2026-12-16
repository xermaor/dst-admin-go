package dstMap

import (
	"context"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/worker"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type mapTestDstConfig struct {
	cfg dstConfig.DstConfig
}

func (s mapTestDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s mapTestDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

type mapTestEnv struct {
	svc        *Service
	jobs       *jobs.Service
	runner     *worker.Runner
	clusterDir string
}

func mapTestWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mapTestWriteSave(t *testing.T, clusterDir, worldUUID string) string {
	t.Helper()
	tiles := base64.StdEncoding.EncodeToString([]byte{0, 7, 0, 31, 0, 6, 0, 39})
	content := fmt.Sprintf(`height=1,width=4,tiles="%s"`, tiles)
	path := filepath.Join(clusterDir, worldUUID, "save", "session", "0123456789ABCDEF", "0000000001")
	mapTestWriteFile(t, path, content)
	return path
}

func newMapTestEnv(t *testing.T) *mapTestEnv {
	t.Helper()
	root := t.TempDir()
	storageRoot := filepath.Join(root, "storage")
	dstCfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
	}
	stub := mapTestDstConfig{cfg: dstCfg}
	resolver, err := archive.NewPathResolver(nil, stub)
	if err != nil {
		t.Fatal(err)
	}
	clusterDir := resolver.ClusterPath("Cluster_1")
	mapTestWriteFile(t, filepath.Join(clusterDir, "level.json"), `{"levelList":[{"name":"Forest","file":"Master"},{"name":"Caves","file":"Caves"}]}`)
	for _, world := range []string{"Master", "Caves"} {
		mapTestWriteFile(t, filepath.Join(clusterDir, world, "server.ini"), "[SHARD]\nis_master = false\nname = "+world+"\n")
		mapTestWriteFile(t, filepath.Join(clusterDir, world, "leveldataoverride.lua"), "return {}")
		mapTestWriteFile(t, filepath.Join(clusterDir, world, "modoverrides.lua"), "return {}")
	}

	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "jobs.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.OperationJob{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	levelConfigUtils := levelConfig.NewLevelConfigUtils(resolver)
	levelSvc := level.NewLevelService(nil, stub, resolver, levelConfigUtils)
	jobsSvc := jobs.NewService(db, nil)
	auditSvc := audit.NewService(db)
	runner := worker.NewRunner(jobsSvc, 1)
	runner.Start(context.Background())
	t.Cleanup(runner.Stop)
	svc := NewService(resolver, stub, levelSvc, NewDSTMapGenerator(), jobsSvc, runner, auditSvc)
	return &mapTestEnv{svc: svc, jobs: jobsSvc, runner: runner, clusterDir: clusterDir}
}

func mapTestWaitJob(t *testing.T, jobsSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, err := jobsSvc.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("get job %d: %v", id, err)
		}
		switch job.Status {
		case jobs.StatusSucceeded, jobs.StatusFailed, jobs.StatusCancelled, jobs.StatusInterrupted:
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %d did not finish in time", id)
	return nil
}

func requireMapAppError(t *testing.T, err error, status int, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected AppError %d %s, got nil", status, code)
	}
	appErr, ok := apperrors.As(err)
	if !ok {
		t.Fatalf("expected AppError, got %T: %v", err, err)
	}
	if appErr.HTTPStatus != status || appErr.ErrorCode != code {
		t.Fatalf("got AppError %d %s (%s), want %d %s", appErr.HTTPStatus, appErr.ErrorCode, appErr.Message, status, code)
	}
}

func TestMapServiceStatusAndRender(t *testing.T) {
	env := newMapTestEnv(t)
	ctx := context.Background()
	savePath := mapTestWriteSave(t, env.clusterDir, "Master")

	status, err := env.svc.GetStatus(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if status.WorldUUID != "Master" || status.WorldName != "Forest" {
		t.Fatalf("unexpected world identity: %+v", status)
	}
	if !status.SaveAvailable || status.SaveUpdatedAt == nil {
		t.Fatalf("expected save metadata: %+v", status)
	}
	if status.ImageAvailable || status.Stale || status.Width != 4 || status.Height != 1 {
		t.Fatalf("unexpected initial status: %+v", status)
	}
	if _, err := env.svc.ImagePath(ctx, "Master"); err == nil {
		t.Fatal("image path should not exist before render")
	} else {
		requireMapAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	}

	// Lookup by display name resolves to the same world.
	byName, err := env.svc.GetStatus(ctx, "Forest")
	if err != nil || byName.WorldUUID != "Master" {
		t.Fatalf("get status by name failed: %+v err=%v", byName, err)
	}

	job, err := env.svc.Render(ctx, "Master", false, "alice", "req-map-1")
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != "map.render" || job.Target != "Forest" || job.TargetID != "Master" || job.Operator != "alice" {
		t.Fatalf("unexpected job: %+v", job)
	}
	done := mapTestWaitJob(t, env.jobs, job.ID)
	if done.Status != jobs.StatusSucceeded {
		t.Fatalf("render job status = %s error=%s (%s)", done.Status, done.Error, done.ErrorCode)
	}

	outputPath := filepath.Join(env.clusterDir, "dst_map_Master.jpg")
	file, err := os.Open(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(file)
	_ = file.Close()
	if err != nil {
		t.Fatalf("generated map is not valid png: %v", err)
	}
	if cfg.Width != 64 || cfg.Height != 16 {
		t.Fatalf("generated map size = %dx%d, want 64x16", cfg.Width, cfg.Height)
	}

	status, err = env.svc.GetStatus(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if !status.ImageAvailable || status.Stale || status.ImageUpdatedAt == nil || status.SizeBytes <= 0 || status.ImageVersion == "" {
		t.Fatalf("unexpected post-render status: %+v", status)
	}
	imagePath, err := env.svc.ImagePath(ctx, "Master")
	if err != nil || imagePath != outputPath {
		t.Fatalf("image path = %q err=%v", imagePath, err)
	}

	// Fresh cache is reused when force is false.
	beforeInfo, err := os.Stat(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	cachedJob, err := env.svc.Render(ctx, "Master", false, "alice", "req-map-2")
	if err != nil {
		t.Fatal(err)
	}
	if done := mapTestWaitJob(t, env.jobs, cachedJob.ID); done.Status != jobs.StatusSucceeded {
		t.Fatalf("cached render job status = %s error=%s", done.Status, done.Error)
	}
	afterInfo, err := os.Stat(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("fresh cache was rewritten: before=%v after=%v", beforeInfo.ModTime(), afterInfo.ModTime())
	}

	// Older cached image is marked stale and regenerated by the next render.
	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(outputPath, past, past); err != nil {
		t.Fatal(err)
	}
	status, err = env.svc.GetStatus(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Stale {
		t.Fatalf("expected stale map after touching older timestamp: %+v", status)
	}
	if err := os.Chtimes(savePath, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	regenJob, err := env.svc.Render(ctx, "Master", false, "alice", "req-map-3")
	if err != nil {
		t.Fatal(err)
	}
	if done := mapTestWaitJob(t, env.jobs, regenJob.ID); done.Status != jobs.StatusSucceeded {
		t.Fatalf("regen render job status = %s error=%s", done.Status, done.Error)
	}
	status, err = env.svc.GetStatus(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if status.Stale {
		t.Fatalf("map should be fresh after regeneration: %+v", status)
	}
}

func TestMapServiceMissingSaveAndInvalidWorld(t *testing.T) {
	env := newMapTestEnv(t)
	ctx := context.Background()

	status, err := env.svc.GetStatus(ctx, "Caves")
	if err != nil {
		t.Fatal(err)
	}
	if status.WorldUUID != "Caves" || status.SaveAvailable || status.ImageAvailable {
		t.Fatalf("unexpected no-save status: %+v", status)
	}
	_, err = env.svc.Render(ctx, "Caves", false, "alice", "req-map-missing")
	requireMapAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)

	_, err = env.svc.GetStatus(ctx, "../evil")
	requireMapAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	_, err = env.svc.Render(ctx, "missing", false, "alice", "req-map-missing-world")
	requireMapAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	_, err = env.svc.ImagePath(ctx, "missing")
	requireMapAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
}
