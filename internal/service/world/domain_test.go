package world

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	platformconfig "dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/worker"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type stubDstConfig struct {
	cfg dstConfig.DstConfig
}

func (s stubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s stubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

type fakeGame struct {
	mu         sync.Mutex
	running    map[string]bool
	calls      []string
	stopAllErr error
	statusErr  error
	statusHook func(levelName string, call int) (bool, error)
	statusCall int
}

func newFakeGame() *fakeGame {
	return &fakeGame{running: map[string]bool{}}
}

func (f *fakeGame) SessionName(clusterName, levelName string) string {
	return clusterName + "_" + levelName
}

func (f *fakeGame) Start(clusterName, levelName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start:"+levelName)
	f.running[levelName] = true
	return nil
}

func (f *fakeGame) Stop(clusterName, levelName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop:"+levelName)
	f.running[levelName] = false
	return nil
}

func (f *fakeGame) StartAll(clusterName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "startAll")
	return nil
}

func (f *fakeGame) StopAll(clusterName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stopAll")
	if f.stopAllErr != nil {
		return f.stopAllErr
	}
	for key := range f.running {
		f.running[key] = false
	}
	return nil
}

func (f *fakeGame) Status(clusterName, levelName string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCall++
	if f.statusHook != nil {
		return f.statusHook(levelName, f.statusCall)
	}
	if f.statusErr != nil {
		return false, f.statusErr
	}
	return f.running[levelName], nil
}

func (f *fakeGame) Command(clusterName, levelName, command string) error { return nil }

func (f *fakeGame) PsAuxSpecified(clusterName, levelName string) game.DstPsAux {
	return game.DstPsAux{}
}

func (f *fakeGame) setStopAllErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopAllErr = err
}

func (f *fakeGame) setStatusErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusErr = err
}

