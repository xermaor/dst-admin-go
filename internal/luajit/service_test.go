package luajit

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	platformconfig "dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/locks"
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

type fakeGameProcess struct {
	mu      sync.Mutex
	running map[string]bool
}

func newFakeGameProcess() *fakeGameProcess {
	return &fakeGameProcess{running: make(map[string]bool)}
}

func (f *fakeGameProcess) SessionName(clusterName, levelName string) string {
	return clusterName + "_" + levelName
}
func (f *fakeGameProcess) Start(clusterName, levelName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[levelName] = true
	return nil
}
func (f *fakeGameProcess) Stop(clusterName, levelName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[levelName] = false
	return nil
}
func (f *fakeGameProcess) StartAll(string) error { return nil }
func (f *fakeGameProcess) StopAll(string) error  { return nil }
func (f *fakeGameProcess) Status(clusterName, levelName string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[levelName], nil
}
func (f *fakeGameProcess) Command(clusterName, levelName, command string) error { return nil }
func (f *fakeGameProcess) PsAuxSpecified(clusterName, levelName string) game.DstPsAux {
	return game.DstPsAux{}
}

type luaJitTestEnv struct {
	t         *testing.T
	svc       *Service
	layout    *InstallLayout
	original  []byte
	jobs      *jobs.Service
	runner    *worker.Runner
	store     *Store
	leases    *locks.LeaseManager
	audits    *audit.Service
	levelSvc  *level.LevelService
	levelJSON string
	dataDir   string
	cluster   string
}

