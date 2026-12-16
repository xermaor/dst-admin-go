package room

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/worker"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type stubConfig struct {
	cfg dstConfig.DstConfig
}

func (s stubConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s stubConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

type fakeProcess struct {
	mu      sync.Mutex
	running map[string]bool
	starts  []string
	stops   []string
	cpu     string
	rss     string
}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{running: map[string]bool{}, cpu: "12.5", rss: "2048"}
}

func (f *fakeProcess) key(cluster, level string) string { return cluster + "/" + level }

func (f *fakeProcess) SessionName(cluster, level string) string { return cluster + "_" + level }

func (f *fakeProcess) Start(cluster, level string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[f.key(cluster, level)] = true
	f.starts = append(f.starts, level)
	return nil
}

func (f *fakeProcess) Stop(cluster, level string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[f.key(cluster, level)] = false
	f.stops = append(f.stops, level)
	return nil
}

func (f *fakeProcess) StartAll(string) error { return nil }
func (f *fakeProcess) StopAll(string) error  { return nil }

func (f *fakeProcess) Status(cluster, level string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[f.key(cluster, level)], nil
}

func (f *fakeProcess) Command(string, string, string) error { return nil }

func (f *fakeProcess) PsAuxSpecified(string, string) game.DstPsAux {
	return game.DstPsAux{CpuUage: f.cpu, MemUage: "1.0", RSS: f.rss, VSZ: "1000"}
}

func (f *fakeProcess) isRunning(level string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running["Cluster_1/"+level]
}