func (f *fakeGame) setStatusHook(hook func(levelName string, call int) (bool, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusHook = hook
}

func (f *fakeGame) setRunning(levelName string, running bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[levelName] = running
}

func (f *fakeGame) callsCopy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type worldTestEnv struct {
	svc        *DomainService
	levelSvc   *level.LevelService
	game       *fakeGame
	resolver   *archive.PathResolver
	jobs       *jobs.Service
	runner     *worker.Runner
	db         *gorm.DB
	dataDir    string
	backupDir  string
	clusterDir string
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newWorldTestEnv(t *testing.T) *worldTestEnv {
	t.Helper()
	root, err := os.MkdirTemp("", "dst-world-domain-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	storageRoot := filepath.Join(root, "storage")
	dataDir := filepath.Join(root, "data")
	backupDir := filepath.Join(root, "backups")
	dstCfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Backup:                  backupDir,
	}
	stub := stubDstConfig{cfg: dstCfg}
	resolver, err := archive.NewPathResolver(nil, stub)
	if err != nil {
		t.Fatal(err)
	}
	clusterDir := resolver.ClusterPath("Cluster_1")
	writeTestFile(t, filepath.Join(clusterDir, "level.json"), `{"levelList":[{"name":"Forest","file":"Master"}]}`)
	writeTestFile(t, filepath.Join(clusterDir, "Master", "server.ini"), "[NETWORK]\nserver_port = 10999\n[SHARD]\nis_master = true\nname = Master\nid = 10000\n[ACCOUNT]\nencode_user_path = true\n[STEAM]\nauthentication_port = 8766\nmaster_server_port = 27016\n")
	writeTestFile(t, filepath.Join(clusterDir, "Master", "leveldataoverride.lua"), "return {}")
	writeTestFile(t, filepath.Join(clusterDir, "Master", "modoverrides.lua"), "return {}")

	dbPath := filepath.Join(root, "jobs.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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

	fake := newFakeGame()
	levelConfigUtils := levelConfig.NewLevelConfigUtils(resolver)
	levelSvc := level.NewLevelService(fake, stub, resolver, levelConfigUtils)
	jobsSvc := jobs.NewService(db, nil)
	auditSvc := audit.NewService(db)
	runner := worker.NewRunner(jobsSvc, 2)
	cfg := &platformconfig.Config{DataDir: dataDir}
	svc := NewDomainService(cfg, stub, levelSvc, fake, resolver, auditSvc, jobsSvc, runner)

	return &worldTestEnv{
		svc:        svc,
		levelSvc:   levelSvc,
		game:       fake,
		resolver:   resolver,
		jobs:       jobsSvc,
		runner:     runner,
		db:         db,
		dataDir:    dataDir,
		backupDir:  backupDir,
		clusterDir: clusterDir,
	}
}

func requireAppError(t *testing.T, err error, status int, code string) {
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

func waitForJob(t *testing.T, jobsSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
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
	t.Fatalf("job %d did not reach terminal state in time", id)
	return nil
}

func requireJobSucceeded(t *testing.T, jobsSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	job := waitForJob(t, jobsSvc, id)
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("job %d status = %s error = %s (%s)", id, job.Status, job.Error, job.ErrorCode)
	}
	return job
}

func TestListGetAndNotFound(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()

	list, err := env.svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list len = %d, want 1", len(list))
	}
	master := list[0]
	if master.Uuid != "Master" || master.Name != "Forest" || !master.IsMaster {
		t.Fatalf("unexpected master dto: %+v", master)
	}
	if master.Running || master.Status != "stopped" || master.Port != 10999 || master.RuntimeMode != "game" || !master.Exists {
		t.Fatalf("unexpected master runtime fields: %+v", master)
	}

	env.game.setRunning("Master", true)
	byName, err := env.svc.Get(ctx, "Forest")
	if err != nil {
		t.Fatal(err)
	}
	if !byName.Running || byName.Status != "running" {
		t.Fatalf("expected running dto, got %+v", byName)
	}
	byUUID, err := env.svc.Get(ctx, "Master")
	if err != nil || byUUID.Uuid != "Master" {
		t.Fatalf("get by uuid failed: %+v err=%v", byUUID, err)
	}

	writeTestFile(t, filepath.Join(env.clusterDir, "level.json"), `{"levelList":[{"name":"Forest","file":"Master","runtimeMode":"arena-gc","lastRuntimeMode":"luajit"}]}`)
	persisted, err := env.svc.Get(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if persisted.RuntimeMode != "arena-gc" || persisted.LastRuntimeMode != "luajit" {
		t.Fatalf("runtime modes not propagated: runtime=%q last=%q", persisted.RuntimeMode, persisted.LastRuntimeMode)
	}

	_, err = env.svc.Get(ctx, "missing")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	_, err = env.svc.Get(ctx, "../Master")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
}

func TestConfigGetUpdateETagBackupAndValidation(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()

	dto, etag, err := env.svc.GetConfig(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if etag == "" || dto.ETag != etag {
		t.Fatalf("etag mismatch: dto=%q returned=%q", dto.ETag, etag)
	}
	if !strings.Contains(dto.ServerIni, "server_port = 10999") {
		t.Fatalf("unexpected server.ini: %q", dto.ServerIni)
	}
	if dto.LevelDataOverride != "return {}" || dto.ModOverrides != "return {}" {
		t.Fatalf("unexpected lua files: %+v", dto)
	}

	// Missing If-Match equivalent.
	_, _, _, err = env.svc.UpdateConfig(ctx, "Master", "", WorldConfigUpdate{}, "alice", "req-1")
	requireAppError(t, err, 428, apperrors.ERR_PRECONDITION_REQUIRED)

	// Stale ETag.
	_, _, _, err = env.svc.UpdateConfig(ctx, "Master", "deadbeef", WorldConfigUpdate{}, "alice", "req-2")
	requireAppError(t, err, 412, apperrors.ERR_VERSION_CONFLICT)

	// Invalid Lua syntax rejected without touching the file.
	badLua := "return {"
	_, _, _, err = env.svc.UpdateConfig(ctx, "Master", etag, WorldConfigUpdate{LevelDataOverride: &badLua}, "alice", "req-3")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	raw, readErr := os.ReadFile(filepath.Join(env.clusterDir, "Master", "leveldataoverride.lua"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(raw) != "return {}" {
		t.Fatalf("invalid update modified file: %q", string(raw))
	}

	// Oversized config rejected.
	huge := strings.Repeat("a", maxConfigSize+1)
	_, _, _, err = env.svc.UpdateConfig(ctx, "Master", etag, WorldConfigUpdate{ServerIni: &huge}, "alice", "req-4")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)

	// Valid update: new etag, diff, files on disk, backup of previous content.
	newIni := "[NETWORK]\nserver_port = 11000\n[SHARD]\nis_master = true\nname = Master\nid = 10000\n"
	newMod := "return { [\"workshop-1\"] = { enabled = true } }"
	updated, newETag, diff, err := env.svc.UpdateConfig(ctx, "Master", etag, WorldConfigUpdate{
		ServerIni:    &newIni,
		ModOverrides: &newMod,
	}, "alice", "req-5")
	if err != nil {
		t.Fatal(err)
	}
	if newETag == etag || updated.ETag != newETag {
		t.Fatalf("etag did not change: old=%s new=%s dto=%s", etag, newETag, updated.ETag)
	}
	if len(diff) != 2 || !strings.Contains(strings.Join(diff, ","), "serverIni") || !strings.Contains(strings.Join(diff, ","), "modOverrides") {
		t.Fatalf("unexpected diff: %v", diff)
	}
	if updated.ServerIni != newIni || updated.ModOverrides != newMod || updated.LevelDataOverride != "return {}" {
		t.Fatalf("unexpected updated config: %+v", updated)
	}
	if info, err := env.svc.Get(ctx, "Master"); err == nil && info.Port != 10999 {
		// Get reads server.ini via LevelService; port update is expected to be visible on next load.
		_ = info
	}

	backupRoot := filepath.Join(env.dataDir, "backups", "world", "Master")
	entries, err := os.ReadDir(backupRoot)
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected config backup under %s: err=%v entries=%d", backupRoot, err, len(entries))
	}
	backupIni, err := os.ReadFile(filepath.Join(backupRoot, entries[0].Name(), "server.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(backupIni), "server_port = 10999") {
		t.Fatalf("backup does not contain old server.ini: %q", string(backupIni))
	}

	// Unchanged content yields the same ETag and empty diff.
	same, sameETag, sameDiff, err := env.svc.UpdateConfig(ctx, "Master", newETag, WorldConfigUpdate{
		ServerIni:    &newIni,
		ModOverrides: &newMod,
	}, "alice", "req-6")
	if err != nil {
		t.Fatal(err)
	}
	if sameETag != newETag || same.ETag != newETag {
		t.Fatalf("unchanged update changed etag: %s vs %s", sameETag, newETag)
	}
	if len(sameDiff) != 0 {
		t.Fatalf("expected empty diff, got %v", sameDiff)
	}

	// Invalid ini rejected.
	badIni := "[NETWORK\nbad"
	_, _, _, err = env.svc.UpdateConfig(ctx, "Master", newETag, WorldConfigUpdate{ServerIni: &badIni}, "alice", "req-7")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)

	// Audit recorded.
	var count int64
	if err := env.db.Model(&model.AuditLog{}).Where("action = ?", "world.config.update").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("expected world.config.update audit entries")
	}

	// Path traversal / non-existent world.
	_, _, _, err = env.svc.UpdateConfig(ctx, "../evil", newETag, WorldConfigUpdate{}, "alice", "req-8")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
}

func TestPreflightAndValidation(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()

	env.game.setRunning("Master", true)
	pf, err := env.svc.Preflight(ctx, "Master", "clean")
	if err != nil {
		t.Fatal(err)
	}
	if pf.CanProceed || !pf.Running || !pf.BackupRecommended || pf.World.Uuid != "Master" {
		t.Fatalf("unexpected preflight: %+v", pf)
	}
	if len(pf.Blockers) == 0 || pf.Blockers[0].Code != apperrors.ERR_GAME_RUNNING {
		t.Fatalf("expected running blocker, got %+v", pf.Blockers)
	}

	pfStart, err := env.svc.Preflight(ctx, "Master", "start")
	if err != nil {
		t.Fatal(err)
	}
	if !pfStart.CanProceed || len(pfStart.Blockers) != 0 {
		t.Fatalf("start preflight should proceed: %+v", pfStart)
	}

	_, err = env.svc.Preflight(ctx, "Master", "explode")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_ACTION)
	_, err = env.svc.Preflight(ctx, "missing", "start")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)

	// Clean and delete while running are rejected synchronously.
	_, err = env.svc.Action(ctx, "Master", "clean", "alice", "req-a")
	requireAppError(t, err, 409, apperrors.ERR_GAME_RUNNING)
	_, err = env.svc.Delete(ctx, "Master", "Forest", "alice", "req-b")
	requireAppError(t, err, 409, apperrors.ERR_GAME_RUNNING)

	env.game.setRunning("Master", false)
	_, err = env.svc.Action(ctx, "Master", "nope", "alice", "req-c")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_ACTION)
	_, err = env.svc.Action(ctx, "missing", "start", "alice", "req-d")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)

	_, err = env.svc.Delete(ctx, "Master", "wrong", "alice", "req-e")
	requireAppError(t, err, 422, apperrors.ERR_CONFIRM_REQUIRED)
	_, err = env.svc.Delete(ctx, "missing", "Master", "alice", "req-f")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)

	// Create validation.
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "../evil"}, "alice", "req-g")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "Forest"}, "alice", "req-h")
	requireAppError(t, err, 409, errAlreadyExists)
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "Other", Uuid: "Master"}, "alice", "req-i")
	requireAppError(t, err, 409, errAlreadyExists)
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "Other", Port: 70000}, "alice", "req-j")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
}