func newLuaJitTestEnv(t *testing.T) *luaJitTestEnv {
	t.Helper()
	root, err := os.MkdirTemp("", "dst-luajit-service-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	storageRoot := filepath.Join(root, "storage")
	dataDir := filepath.Join(root, "data")
	installRoot := filepath.Join(root, "dst")
	dstCfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Bin:                     64,
		Force_install_dir:       installRoot,
	}
	stub := stubDstConfig{cfg: dstCfg}
	resolver, err := archive.NewPathResolver(nil, stub)
	if err != nil {
		t.Fatal(err)
	}
	clusterDir := resolver.ClusterPath("Cluster_1")
	levelJSON := filepath.Join(clusterDir, "level.json")
	mustWriteTestFile(t, levelJSON, `{"levelList":[{"name":"Forest","file":"Master"}]}`)
	mustWriteTestFile(t, filepath.Join(clusterDir, "Master", "server.ini"), "[NETWORK]\nserver_port = 10999\n[SHARD]\nis_master = true\nname = Master\nid = 10000\n[ACCOUNT]\nencode_user_path = true\n[STEAM]\nauthentication_port = 8766\nmaster_server_port = 27016\n")
	mustWriteTestFile(t, filepath.Join(clusterDir, "Master", "leveldataoverride.lua"), "return {}")
	mustWriteTestFile(t, filepath.Join(clusterDir, "Master", "modoverrides.lua"), "return {}")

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

	fakeGame := newFakeGameProcess()
	levelSvc := level.NewLevelService(fakeGame, stub, resolver, levelConfig.NewLevelConfigUtils(resolver))
	jobsSvc := jobs.NewService(db, nil)
	auditSvc := audit.NewService(db)
	runner := worker.NewRunner(jobsSvc, 2)
	runnerCtx, cancelRunner := context.WithCancel(context.Background())
	runner.Start(runnerCtx)
	t.Cleanup(func() {
		cancelRunner()
		runner.Stop()
	})

	for _, dir := range []string{
		filepath.Join(installRoot, "bin64"),
		filepath.Join(installRoot, "mods"),
		filepath.Join(installRoot, "data", "unsafedata"),
		filepath.Join(installRoot, "lib64"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	original := fakeELFHeader()
	if err := os.WriteFile(filepath.Join(installRoot, "bin64", "dontstarve_dedicated_server_nullrenderer_x64"), original, 0o755); err != nil {
		t.Fatal(err)
	}
	layout := newInstallLayout(installRoot)

	store, err := NewStore(filepath.Join(dataDir, "luajit-releases"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &platformconfig.Config{DataDir: dataDir, GitHubAccess: "direct"}
	leases := locks.NewLeaseManager()
	svc := NewService(cfg, stub, levelSvc, store, jobsSvc, runner, auditSvc, leases)
	svc.SetLayoutResolver(func() (*InstallLayout, error) { return layout, nil })
	svc.SetPlatformCheck(func() error { return nil })
	svc.SetDependencyCheck(func(string) ([]string, error) { return nil, nil })
	svc.SetCheckStopped(func(context.Context, *InstallLayout) error { return nil })
	svc.SetWorldRunning(func(string, string) bool { return false })

	return &luaJitTestEnv{
		t:         t,
		svc:       svc,
		layout:    layout,
		original:  original,
		jobs:      jobsSvc,
		runner:    runner,
		store:     store,
		leases:    leases,
		audits:    auditSvc,
		levelSvc:  levelSvc,
		levelJSON: levelJSON,
		dataDir:   dataDir,
		cluster:   "Cluster_1",
	}
}

func (e *luaJitTestEnv) saveRelease(version string) (Release, []byte) {
	e.t.Helper()
	data, rel := packageForVersion(e.t, version)
	saved, err := e.store.Save(context.Background(), bytes.NewReader(data), rel.SHA256)
	if err != nil {
		e.t.Fatalf("save release %s: %v", version, err)
	}
	return saved, data
}

func waitLuaJitJob(t *testing.T, jobsSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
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
	t.Fatalf("job %d did not reach terminal state", id)
	return nil
}

func requireLuaJitJobSucceeded(t *testing.T, jobsSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	job := waitLuaJitJob(t, jobsSvc, id)
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("job %d status=%s error=%s (%s)", id, job.Status, job.Error, job.ErrorCode)
	}
	return job
}

func requireLuaJitAppError(t *testing.T, err error, status int, code string) {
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

func TestServiceInstallStatusAndUninstall(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	rel, _ := env.saveRelease("3.4.3")

	job, err := env.svc.Install(ctx, rel.ID, "runtime", "admin", "req-install")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if job.Kind != installKind || job.Operator != "admin" {
		t.Fatalf("unexpected job: %+v", job)
	}
	done := requireLuaJitJobSucceeded(t, env.jobs, job.ID)
	if !strings.Contains(done.Result, rel.ID) {
		t.Fatalf("job result missing release id: %s", done.Result)
	}

	status, err := env.svc.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !status.Supported || !status.Installed || !status.CanEnable || status.NeedsRepair {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Version != "3.4.3" || status.InstalledReleaseID != rel.ID || status.PackageVersion != "3.4.3" {
		t.Fatalf("unexpected status fields: %+v", status)
	}
	if status.LatestVersion != "3.4.3" || status.UpdateAvailable {
		t.Fatalf("unexpected update fields: %+v", status)
	}
	if len(status.Issues) != 0 {
		t.Fatalf("unexpected issues: %v", status.Issues)
	}

	uninstallJob, err := env.svc.Uninstall(ctx, "admin", "req-uninstall")
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if uninstallJob.Kind != uninstallKind {
		t.Fatalf("unexpected uninstall job kind %q", uninstallJob.Kind)
	}
	requireLuaJitJobSucceeded(t, env.jobs, uninstallJob.ID)
	if got := mustReadTestFile(t, env.layout.Binary); got != string(env.original) {
		t.Fatal("binary not restored after uninstall")
	}
	after, err := env.svc.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status after uninstall: %v", err)
	}
	if after.Installed || after.CanEnable || after.NeedsRepair {
		t.Fatalf("unexpected status after uninstall: %+v", after)
	}
}

func TestServiceImportURLTrustedUpstreamUsesProxyFallback(t *testing.T) {
	env := newLuaJitTestEnv(t)
	zipData, rel := packageForVersion(t, "3.4.3")
	rel.Channel = ChannelUpstream
	rel.Revision = "v3.4.3"
	var directCount, proxyCount atomic.Int32
	direct := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directCount.Add(1)
		http.Error(w, "blocked", http.StatusBadGateway)
	}))
	defer direct.Close()
	proxy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCount.Add(1)
		_, _ = w.Write(zipData)
	}))
	defer proxy.Close()
	rel.SourceURL = direct.URL + "/v3.4.3/" + upstreamAssetName
	if err := SaveUpstreamCache(env.store.cacheDir, rel); err != nil {
		t.Fatalf("SaveUpstreamCache: %v", err)
	}
	upstream := NewUpstreamClient("auto")
	upstream.HTTPClient = &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	upstream.DownloadBaseURL = direct.URL
	upstream.proxyDownloadBase = proxy.URL + "/"
	env.svc.SetUpstreamClient(upstream)

	job, err := env.svc.ImportURL(context.Background(), rel.SourceURL, rel.SHA256, "admin", "req-upstream-proxy")
	if err != nil {
		t.Fatalf("ImportURL: %v", err)
	}
	finished := requireLuaJitJobSucceeded(t, env.jobs, job.ID)
	if finished.Progress != 100 {
		t.Fatalf("progress = %d, want 100", finished.Progress)
	}
	if _, ok := env.store.Path(rel.SHA256); !ok {
		t.Fatal("downloaded upstream package was not cached")
	}
	if directCount.Load() != 1 || proxyCount.Load() != 1 {
		t.Fatalf("direct=%d proxy=%d, want 1/1", directCount.Load(), proxyCount.Load())
	}
}

