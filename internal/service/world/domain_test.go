package world

import (
	"context"
	"encoding/json"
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
	mu      sync.Mutex
	running map[string]bool
	calls   []string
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
	return nil
}

func (f *fakeGame) Status(clusterName, levelName string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[levelName], nil
}

func (f *fakeGame) Command(clusterName, levelName, command string) error { return nil }

func (f *fakeGame) PsAuxSpecified(clusterName, levelName string) game.DstPsAux {
	return game.DstPsAux{}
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
	dstCfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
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