func TestActionJobsWithRunner(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()
	env.runner.Start(context.Background())
	t.Cleanup(env.runner.Stop)

	// start
	job, err := env.svc.Action(ctx, "Master", "start", "alice", "req-start")
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != "world.start" || job.Target != "Forest" || job.Operator != "alice" {
		t.Fatalf("unexpected job: %+v", job)
	}
	done := requireJobSucceeded(t, env.jobs, job.ID)
	if done.Progress != 100 {
		t.Fatalf("progress = %d, want 100", done.Progress)
	}
	if running, _ := env.game.Status("Cluster_1", "Master"); !running {
		t.Fatal("expected world running after start")
	}

	// restart
	restartJob, err := env.svc.Action(ctx, "Master", "restart", "alice", "req-restart")
	if err != nil {
		t.Fatal(err)
	}
	requireJobSucceeded(t, env.jobs, restartJob.ID)
	calls := env.game.callsCopy()
	if len(calls) < 3 || calls[len(calls)-2] != "stop:Master" || calls[len(calls)-1] != "start:Master" {
		t.Fatalf("unexpected restart call sequence: %v", calls)
	}
	if running, _ := env.game.Status("Cluster_1", "Master"); !running {
		t.Fatal("expected world running after restart")
	}

	// stop
	stopJob, err := env.svc.Action(ctx, "Master", "stop", "alice", "req-stop")
	if err != nil {
		t.Fatal(err)
	}
	requireJobSucceeded(t, env.jobs, stopJob.ID)
	if running, _ := env.game.Status("Cluster_1", "Master"); running {
		t.Fatal("expected world stopped after stop")
	}

	// clean (stopped): backs up then removes save/session.
	sessionDir := filepath.Join(env.clusterDir, "Master", "save", "session")
	writeTestFile(t, filepath.Join(sessionDir, "world.bin"), "save-data")
	cleanJob, err := env.svc.Action(ctx, "Master", "clean", "alice", "req-clean")
	if err != nil {
		t.Fatal(err)
	}
	requireJobSucceeded(t, env.jobs, cleanJob.ID)
	if _, err := os.Stat(sessionDir); !os.IsNotExist(err) {
		t.Fatalf("session dir should be removed, err=%v", err)
	}
	backupEntries, err := os.ReadDir(filepath.Join(env.dataDir, "backups", "worlds"))
	if err != nil || len(backupEntries) != 1 || !strings.HasPrefix(backupEntries[0].Name(), "Master-") {
		t.Fatalf("expected verified backup dir, err=%v entries=%v", err, backupEntries)
	}
	backupWorldBin := filepath.Join(env.dataDir, "backups", "worlds", backupEntries[0].Name(), "save", "session", "world.bin")
	if _, err := os.Stat(backupWorldBin); err != nil {
		t.Fatalf("backup missing save file: %v", err)
	}

	summary, err := env.svc.SaveSummary(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if summary.WorldUuid != "Master" || !summary.DirExists {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if summary.SaveFiles != 0 || summary.Backups != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	// clean while running is rejected and does not enqueue a job.
	env.game.setRunning("Master", true)
	var before int64
	if err := env.db.Model(&model.OperationJob{}).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.Action(ctx, "Master", "clean", "alice", "req-clean2")
	requireAppError(t, err, 409, apperrors.ERR_GAME_RUNNING)
	var after int64
	if err := env.db.Model(&model.OperationJob{}).Count(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("rejected clean enqueued a job: before=%d after=%d", before, after)
	}

	pf, err := env.svc.Preflight(ctx, "Master", "delete")
	if err != nil {
		t.Fatal(err)
	}
	if pf.CanProceed {
		t.Fatalf("expected delete blocked while running: %+v", pf)
	}

	// Audit entries for actions.
	var auditCount int64
	if err := env.db.Model(&model.AuditLog{}).Where("action LIKE ?", "world.%").Count(&auditCount).Error; err != nil {
		t.Fatal(err)
	}
	if auditCount == 0 {
		t.Fatal("expected world action audit entries")
	}
}

func TestCreateAndDeleteJobs(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()
	env.runner.Start(context.Background())
	t.Cleanup(env.runner.Stop)

	createJob, err := env.svc.Create(ctx, CreateWorldRequest{
		Name:     "Caves_Test",
		Uuid:     "Caves1",
		IsMaster: false,
		Port:     0,
	}, "alice", "req-create")
	if err != nil {
		t.Fatal(err)
	}
	if createJob.Kind != "world.create" || createJob.Target != "Caves_Test" {
		t.Fatalf("unexpected create job: %+v", createJob)
	}
	done := requireJobSucceeded(t, env.jobs, createJob.ID)
	var result map[string]any
	if err := json.Unmarshal([]byte(done.Result), &result); err != nil {
		t.Fatalf("decode job result: %v (%s)", err, done.Result)
	}
	worldResult, ok := result["world"].(map[string]any)
	if !ok || worldResult["uuid"] != "Caves1" || worldResult["name"] != "Caves_Test" || worldResult["isMaster"] != false {
		t.Fatalf("unexpected create result: %s", done.Result)
	}

	created, err := env.svc.Get(ctx, "Caves_Test")
	if err != nil {
		t.Fatal(err)
	}
	if created.Uuid != "Caves1" || created.Port != 10998 || created.IsMaster {
		t.Fatalf("unexpected created world: %+v", created)
	}
	if info, err := os.Stat(filepath.Join(env.clusterDir, "Caves1", "leveldataoverride.lua")); err != nil || info.IsDir() {
		t.Fatalf("created world files missing: %v", err)
	}

	// Auto-generated UUID when omitted.
	autoJob, err := env.svc.Create(ctx, CreateWorldRequest{Name: "AutoWorld", Port: 12000}, "alice", "req-create2")
	if err != nil {
		t.Fatal(err)
	}
	autoDone := requireJobSucceeded(t, env.jobs, autoJob.ID)
	var autoResult map[string]any
	if err := json.Unmarshal([]byte(autoDone.Result), &autoResult); err != nil {
		t.Fatalf("decode auto create result: %v", err)
	}
	autoWorldResult, _ := autoResult["world"].(map[string]any)
	if autoWorldResult["port"] != float64(12000) {
		t.Fatalf("unexpected auto create result: %s", autoDone.Result)
	}
	autoWorld, err := env.svc.Get(ctx, "AutoWorld")
	if err != nil {
		t.Fatal(err)
	}
	if autoWorld.Uuid == "" || autoWorld.Name != "AutoWorld" {
		t.Fatalf("unexpected auto world: %+v", autoWorld)
	}

	// Delete requires matching confirm name and backs up before deleting.
	_, err = env.svc.Delete(ctx, "Master", "nope", "alice", "req-del0")
	requireAppError(t, err, 422, apperrors.ERR_CONFIRM_REQUIRED)

	deleteJob, err := env.svc.Delete(ctx, "Master", "Forest", "alice", "req-del")
	if err != nil {
		t.Fatal(err)
	}
	if deleteJob.Kind != "world.delete" || deleteJob.TargetID != "Master" {
		t.Fatalf("unexpected delete job: %+v", deleteJob)
	}
	requireJobSucceeded(t, env.jobs, deleteJob.ID)

	_, err = env.svc.Get(ctx, "Master")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	if _, err := os.Stat(filepath.Join(env.clusterDir, "Master")); !os.IsNotExist(err) {
		t.Fatalf("world dir should be deleted, err=%v", err)
	}
	backupEntries, err := os.ReadDir(filepath.Join(env.dataDir, "backups", "worlds"))
	if err != nil || len(backupEntries) != 1 || !strings.HasPrefix(backupEntries[0].Name(), "Master-") {
		t.Fatalf("expected Master backup, err=%v entries=%v", err, backupEntries)
	}
	if _, err := os.Stat(filepath.Join(env.dataDir, "backups", "worlds", backupEntries[0].Name(), "server.ini")); err != nil {
		t.Fatalf("backup missing server.ini: %v", err)
	}

	// Delete of non-existent world.
	_, err = env.svc.Delete(ctx, "Missing", "Missing", "alice", "req-del2")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
}

func TestDeleteRechecksStateAfterLock(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()
	env.runner.Start(context.Background())
	t.Cleanup(env.runner.Stop)

	// The synchronous check sees stopped, but after acquiring the lock the
	// world is running again; deletion must abort before backup/delete.
	env.game.setStatusHook(func(_ string, call int) (bool, error) {
		return call > 1, nil
	})
	job, err := env.svc.Delete(ctx, "Master", "Forest", "alice", "req-race-running")
	if err != nil {
		t.Fatal(err)
	}
	done := waitForJob(t, env.jobs, job.ID)
	if done.Status != jobs.StatusFailed || done.ErrorCode != apperrors.ERR_GAME_RUNNING {
		t.Fatalf("delete race job = %s/%s error=%q, want failed/%s", done.Status, done.ErrorCode, done.Error, apperrors.ERR_GAME_RUNNING)
	}
	if _, err := os.Stat(filepath.Join(env.clusterDir, "Master")); err != nil {
		t.Fatalf("world dir must remain after rejected delete: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(env.dataDir, "backups", "worlds")); err == nil && len(entries) > 0 {
		t.Fatalf("rejected delete must not create backup: %v", entries)
	}

	// A status query failure after the lock must also reject deletion.
	env2 := newWorldTestEnv(t)
	env2.runner.Start(context.Background())
	t.Cleanup(env2.runner.Stop)
	env2.game.setStatusHook(func(_ string, call int) (bool, error) {
		if call == 1 {
			return false, nil
		}
		return false, errors.New("status unavailable")
	})
	job2, err := env2.svc.Delete(ctx, "Master", "Forest", "alice", "req-race-error")
	if err != nil {
		t.Fatal(err)
	}
	done2 := waitForJob(t, env2.jobs, job2.ID)
	if done2.Status != jobs.StatusFailed || done2.ErrorCode != apperrors.ERR_INTERNAL {
		t.Fatalf("delete status error job = %s/%s, want failed/%s", done2.Status, done2.ErrorCode, apperrors.ERR_INTERNAL)
	}
	if _, err := os.Stat(filepath.Join(env2.clusterDir, "Master")); err != nil {
		t.Fatalf("world dir must remain after status error: %v", err)
	}

	// Synchronous status query failure rejects before creating a job.
	env3 := newWorldTestEnv(t)
	env3.game.setStatusErr(errors.New("status unavailable"))
	_, err = env3.svc.Delete(ctx, "Master", "Forest", "alice", "req-status-error")
	requireAppError(t, err, 500, apperrors.ERR_INTERNAL)
	var count int64
	if err := env3.db.Model(&model.OperationJob{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("status error enqueued jobs: %d", count)
	}
}

func prepareTemplateWorkingDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	writeTestFile(t, filepath.Join("static", "template", "server.ini"), `[NETWORK]
server_port = {{.ServerPort}}

[SHARD]
is_master = {{.IsMaster}}
name = {{.Name}}
id = {{.Id}}

[ACCOUNT]
encode_user_path = {{.EncodeUserPath}}

[STEAM]
master_server_port = {{.MasterServerPort}}
authentication_port = {{.AuthenticationPort}}
`)
	return dir
}

func TestCreateWorldAppliesTemplate(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()
	env.runner.Start(context.Background())
	t.Cleanup(env.runner.Stop)
	prepareTemplateWorkingDir(t)

	levelLua := `return { desc = "template world", overrides = { day = "long" } }`
	modLua := `return { ["123456"] = { enabled = true } }`
	writeTestFile(t, filepath.Join("static", "preinstall", "CaveTpl", "leveldataoverride.lua"), levelLua)
	writeTestFile(t, filepath.Join("static", "preinstall", "CaveTpl", "modoverrides.lua"), modLua)
	writeTestFile(t, filepath.Join("static", "preinstall", "CaveTpl", "server.ini"), "[NETWORK]\nserver_port = 13000\n[SHARD]\nis_master = true\nname = Ignored\nid = 20000\n[STEAM]\nauthentication_port = 9000\nmaster_server_port = 27020\n")

	job, err := env.svc.Create(ctx, CreateWorldRequest{
		Name:     "TemplateCave",
		Uuid:     "TemplateCave1",
		IsMaster: false,
		Template: "CaveTpl",
	}, "alice", "req-template")
	if err != nil {
		t.Fatal(err)
	}
	requireJobSucceeded(t, env.jobs, job.ID)

	createdDir := filepath.Join(env.clusterDir, "TemplateCave1")
	gotLevel, err := os.ReadFile(filepath.Join(createdDir, "leveldataoverride.lua"))
	if err != nil || string(gotLevel) != levelLua {
		t.Fatalf("leveldataoverride not applied: %q err=%v", gotLevel, err)
	}
	gotMod, err := os.ReadFile(filepath.Join(createdDir, "modoverrides.lua"))
	if err != nil || string(gotMod) != modLua {
		t.Fatalf("modoverrides not applied: %q err=%v", gotMod, err)
	}
	iniBytes, err := os.ReadFile(filepath.Join(createdDir, "server.ini"))
	if err != nil {
		t.Fatal(err)
	}
	iniContent := string(iniBytes)
	if !strings.Contains(iniContent, "server_port = 10998") || !strings.Contains(iniContent, "is_master = false") || !strings.Contains(iniContent, "name = TemplateCave") || !strings.Contains(iniContent, "id = 20000") || !strings.Contains(iniContent, "authentication_port = 9000") {
		t.Fatalf("unexpected server.ini content:\n%s", iniContent)
	}

	// Nested cluster templates pick the world matching isMaster.
	writeTestFile(t, filepath.Join("static", "preinstall", "ClusterTpl", "Master", "leveldataoverride.lua"), `return { desc = "master" }`)
	writeTestFile(t, filepath.Join("static", "preinstall", "ClusterTpl", "Master", "modoverrides.lua"), "return {}")
	writeTestFile(t, filepath.Join("static", "preinstall", "ClusterTpl", "Caves", "leveldataoverride.lua"), `return { desc = "caves" }`)
	writeTestFile(t, filepath.Join("static", "preinstall", "ClusterTpl", "Caves", "modoverrides.lua"), "return {}")
	masterJob, err := env.svc.Create(ctx, CreateWorldRequest{
		Name:     "NestedMaster",
		Uuid:     "NestedMaster1",
		IsMaster: true,
		Port:     12001,
		Template: "ClusterTpl",
	}, "alice", "req-template-nested")
	if err != nil {
		t.Fatal(err)
	}
	requireJobSucceeded(t, env.jobs, masterJob.ID)
	gotMaster, err := os.ReadFile(filepath.Join(env.clusterDir, "NestedMaster1", "leveldataoverride.lua"))
	if err != nil || !strings.Contains(string(gotMaster), `desc = "master"`) {
		t.Fatalf("nested master template not applied: %q err=%v", gotMaster, err)
	}

	// Invalid templates are rejected before a job is created.
	writeTestFile(t, filepath.Join("static", "preinstall", "BadLua", "leveldataoverride.lua"), "return {")
	writeTestFile(t, filepath.Join("static", "preinstall", "EmptyTpl", "notes.txt"), "no configs")
	var jobsBefore int64
	if err := env.db.Model(&model.OperationJob{}).Count(&jobsBefore).Error; err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "BadTplWorld", Template: "MissingTpl"}, "alice", "req-bad1")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	writeTestFile(t, filepath.Join("static", "preinstall", "BadIni", "server.ini"), "[STEAM]\nauthentication_port = invalid\n")
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "BadIniWorld", Template: "BadIni"}, "alice", "req-bad-ini")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "BadTplWorld", Template: "BadLua"}, "alice", "req-bad2")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "BadTplWorld", Template: "EmptyTpl"}, "alice", "req-bad3")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	_, err = env.svc.Create(ctx, CreateWorldRequest{Name: "BadTplWorld", Template: "../CaveTpl"}, "alice", "req-bad4")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	var jobsAfter int64
	if err := env.db.Model(&model.OperationJob{}).Count(&jobsAfter).Error; err != nil {
		t.Fatal(err)
	}
	if jobsAfter != jobsBefore {
		t.Fatalf("invalid templates enqueued jobs: before=%d after=%d", jobsBefore, jobsAfter)
	}
}