func TestServiceInstallRunningAndLeasePreconditions(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	env.svc.SetCheckStopped(func(context.Context, *InstallLayout) error {
		return fmt.Errorf("%w: Master running", ErrRunning)
	})
	job, err := env.svc.Install(ctx, fakeSHA("abcd"), "runtime", "admin", "req")
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("Install error = %v, want ErrRunning", err)
	}
	if job != nil {
		t.Fatalf("job should be nil when running, got %+v", job)
	}

	env.svc.SetCheckStopped(func(context.Context, *InstallLayout) error { return nil })
	if !env.leases.Acquire(operationLeaseKey, "other", time.Minute) {
		t.Fatal("failed to acquire test lease")
	}
	defer env.leases.Release(operationLeaseKey, "other")
	job, err = env.svc.Install(ctx, fakeSHA("abcd"), "runtime", "admin", "req")
	if !errors.Is(err, ErrLeaseBusy) {
		t.Fatalf("Install error = %v, want ErrLeaseBusy", err)
	}
	if job != nil {
		t.Fatalf("job should be nil when lease busy, got %+v", job)
	}
}

func TestServiceInstallFailureCodesAndValidation(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()

	if _, err := env.svc.Install(ctx, "not-a-sha", "runtime", "admin", "req"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("invalid release id error = %v, want ErrInvalidPackage", err)
	}
	if _, err := env.svc.ImportURL(ctx, "http://example.com/pkg.zip", fakeSHA("aa"), "admin", "req"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("invalid url error = %v, want ErrInvalidPackage", err)
	}
	if _, err := env.svc.ImportURL(ctx, "https://example.com/pkg.zip", "bad-sha", "admin", "req"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("invalid sha error = %v, want ErrInvalidPackage", err)
	}

	job, err := env.svc.Install(ctx, fakeSHA("beef"), "runtime", "admin", "req")
	if err != nil {
		t.Fatalf("Install missing cache should accept job: %v", err)
	}
	failed := waitLuaJitJob(t, env.jobs, job.ID)
	if failed.Status != jobs.StatusFailed {
		t.Fatalf("job status = %s, want failed", failed.Status)
	}
	if failed.ErrorCode != errCodeInstallFailed {
		t.Fatalf("job errorCode = %q, want %q (error=%s)", failed.ErrorCode, errCodeInstallFailed, failed.Error)
	}
}

func TestServiceCatalogStatusUnsupportedAndUpload(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	env.svc.SetPlatformCheck(func() error {
		return fmt.Errorf("%w: 测试平台不支持", ErrUnsupported)
	})
	data, rel := packageForVersion(t, "3.4.3")
	uploaded, err := env.svc.UploadPackage(ctx, bytes.NewReader(data), rel.SHA256)
	if err != nil {
		t.Fatalf("UploadPackage: %v", err)
	}
	if uploaded.ID != rel.SHA256 || uploaded.Version != "3.4.3" || uploaded.Size != int64(len(data)) {
		t.Fatalf("unexpected uploaded release: %+v", uploaded)
	}

	catalog, err := env.svc.Catalog(ctx, false)
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.Installations) != 1 {
		t.Fatalf("installations = %+v, want 1", catalog.Installations)
	}
	inst := catalog.Installations[0]
	if inst.ID != DefaultInstallationID || inst.Supported || inst.CanInstall {
		t.Fatalf("unexpected installation: %+v", inst)
	}
	if !strings.Contains(inst.Reason, "测试平台不支持") {
		t.Fatalf("installation reason = %q", inst.Reason)
	}
	embeddedCompatID := "18db56f41410ee7be86cd03e2e175aa6e95c5c795c0052346961ee42500167a5"
	if len(catalog.Releases) != 3 || catalog.Releases[0].ID != uploaded.ID || catalog.Releases[2].ID != embeddedCompatID {
		t.Fatalf("unexpected releases: %+v", catalog.Releases)
	}
	if catalog.RecommendedID != embeddedCompatID || !catalog.Cached {
		t.Fatalf("unexpected catalog metadata: %+v", catalog)
	}

	status, err := env.svc.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Supported || status.Installed {
		t.Fatalf("unexpected unsupported status: %+v", status)
	}
	if !strings.Contains(status.Reason, "测试平台不支持") {
		t.Fatalf("status reason = %q", status.Reason)
	}
	if status.LatestVersion != "3.4.3" || status.LastCheckedAt.IsZero() {
		t.Fatalf("unexpected status fields: %+v", status)
	}

	if _, err := env.svc.UploadPackage(ctx, bytes.NewReader(data), fakeSHA("dead")); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("UploadPackage mismatched sha error = %v, want ErrInvalidPackage", err)
	}
}