type testEnv struct {
	base       string
	cfg        *platformconfig.Config
	stub       stubConfig
	resolver   *archive.PathResolver
	gameCfg    *gameConfig.GameConfig
	fakeProc   *fakeProcess
	levelSvc   *level.LevelService
	saveHealth *savehealth.Service
	db         *gorm.DB
	jobs       *jobs.Service
	runner     *worker.Runner
	audits     *audit.Service
	svc        *Service
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	root := findRepoRoot(t)
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	base, err := os.MkdirTemp("", "dst-room-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Legacy file helpers may keep Windows handles briefly after writes, so
		// retry cleanup and do not fail the test on a transient lock.
		for i := 0; i < 10; i++ {
			if err := os.RemoveAll(base); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	stub := stubConfig{cfg: dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: base,
		Conf_dir:                "DoNotStarveTogether",
		Force_install_dir:       filepath.Join(base, "dst"),
	}}
	cfg := &platformconfig.Config{DataDir: filepath.Join(base, "data")}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolver, err := archive.NewPathResolver(cfg, stub)
	if err != nil {
		t.Fatal(err)
	}
	levelConfigUtils := levelConfig.NewLevelConfigUtils(resolver)
	gameCfg := gameConfig.NewGameConfig(resolver, levelConfigUtils)
	fakeProc := newFakeProcess()
	levelSvc := level.NewLevelService(fakeProc, stub, resolver, levelConfigUtils)
	saveHealthSvc := savehealth.NewService(resolver, stub)

	databasePath := filepath.Join(base, "room.db")
	db, err := gorm.Open(sqlite.Open(databasePath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.OperationJob{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}

	auditSvc := audit.NewService(db)
	jobSvc := jobs.NewService(db, nil)
	runner := worker.NewRunner(jobSvc, 2)
	runnerCtx, cancelRunner := context.WithCancel(context.Background())
	runner.Start(runnerCtx)
	t.Cleanup(func() {
		cancelRunner()
		runner.Stop()
	})

	clusterDir := resolver.ClusterPath("Cluster_1")
	if err := os.MkdirAll(clusterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ini := gameConfig.ClusterIni{
		ClusterName:        "Test Room",
		ClusterDescription: "desc",
		ClusterIntention:   "cooperative",
		ClusterPassword:    "secret-pass",
		ClusterLanguage:    "zh",
		MaxPlayers:         8,
		GameMode:           "survival",
		Pvp:                false,
		PauseWhenNobody:    true,
		VoteEnabled:        true,
		VoteKickEnabled:    true,
		LanOnlyCluster:     false,
		OfflineCluster:     false,
		WhitelistSlots:     0,
		TickRate:           15,
		ConsoleEnabled:     true,
		MaxSnapshots:       6,
		ShardEnabled:       true,
		BindIp:             "127.0.0.1",
		MasterIp:           "127.0.0.1",
		MasterPort:         10888,
		ClusterKey:         "cluster-key",
	}
	if err := gameCfg.SaveClusterIni("Cluster_1", &ini); err != nil {
		t.Fatal(err)
	}
	if err := gameCfg.SaveClusterToken("Cluster_1", "real-token-123"); err != nil {
		t.Fatal(err)
	}

	svc := NewService(cfg, stub, gameCfg, resolver, fakeProc, levelSvc, saveHealthSvc, auditSvc, jobSvc, runner)
	return &testEnv{
		base: base, cfg: cfg, stub: stub, resolver: resolver, gameCfg: gameCfg,
		fakeProc: fakeProc, levelSvc: levelSvc, saveHealth: saveHealthSvc,
		db: db, jobs: jobSvc, runner: runner, audits: auditSvc, svc: svc,
	}
}

func requireAppError(t *testing.T, err error, status int, code string) *apperrors.AppError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected AppError status=%d code=%s, got nil", status, code)
	}
	appErr, ok := apperrors.As(err)
	if !ok {
		t.Fatalf("expected AppError, got %T: %v", err, err)
	}
	if appErr.HTTPStatus != status || appErr.ErrorCode != code {
		t.Fatalf("expected status=%d code=%s, got status=%d code=%s msg=%s", status, code, appErr.HTTPStatus, appErr.ErrorCode, appErr.Message)
	}
	return appErr
}

func TestConfigGetMaskAndETag(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	dto, etag, err := env.svc.GetConfig(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if dto.ClusterName != "Test Room" || dto.MaxPlayers != 8 || dto.GameMode != "survival" {
		t.Fatalf("unexpected dto: %+v", dto)
	}
	if dto.ClusterToken != maskedToken || !dto.TokenSet {
		t.Fatalf("token should be masked, got %q tokenSet=%v", dto.ClusterToken, dto.TokenSet)
	}
	if dto.ETag != etag || etag == "" {
		t.Fatalf("dto etag %q != returned etag %q", dto.ETag, etag)
	}
	raw, err := os.ReadFile(filepath.Join(env.resolver.ClusterPath("Cluster_1"), "cluster.ini"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if want := hex.EncodeToString(sum[:]); etag != want {
		t.Fatalf("etag %q != sha256(raw) %q", etag, want)
	}

	revealed, _, err := env.svc.GetConfig(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if revealed.ClusterToken != "real-token-123" || !revealed.TokenSet {
		t.Fatalf("revealed token mismatch: %q", revealed.ClusterToken)
	}

	// Unset token yields empty token and tokenSet false.
	if err := env.gameCfg.SaveClusterToken("Cluster_1", ""); err != nil {
		t.Fatal(err)
	}
	unset, _, err := env.svc.GetConfig(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if unset.ClusterToken != "" || unset.TokenSet {
		t.Fatalf("unset token should be empty, got %q tokenSet=%v", unset.ClusterToken, unset.TokenSet)
	}
}

func TestConfigUpdatePreconditionsValidationAndBackup(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	_, etag, err := env.svc.GetConfig(ctx, false)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = env.svc.UpdateConfig(ctx, "", ConfigUpdate{MaxPlayers: new(uint(10))}, "alice", "req-0")
	requireAppError(t, err, 428, apperrors.ERR_PRECONDITION_REQUIRED)

	_, _, _, err = env.svc.UpdateConfig(ctx, "deadbeef", ConfigUpdate{MaxPlayers: new(uint(10))}, "alice", "req-0")
	requireAppError(t, err, 412, apperrors.ERR_VERSION_CONFLICT)

	appErr := requireAppError(t, func() error {
		_, _, _, e := env.svc.UpdateConfig(ctx, etag, ConfigUpdate{GameMode: new("bogus")}, "alice", "req-1")
		return e
	}(), 422, apperrors.ERR_INVALID_PARAMS)
	rawDetails, _ := json.Marshal(appErr.Details)
	if !strings.Contains(string(rawDetails), "gameMode") {
		t.Fatalf("expected gameMode details, got %s", rawDetails)
	}

	for name, update := range map[string]ConfigUpdate{
		"name too long":  {ClusterName: new(strings.Repeat("a", 65))},
		"empty name":     {ClusterName: new("   ")},
		"control name":   {ClusterName: new("bad\x01name")},
		"max players 0":  {MaxPlayers: new(uint(0))},
		"max players 65": {MaxPlayers: new(uint(65))},
		"password long":  {ClusterPassword: new(strings.Repeat("p", 65))},
		"bad port":       {MasterPort: new(uint(70000))},
		"token conflict": {ClusterToken: "abc", ClearToken: true},
	} {
		err := func() error {
			_, _, _, e := env.svc.UpdateConfig(ctx, etag, update, "alice", "req-invalid")
			return e
		}()
		if err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
		appErr, ok := apperrors.As(err)
		if !ok || appErr.HTTPStatus != 422 || appErr.ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatalf("%s: expected 422 ERR_INVALID_PARAMS, got %v", name, err)
		}
	}

	update := ConfigUpdate{
		ClusterName:        new("New Room"),
		MaxPlayers:         new(uint(16)),
		Pvp:                new(true),
		PauseWhenNoPlayers: new(false),
		GameMode:           new("endless"),
		ClearToken:         true,
	}
	updated, newETag, diff, err := env.svc.UpdateConfig(ctx, etag, update, "alice", "req-2")
	if err != nil {
		t.Fatal(err)
	}
	if newETag == etag || newETag != updated.ETag {
		t.Fatalf("etag should change: old=%q new=%q dto=%q", etag, newETag, updated.ETag)
	}
	if updated.ClusterName != "New Room" || updated.MaxPlayers != 16 || !updated.Pvp || updated.PauseWhenNoPlayers || updated.GameMode != "endless" {
		t.Fatalf("unexpected updated dto: %+v", updated)
	}
	if updated.TokenSet || updated.ClusterToken != "" {
		t.Fatalf("token should be cleared, got %q tokenSet=%v", updated.ClusterToken, updated.TokenSet)
	}
	diffSet := map[string]bool{}
	for _, d := range diff {
		diffSet[d] = true
	}
	for _, want := range []string{"clusterName", "maxPlayers", "pvp", "pauseWhenNoPlayers", "gameMode", "clusterToken"} {
		if !diffSet[want] {
			t.Fatalf("diff missing %q: %v", want, diff)
		}
	}
	if diffSet["clusterPassword"] || diffSet["clusterDescription"] {
		t.Fatalf("unchanged field reported in diff: %v", diff)
	}

	backups, err := filepath.Glob(filepath.Join(env.cfg.DataDir, "backups", "room", "*-cluster.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("expected 1 cluster.ini backup, got %v", backups)
	}
	backupData, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(backupData), "cluster_name = Test Room") {
		t.Fatalf("backup should contain old content: %s", string(backupData))
	}

	reloaded, reloadETag, err := env.svc.GetConfig(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if reloadETag != newETag || reloaded.ClusterName != "New Room" || reloaded.MaxPlayers != 16 {
		t.Fatalf("reloaded config mismatch: %+v etag=%q", reloaded, reloadETag)
	}

	// Replace token and ensure masking plus audit redaction.
	replaced, _, diff, err := env.svc.UpdateConfig(ctx, reloadETag, ConfigUpdate{ClusterToken: "new-secret-token"}, "bob", "req-3")
	if err != nil {
		t.Fatal(err)
	}
	if !replaced.TokenSet || replaced.ClusterToken != maskedToken {
		t.Fatalf("token should be set and masked, got %q tokenSet=%v", replaced.ClusterToken, replaced.TokenSet)
	}
	if len(diff) != 1 || diff[0] != "clusterToken" {
		t.Fatalf("expected only clusterToken diff, got %v", diff)
	}
	revealed, _, err := env.svc.GetConfig(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if revealed.ClusterToken != "new-secret-token" {
		t.Fatalf("token not persisted: %q", revealed.ClusterToken)
	}

	var logs []model.AuditLog
	if err := env.db.Order("id asc").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) < 2 {
		t.Fatalf("expected audit logs, got %d", len(logs))
	}
	for _, l := range logs {
		if l.Action != "room.config.update" || l.Target != "cluster.ini" {
			t.Fatalf("unexpected audit entry: %+v", l)
		}
		if strings.Contains(l.Detail, "new-secret-token") || strings.Contains(l.Detail, "secret-pass") || strings.Contains(l.Detail, "real-token-123") {
			t.Fatalf("audit detail leaked secret: %s", l.Detail)
		}
	}
	if !strings.Contains(logs[len(logs)-1].Detail, "updated") {
		t.Fatalf("latest audit should mark token updated: %s", logs[len(logs)-1].Detail)
	}
}

func TestAccessListFlow(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if _, _, err := env.svc.GetAccessList(ctx, "bogus"); err == nil {
		t.Fatal("expected error for invalid list")
	} else {
		requireAppError(t, err, 400, apperrors.ERR_INVALID_PARAMS)
	}

	initial, etag, err := env.svc.GetAccessList(ctx, "admins")
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Items) != 0 || initial.List != "admins" {
		t.Fatalf("unexpected initial list: %+v", initial)
	}
	if want := hashBytes(nil); etag != want {
		t.Fatalf("empty etag %q != %q", etag, want)
	}

	_, _, err = env.svc.UpdateAccessList(ctx, "admins", "", []string{"KU_1"}, "alice", "req-1")
	requireAppError(t, err, 428, apperrors.ERR_PRECONDITION_REQUIRED)
	_, _, err = env.svc.UpdateAccessList(ctx, "admins", "wrong", []string{"KU_1"}, "alice", "req-1")
	requireAppError(t, err, 412, apperrors.ERR_VERSION_CONFLICT)

	updated, newETag, err := env.svc.UpdateAccessList(ctx, "admins", etag, []string{" KU_1 ", "KU_2", "KU_1"}, "alice", "req-2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(updated.Items, ",") != "KU_1,KU_2" {
		t.Fatalf("expected trimmed dedupe preserving order, got %v", updated.Items)
	}
	if updated.ETag != newETag {
		t.Fatalf("dto etag mismatch: %q vs %q", updated.ETag, newETag)
	}
	if want := hashBytes([]byte("KU_1\nKU_2")); newETag != want {
		t.Fatalf("etag %q != %q", newETag, want)
	}
	if updated.UpdatedAt == "" {
		t.Fatal("expected updatedAt")
	}
	raw, err := env.gameCfg.GetAdminList("Cluster_1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(raw, ",") != "KU_1,KU_2" {
		t.Fatalf("saved admin list mismatch: %v", raw)
	}
	backups, err := filepath.Glob(filepath.Join(env.cfg.DataDir, "backups", "room", "*-admins.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("expected admins backup, got %v", backups)
	}

	for name, items := range map[string][]string{
		"empty":      {""},
		"control":    {"bad\nline"},
		"too long":   {strings.Repeat("x", 65)},
		"blank trim": {"   "},
	} {
		_, _, err := env.svc.UpdateAccessList(ctx, "admins", newETag, items, "alice", "req-bad")
		if err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
		appErr, ok := apperrors.As(err)
		if !ok || appErr.HTTPStatus != 422 || appErr.ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatalf("%s: expected 422 ERR_INVALID_PARAMS, got %v", name, err)
		}
	}

	// whitelist/blacklist round trip.
	for _, list := range []string{"whitelist", "blacklist"} {
		dto, et, err := env.svc.GetAccessList(ctx, list)
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := env.svc.UpdateAccessList(ctx, list, et, []string{"KU_9"}, "alice", "req-"+list)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Items) != 1 || got.Items[0] != "KU_9" || got.List != list {
			t.Fatalf("%s unexpected dto: %+v (initial %+v)", list, got, dto)
		}
	}

	var logs []model.AuditLog
	if err := env.db.Where("action = ?", "room.access_list.update").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 3 {
		t.Fatalf("expected 3 access list audit logs, got %d", len(logs))
	}
}

func waitJob(t *testing.T, env *testEnv, id uint, want string) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, err := env.jobs.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == want {
			return job
		}
		if job.Status == jobs.StatusFailed || job.Status == jobs.StatusCancelled {
			t.Fatalf("job terminal state %s: %+v", job.Status, job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, _ := env.jobs.Get(context.Background(), id)
	t.Fatalf("timeout waiting for job %s, last=%+v", want, job)
	return nil
}

func TestRoomActions(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	_, err := env.svc.Action(ctx, "explode", "alice", "req-1")
	requireAppError(t, err, 400, apperrors.ERR_INVALID_ACTION)

	// Ensure worlds exist.
	worlds := env.svc.worlds()
	if len(worlds) == 0 {
		t.Fatal("expected at least one world")
	}
	worldUUID := worlds[0].Uuid

	job, err := env.svc.Action(ctx, "start", "alice", "req-2")
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != "room.start" || job.ClusterName != "Cluster_1" || job.Target != "all" || job.Operator != "alice" {
		t.Fatalf("unexpected job: %+v", job)
	}
	done := waitJob(t, env, job.ID, jobs.StatusSucceeded)
	if !env.fakeProc.isRunning(worldUUID) {
		t.Fatalf("world %s should be running", worldUUID)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(done.Result), &result); err != nil {
		t.Fatalf("result json: %v %q", err, done.Result)
	}
	if int(result["worlds"].(float64)) != len(worlds) {
		t.Fatalf("unexpected result worlds: %v", result)
	}

	stopJob, err := env.svc.Action(ctx, "stop", "alice", "req-3")
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, env, stopJob.ID, jobs.StatusSucceeded)
	if env.fakeProc.isRunning(worldUUID) {
		t.Fatal("world should be stopped")
	}

	restartJob, err := env.svc.Action(ctx, "restart", "alice", "req-4")
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, env, restartJob.ID, jobs.StatusSucceeded)
	if !env.fakeProc.isRunning(worldUUID) {
		t.Fatal("world should be running after restart")
	}
}

func TestOverviewAndHealth(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	worlds := env.svc.worlds()
	if len(worlds) == 0 {
		t.Fatal("expected worlds")
	}
	first := worlds[0]
	if err := env.fakeProc.Start("Cluster_1", first.Uuid); err != nil {
		t.Fatal(err)
	}

	overview, err := env.svc.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if overview.ClusterName != "Cluster_1" || overview.TotalWorlds != len(worlds) || overview.RunningWorlds != 1 {
		t.Fatalf("unexpected overview: %+v", overview)
	}
	if _, err := time.Parse(time.RFC3339, overview.GeneratedAt); err != nil {
		t.Fatalf("generatedAt not RFC3339: %q", overview.GeneratedAt)
	}
	if overview.SaveHealth == nil {
		t.Fatal("expected saveHealth summary")
	}
	if overview.LuaJit.Installed {
		t.Fatal("luaJit placeholder should be uninstalled")
	}
	w0 := overview.Worlds[0]
	if !w0.Running || w0.Status != "running" || w0.Port != first.ServerIni.ServerPort {
		t.Fatalf("unexpected world summary: %+v", w0)
	}
	if w0.CpuPercent == nil || *w0.CpuPercent != 12.5 {
		t.Fatalf("expected cpu percent 12.5, got %v", w0.CpuPercent)
	}
	if w0.RssBytes == nil || *w0.RssBytes != 2048*1024 {
		t.Fatalf("expected rss bytes, got %v", w0.RssBytes)
	}

	health, err := env.svc.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(health.Checks) == 0 || health.CheckedAt == "" {
		t.Fatalf("unexpected health: %+v", health)
	}
	byID := map[string]HealthCheck{}
	for _, c := range health.Checks {
		byID[c.ID] = c
	}
	if c, ok := byID["config"]; !ok || c.Status != checkStatusOK {
		t.Fatalf("config check should be ok: %+v", byID)
	}
	if c, ok := byID["writable"]; !ok || c.Status != checkStatusOK {
		t.Fatalf("writable check should be ok: %+v", byID)
	}
	if _, ok := byID["save-health"]; !ok {
		t.Fatalf("missing save-health check: %+v", byID)
	}
	if _, ok := byID["world-dir:"+first.Uuid]; !ok {
		t.Fatalf("missing world dir check: %+v", byID)
	}

	// Missing cluster.ini must surface an error check and overall error.
	if err := os.Remove(filepath.Join(env.resolver.ClusterPath("Cluster_1"), "cluster.ini")); err != nil {
		t.Fatal(err)
	}
	health, err = env.svc.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if health.Status != checkStatusError {
		t.Fatalf("expected overall error when cluster.ini missing, got %s", health.Status)
	}
	found := false
	for _, c := range health.Checks {
		if c.ID == "config" && c.Status == checkStatusError {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected config error check: %+v", health.Checks)
	}
}