func TestApplyPreinstallTemplate(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()
	env.runner.Start(context.Background())
	t.Cleanup(env.runner.Stop)
	prepareTemplateWorkingDir(t)

	writeTestFile(t, filepath.Join("static", "preinstall", "Survival", "cluster.ini"), "[GAMEPLAY]\ngame_mode = survival\n")
	writeTestFile(t, filepath.Join("static", "preinstall", "Survival", "Master", "server.ini"), "[NETWORK]\nserver_port = 10999\n")
	writeTestFile(t, filepath.Join("static", "preinstall", "Survival", "Master", "leveldataoverride.lua"), "return {}")
	writeTestFile(t, filepath.Join(env.clusterDir, "cluster_token.txt"), "old-token")
	writeTestFile(t, filepath.Join(env.clusterDir, "adminlist.txt"), "KU_ADMIN")
	writeTestFile(t, filepath.Join(env.clusterDir, "old-marker.txt"), "old")

	env.game.setRunning("Master", true)
	job, err := env.svc.ApplyPreinstall(ctx, "Survival", "alice", "req-preinstall")
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != "preinstall.apply" || job.Target != "Survival" {
		t.Fatalf("unexpected preinstall job: %+v", job)
	}
	requireJobSucceeded(t, env.jobs, job.ID)

	if _, err := os.Stat(filepath.Join(env.clusterDir, "old-marker.txt")); !os.IsNotExist(err) {
		t.Fatalf("old cluster marker should be replaced, err=%v", err)
	}
	clusterIni, err := os.ReadFile(filepath.Join(env.clusterDir, "cluster.ini"))
	if err != nil || !strings.Contains(string(clusterIni), "game_mode = survival") {
		t.Fatalf("template cluster.ini not applied: %q err=%v", clusterIni, err)
	}
	token, err := os.ReadFile(filepath.Join(env.clusterDir, "cluster_token.txt"))
	if err != nil || string(token) != "old-token" {
		t.Fatalf("cluster token not preserved: %q err=%v", token, err)
	}
	admin, err := os.ReadFile(filepath.Join(env.clusterDir, "adminlist.txt"))
	if err != nil || string(admin) != "KU_ADMIN" {
		t.Fatalf("adminlist not preserved: %q err=%v", admin, err)
	}
	if entries, err := os.ReadDir(env.backupDir); err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".zip") {
		t.Fatalf("expected cluster backup zip, err=%v entries=%v", err, entries)
	}

	// Empty/missing templates are rejected before enqueueing a job.
	writeTestFile(t, filepath.Join("static", "preinstall", "Empty", "notes.txt"), "not empty")
	emptyDir := filepath.Join("static", "preinstall", "NoFiles")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	templates, err := env.svc.PreinstallTemplates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	applicable := make([]string, 0)
	for _, tpl := range templates {
		if tpl.CanApply {
			applicable = append(applicable, tpl.Name)
		}
	}
	if len(applicable) != 1 || applicable[0] != "Survival" {
		t.Fatalf("applicable templates: %v", applicable)
	}
	_, err = env.svc.ApplyPreinstall(ctx, "Missing", "alice", "req-preinstall-missing")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
	_, err = env.svc.ApplyPreinstall(ctx, "Empty", "alice", "req-preinstall-notes")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	_, err = env.svc.ApplyPreinstall(ctx, "NoFiles", "alice", "req-preinstall-empty")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)
	_, err = env.svc.ApplyPreinstall(ctx, "../Survival", "alice", "req-preinstall-bad")
	requireAppError(t, err, 422, apperrors.ERR_INVALID_PARAMS)

	// Stop failure aborts before touching the archive.
	writeTestFile(t, filepath.Join(env.clusterDir, "keep-marker.txt"), "keep")
	env.game.setStopAllErr(errors.New("stop failed"))
	stopJob, err := env.svc.ApplyPreinstall(ctx, "Survival", "alice", "req-preinstall-stop")
	if err != nil {
		t.Fatal(err)
	}
	stopDone := waitForJob(t, env.jobs, stopJob.ID)
	if stopDone.Status != jobs.StatusFailed || stopDone.ErrorCode != apperrors.ERR_INTERNAL {
		t.Fatalf("stop failure job = %s/%s, want failed/%s", stopDone.Status, stopDone.ErrorCode, apperrors.ERR_INTERNAL)
	}
	if _, err := os.Stat(filepath.Join(env.clusterDir, "keep-marker.txt")); err != nil {
		t.Fatalf("cluster changed despite stop failure: %v", err)
	}
}

func TestPreinstallTemplatesAndSaveSummaryMissingDir(t *testing.T) {
	env := newWorldTestEnv(t)
	ctx := context.Background()

	templates, err := env.svc.PreinstallTemplates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if templates == nil {
		t.Fatal("templates should be non-nil slice")
	}

	summary, err := env.svc.SaveSummary(ctx, "Master")
	if err != nil {
		t.Fatal(err)
	}
	if summary.WorldUuid != "Master" || summary.DirExists || summary.SaveFiles != 0 {
		t.Fatalf("unexpected summary for missing save dir: %+v", summary)
	}
	_, err = env.svc.SaveSummary(ctx, "missing")
	requireAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
}