func TestServiceModeAndLegacyModeMapping(t *testing.T) {
	cases := map[int]string{
		32:  ModeGame,
		64:  ModeGame,
		164: ModeGame,
		100: ModeLuaJIT,
		200: ModeLuaJIT,
		999: "",
	}
	for bin, want := range cases {
		if got := LegacyModeFromBin(bin); got != want {
			t.Fatalf("LegacyModeFromBin(%d) = %q, want %q", bin, got, want)
		}
	}

	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	running := false
	env.svc.SetWorldRunning(func(cluster, uuid string) bool {
		return running && uuid == "Master"
	})

	result, err := env.svc.Mode(ctx, "Master", "luajit")
	if err != nil {
		t.Fatalf("Mode: %v", err)
	}
	if result.WorldUUID != "Master" || result.Mode != "luajit" || result.ActualMode != nil || result.RestartRequired {
		t.Fatalf("unexpected mode result: %+v", result)
	}
	if runtimeMode, _ := levelConfig.ReadLevelRuntimeMode(env.levelJSON, "Master"); runtimeMode != "luajit" {
		t.Fatalf("persisted runtimeMode = %q, want luajit", runtimeMode)
	}

	if err := levelConfig.UpdateLevelRuntimeMode(env.levelJSON, "Master", "luajit", "luajit"); err != nil {
		t.Fatalf("seed lastRuntimeMode: %v", err)
	}
	running = true
	result, err = env.svc.Mode(ctx, "Master", "game")
	if err != nil {
		t.Fatalf("Mode running: %v", err)
	}
	if result.Mode != ModeGame || result.ActualMode == nil || *result.ActualMode != ModeLuaJIT || !result.RestartRequired {
		t.Fatalf("unexpected running mode result: %+v", result)
	}
	if result.LastRuntimeMode != ModeLuaJIT {
		t.Fatalf("lastRuntimeMode = %q, want luajit", result.LastRuntimeMode)
	}
	runtimeMode, lastMode := levelConfig.ReadLevelRuntimeMode(env.levelJSON, "Master")
	if runtimeMode != ModeGame || lastMode != ModeLuaJIT {
		t.Fatalf("persisted modes = %q/%q, want game/luajit", runtimeMode, lastMode)
	}

	_, err = env.svc.Mode(ctx, "Master", "invalid")
	requireLuaJitAppError(t, err, 400, apperrors.ERR_INVALID_REQUEST)
	_, err = env.svc.Mode(ctx, "Nope", ModeGame)
	requireLuaJitAppError(t, err, 404, apperrors.ERR_NOT_FOUND)
}

func TestServiceRollbackUsesHistory(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	relA, _ := env.saveRelease("3.4.3")
	relB, _ := env.saveRelease("3.4.4")

	if _, err := env.svc.Rollback(ctx, "admin", "req-none"); !errors.Is(err, ErrNotCached) {
		t.Fatalf("Rollback without installation error = %v, want ErrNotCached", err)
	}

	jobA, err := env.svc.Install(ctx, relA.ID, "runtime", "admin", "req-a")
	if err != nil {
		t.Fatalf("Install A: %v", err)
	}
	requireLuaJitJobSucceeded(t, env.jobs, jobA.ID)

	jobB, err := env.svc.Install(ctx, relB.ID, "runtime", "admin", "req-b")
	if err != nil {
		t.Fatalf("Install B: %v", err)
	}
	requireLuaJitJobSucceeded(t, env.jobs, jobB.ID)
	status, err := env.svc.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status after B: %v", err)
	}
	if status.Version != "3.4.4" {
		t.Fatalf("installed version = %q, want 3.4.4", status.Version)
	}

	rollbackJob, err := env.svc.Rollback(ctx, "admin", "req-rollback")
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rollbackJob.Kind != rollbackKind {
		t.Fatalf("rollback job kind = %q", rollbackJob.Kind)
	}
	requireLuaJitJobSucceeded(t, env.jobs, rollbackJob.ID)
	status, err = env.svc.Status(ctx, false)
	if err != nil {
		t.Fatalf("Status after rollback: %v", err)
	}
	if !status.Installed || status.Version != "3.4.3" || status.InstalledReleaseID != relA.ID {
		t.Fatalf("unexpected status after rollback: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(env.store.cacheDir, historyFileName)); err != nil {
		t.Fatalf("history file missing: %v", err)
	}
}

func TestServiceRelayGrantAndOpen(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	rel, data := env.saveRelease("3.4.3")

	token, err := env.svc.RelayGrant(ctx, rel.ID)
	if err != nil {
		t.Fatalf("RelayGrant: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("token length = %d, want 64", len(token))
	}
	rc, opened, err := env.svc.OpenRelay(token, rel.ID)
	if err != nil {
		t.Fatalf("OpenRelay: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("read relay: %v", err)
	}
	if opened.ID != rel.ID || !bytes.Equal(got, data) {
		t.Fatalf("relay payload mismatch")
	}
	if _, _, err := env.svc.OpenRelay("wrong-token", rel.ID); !errors.Is(err, ErrRelayToken) {
		t.Fatalf("OpenRelay wrong token error = %v, want ErrRelayToken", err)
	}
	if _, _, err := env.svc.OpenRelay(token, fakeSHA("ffff")); !errors.Is(err, ErrRelayToken) {
		t.Fatalf("OpenRelay wrong release error = %v, want ErrRelayToken", err)
	}
	if _, err := env.svc.RelayGrant(ctx, fakeSHA("ffff")); !errors.Is(err, ErrNotCached) {
		t.Fatalf("RelayGrant uncached error = %v, want ErrNotCached", err)
	}
}

func TestServiceQueuedCancelReleasesOperationLease(t *testing.T) {
	env := newLuaJitTestEnv(t)
	ctx := context.Background()
	blockers := make([]*model.OperationJob, 0, 2)
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	for range 2 {
		job, err := env.jobs.Create(ctx, jobs.CreateRequest{Kind: "test.blocker", ClusterName: env.cluster})
		if err != nil {
			t.Fatalf("create blocker: %v", err)
		}
		blockers = append(blockers, job)
		id := job.ID
		if err := env.runner.Submit(id, func(taskCtx context.Context) (any, error) {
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
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	rawURL := "https://example.com/luajit.zip"
	expectedSHA := strings.Repeat("a", 64)
	job, err := env.svc.ImportURL(ctx, rawURL, expectedSHA, "admin", "req-queued-cancel")
	if err != nil {
		t.Fatalf("ImportURL: %v", err)
	}
	if _, held := env.leases.Held(operationLeaseKey); !held {
		t.Fatal("queued job should hold operation lease")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		got, getErr := env.jobs.Get(ctx, job.ID)
		if getErr != nil {
			t.Fatalf("get job: %v", getErr)
		}
		if got.Status == jobs.StatusPending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job status = %s, want pending", got.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := env.jobs.MarkCancelling(ctx, job.ID); err != nil {
		t.Fatalf("mark queued job cancelling: %v", err)
	}
	if !env.runner.Cancel(job.ID) {
		t.Fatal("runner.Cancel returned false for queued job")
	}
	cancelled := waitLuaJitJob(t, env.jobs, job.ID)
	if cancelled.Status != jobs.StatusCancelled {
		t.Fatalf("cancelled status = %s", cancelled.Status)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		if _, held := env.leases.Held(operationLeaseKey); !held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued cancellation did not release operation lease")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if cancelled.Result != "" {
		t.Fatalf("cancelled queued task produced result: %q", cancelled.Result)
	}
}
