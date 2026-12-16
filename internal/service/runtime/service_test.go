package runtime

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	processqueue "dst-admin-go/internal/platform/process"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/world"

	"gorm.io/gorm"
)

type stubDstConfig struct {
	cfg dstConfig.DstConfig
}

func (s *stubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return s.cfg, nil
}

func (s *stubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error {
	return nil
}

type fakeProcess struct {
	mu          sync.Mutex
	running     map[string]bool
	ps          map[string]game.DstPsAux
	commandErr  error
	commandHook func(cluster, level, command string) error
	commands    []string
	active      int
	maxActive   int
}

func (f *fakeProcess) SessionName(cluster, level string) string {
	return "DST_" + level + "_" + cluster
}
func (f *fakeProcess) Start(cluster, level string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[cluster+":"+level] = true
	return nil
}
func (f *fakeProcess) Stop(cluster, level string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[cluster+":"+level] = false
	return nil
}
func (f *fakeProcess) StartAll(string) error { return nil }
func (f *fakeProcess) StopAll(string) error  { return nil }
func (f *fakeProcess) Status(cluster, level string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[cluster+":"+level], nil
}
func (f *fakeProcess) Command(cluster, level, command string) error {
	f.mu.Lock()
	f.commands = append(f.commands, command)
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	hook := f.commandHook
	err := f.commandErr
	f.mu.Unlock()
	if hook != nil {
		err = hook(cluster, level, command)
	}
	f.mu.Lock()
	f.active--
	f.mu.Unlock()
	return err
}
func (f *fakeProcess) PsAuxSpecified(cluster, level string) game.DstPsAux {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ps[level]
}

func setupRuntimeTest(t *testing.T, proc *fakeProcess) (*Service, *archive.PathResolver, *gorm.DB, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "runtime-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	cfg := &config.Config{DataDir: dir, Db: "test.db"}
	stub := &stubDstConfig{cfg: dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Force_install_dir:       filepath.Join(dir, "dst"),
		Persistent_storage_root: dir,
		Conf_dir:                "DoNotStarveTogether",
	}}
	resolver, err := archive.NewPathResolver(cfg, stub)
	if err != nil {
		t.Fatalf("resolver: %v", err)
	}
	clusterDir := resolver.ClusterPath("Cluster_1")
	if err := os.MkdirAll(filepath.Join(clusterDir, "Master"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(clusterDir, "level.json"), []byte(`{"levelList":[{"name":"Forest","file":"Master"}]}`), 0o644); err != nil {
		t.Fatalf("write level.json: %v", err)
	}
	for _, name := range []string{"leveldataoverride.lua", "modoverrides.lua", "server.ini"} {
		if err := os.WriteFile(filepath.Join(clusterDir, "Master", name), nil, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	levelSvc := level.NewLevelService(proc, stub, resolver, levelConfig.NewLevelConfigUtils(resolver))
	worldSvc := world.NewService(db, levelSvc, proc)
	audits := audit.NewService(db)
	svc := NewService(cfg, stub, proc, levelSvc, resolver, worldSvc, audits, processqueue.NewQueue(5*time.Millisecond))
	svc.logPollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		_ = os.RemoveAll(dir)
	})
	return svc, resolver, db, dir
}

func TestStatusAndTargets(t *testing.T) {
	proc := &fakeProcess{
		running: map[string]bool{"Cluster_1:Master": true},
		ps: map[string]game.DstPsAux{
			"Master": {CpuUage: "12.5", RSS: "2048", VSZ: "8192"},
		},
	}
	svc, _, _, _ := setupRuntimeTest(t, proc)
	status, err := svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.ClusterName != "Cluster_1" || status.OS != goruntime.GOOS || status.Arch != goruntime.GOARCH {
		t.Fatalf("unexpected status header: %+v", status)
	}
	if len(status.Worlds) != 1 {
		t.Fatalf("worlds = %+v", status.Worlds)
	}
	w := status.Worlds[0]
	if w.UUID != "Master" || w.Name != "Forest" || !w.IsMaster || !w.Running || w.Status != "running" {
		t.Fatalf("unexpected world: %+v", w)
	}
	if w.CPUPercent != 12.5 || w.RSSBytes != 2048*1024 || w.VSZBytes != 8192*1024 || w.Port != 10999 {
		t.Fatalf("unexpected metrics: %+v", w)
	}
	if len(status.Targets) != 1 {
		t.Fatalf("targets = %+v", status.Targets)
	}
	target := status.Targets[0]
	if target.ID != "local" || target.Name != "本机" || !target.Online || target.OS != goruntime.GOOS {
		t.Fatalf("unexpected target: %+v", target)
	}
	if len(target.Installations) != 1 || target.Installations[0].ID != "default" || target.Installations[0].Path == "" {
		t.Fatalf("unexpected installation: %+v", target.Installations)
	}
	targets, err := svc.Targets(context.Background())
	if err != nil || len(targets) != 1 || targets[0].Installations[0].Path != target.Installations[0].Path {
		t.Fatalf("Targets = %+v err=%v", targets, err)
	}

	proc.mu.Lock()
	proc.running["Cluster_1:Master"] = false
	proc.mu.Unlock()
	stopped, err := svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status stopped: %v", err)
	}
	if sw := stopped.Worlds[0]; sw.Running || sw.Status != "stopped" || sw.CPUPercent != 0 || sw.RSSBytes != 0 {
		t.Fatalf("unexpected stopped world: %+v", sw)
	}
}

func TestConsoleValidationAuditAndQueue(t *testing.T) {
	proc := &fakeProcess{running: map[string]bool{"Cluster_1:Master": true}}
	svc, _, db, _ := setupRuntimeTest(t, proc)
	ctx := context.Background()

	for _, invalid := range []string{"", "   ", "c_save()\nnext", "a\x00b", strings.Repeat("a", maxConsoleCommandRune+1)} {
		_, err := svc.Console(ctx, "Master", invalid, "alice", "req-x")
		appErr, ok := apperrors.As(err)
		if !ok || appErr.HTTPStatus != 400 {
			t.Fatalf("invalid command %q error = %v", invalid, err)
		}
	}
	_, err := svc.Console(ctx, "Missing", "c_save()", "alice", "req-1")
	if appErr, ok := apperrors.As(err); !ok || appErr.HTTPStatus != 404 {
		t.Fatalf("missing world error = %v", err)
	}

	proc.mu.Lock()
	proc.running["Cluster_1:Master"] = false
	proc.mu.Unlock()
	_, err = svc.Console(ctx, "Master", "c_save()", "alice", "req-2")
	if appErr, ok := apperrors.As(err); !ok || appErr.HTTPStatus != 409 || appErr.ErrorCode != apperrors.ERR_WORLD_NOT_RUNNING {
		t.Fatalf("not running error = %v", err)
	}
	proc.mu.Lock()
	proc.running["Cluster_1:Master"] = true
	proc.commandErr = stderrors.New("screen: no session")
	proc.mu.Unlock()

	result, err := svc.Console(ctx, "Master", " c_save() ", "alice", "req-3")
	if appErr, ok := apperrors.As(err); !ok || appErr.HTTPStatus != 500 || appErr.ErrorCode != apperrors.ERR_INTERNAL {
		t.Fatalf("command failure error = %v", err)
	}
	if result.Success || result.Command != "c_save()" || result.Message == "" || result.RecordedAt.IsZero() {
		t.Fatalf("failure result = %+v", result)
	}
	var records []model.ConsoleRecord
	if err := db.Order("id asc").Find(&records).Error; err != nil {
		t.Fatalf("records: %v", err)
	}
	if len(records) != 1 || records[0].Success || records[0].Operator != "alice" || records[0].LevelName != "Master" || records[0].Command != "c_save()" {
		t.Fatalf("console records = %+v", records)
	}
	var audits []model.AuditLog
	if err := db.Order("id asc").Find(&audits).Error; err != nil {
		t.Fatalf("audits: %v", err)
	}
	if len(audits) != 1 || audits[0].Action != "world.console" || audits[0].Result != "error" || audits[0].Target != "Master" || audits[0].Actor != "alice" || audits[0].RequestID != "req-3" || audits[0].ErrorCode != apperrors.ERR_INTERNAL {
		t.Fatalf("audit records = %+v", audits)
	}

	proc.mu.Lock()
	proc.commandErr = nil
	proc.mu.Unlock()
	okResult, err := svc.Console(ctx, "Master", "c_save()", "bob", "req-4")
	if err != nil || !okResult.Success || okResult.WorldUUID != "Master" {
		t.Fatalf("success result = %+v err=%v", okResult, err)
	}

	// Commands for the same world must serialize through the queue.
	proc.mu.Lock()
	proc.maxActive = 0
	proc.commandHook = func(string, string, string) error {
		time.Sleep(20 * time.Millisecond)
		return nil
	}
	proc.mu.Unlock()

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, callErr := svc.Console(ctx, "Master", "c_save()", "carol", "req-q")
			errs <- callErr
		}()
	}
	wg.Wait()
	close(errs)
	for callErr := range errs {
		if callErr != nil {
			t.Fatalf("queued console: %v", callErr)
		}
	}
	proc.mu.Lock()
	maxActive := proc.maxActive
	commandCount := len(proc.commands)
	proc.mu.Unlock()
	if maxActive != 1 {
		t.Fatalf("max concurrent commands = %d, want 1", maxActive)
	}
	if commandCount != 6 {
		t.Fatalf("command count = %d, want 6", commandCount)
	}
	var auditCount int64
	if err := db.Model(&model.AuditLog{}).Where("action = ?", "world.console").Count(&auditCount).Error; err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if auditCount != 6 {
		t.Fatalf("audit count = %d, want 6", auditCount)
	}
}

func TestFollowLogsWithSnapshotRotationPartialAndRewrite(t *testing.T) {
	proc := &fakeProcess{running: map[string]bool{"Cluster_1:Master": true}}
	svc, resolver, _, _ := setupRuntimeTest(t, proc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logPath := resolver.ServerLogPath("Cluster_1", "Master")
	if err := os.WriteFile(logPath, []byte("l1\nl2\npartial"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}

	var (
		mu        sync.Mutex
		snapshots []LogTailDTO
		tail      []string
	)
	linesCh := make(chan string, 32)
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.FollowLogsWithSnapshot(ctx, "Master", 5, func(snapshot LogTailDTO) error {
			mu.Lock()
			snapshots = append(snapshots, snapshot)
			mu.Unlock()
			return nil
		}, func(line string) error {
			mu.Lock()
			tail = append(tail, line)
			mu.Unlock()
			linesCh <- line
			return nil
		})
	}()

	nextLine := func() string {
		t.Helper()
		select {
		case line := <-linesCh:
			return line
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for log line")
			return ""
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		ready := len(snapshots) == 1
		mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for snapshot")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	snapshot := snapshots[0]
	mu.Unlock()
	if strings.Join(snapshot.Lines, ",") != "l1,l2" {
		t.Fatalf("snapshot lines = %v, want [l1 l2] (partial excluded)", snapshot.Lines)
	}
	if snapshot.TotalBytes != int64(len("l1\nl2\npartial")) || snapshot.Path != logPath || snapshot.UpdatedAt == nil {
		t.Fatalf("snapshot metadata = %+v", snapshot)
	}

	// Completing the partial line emits it exactly once.
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(" done\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if got := nextLine(); got != "partial done" {
		t.Fatalf("completed partial line = %q", got)
	}

	// Rotation drains the old file before switching to the replacement.
	f, err = os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("old tail\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := os.Rename(logPath, logPath+".old"); err != nil {
		t.Fatalf("rotate log: %v", err)
	}
	if err := os.WriteFile(logPath, []byte("new1\n"), 0o644); err != nil {
		t.Fatalf("write rotated log: %v", err)
	}
	var gotLines []string
	for len(gotLines) < 2 {
		gotLines = append(gotLines, nextLine())
	}
	if strings.Join(gotLines, ",") != "old tail,new1" {
		t.Fatalf("rotation lines = %v, want [old tail new1]", gotLines)
	}

	// Truncate and rewrite larger than the previous offset; must restart at 0.
	if err := os.WriteFile(logPath, []byte("rewritten line 1\nrewritten line 2\nrewritten line 3\n"), 0o644); err != nil {
		t.Fatalf("rewrite log: %v", err)
	}
	for _, want := range []string{"rewritten line 1", "rewritten line 2", "rewritten line 3"} {
		if got := nextLine(); got != want {
			t.Fatalf("rewrite line = %q, want %q", got, want)
		}
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("FollowLogsWithSnapshot error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FollowLogsWithSnapshot did not stop after cancel")
	}
}

func TestLogsAndFollowLogs(t *testing.T) {
	proc := &fakeProcess{running: map[string]bool{"Cluster_1:Master": true}}
	svc, resolver, _, _ := setupRuntimeTest(t, proc)
	ctx := context.Background()
	logPath := resolver.ServerLogPath("Cluster_1", "Master")
	if err := os.WriteFile(logPath, []byte("l1\nl2\nl3\nl4\nl5\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	tail, err := svc.Logs(ctx, "Master", 3)
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if strings.Join(tail.Lines, ",") != "l3,l4,l5" {
		t.Fatalf("lines = %v", tail.Lines)
	}
	if tail.WorldUUID != "Master" || tail.Path != logPath || tail.TotalBytes != 15 || tail.UpdatedAt == nil {
		t.Fatalf("tail = %+v", tail)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatalf("remove log: %v", err)
	}
	if _, err := svc.Logs(ctx, "Master", 3); err == nil {
		t.Fatal("expected missing log error")
	} else if appErr, ok := apperrors.As(err); !ok || appErr.HTTPStatus != 404 {
		t.Fatalf("missing log error = %v", err)
	}

	if err := os.WriteFile(logPath, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatalf("write follow log: %v", err)
	}
	followCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	linesCh := make(chan string, 32)
	errCh := make(chan error, 1)
	go func() {
		errCh <- svc.FollowLogs(followCtx, "Master", 2, func(line string) error {
			select {
			case linesCh <- line:
				return nil
			case <-followCtx.Done():
				return followCtx.Err()
			}
		})
	}()
	nextLine := func() string {
		t.Helper()
		select {
		case line := <-linesCh:
			return line
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for log line")
			return ""
		}
	}
	if got := nextLine(); got != "a" {
		t.Fatalf("initial line 1 = %q", got)
	}
	if got := nextLine(); got != "b" {
		t.Fatalf("initial line 2 = %q", got)
	}

	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("append open: %v", err)
	}
	if _, err := f.WriteString("c\n"); err != nil {
		t.Fatalf("append c: %v", err)
	}
	_ = f.Close()
	if got := nextLine(); got != "c" {
		t.Fatalf("appended line = %q", got)
	}

	f, err = os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("append open 2: %v", err)
	}
	if _, err := f.WriteString("d"); err != nil {
		t.Fatalf("append d: %v", err)
	}
	_ = f.Close()
	select {
	case line := <-linesCh:
		t.Fatalf("unexpected partial line %q", line)
	case <-time.After(60 * time.Millisecond):
	}
	f, err = os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("append open 3: %v", err)
	}
	if _, err := f.WriteString("e\n"); err != nil {
		t.Fatalf("append e: %v", err)
	}
	_ = f.Close()
	if got := nextLine(); got != "de" {
		t.Fatalf("combined partial line = %q", got)
	}

	if err := os.WriteFile(logPath, []byte("x\n"), 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}
	if got := nextLine(); got != "x" {
		t.Fatalf("line after truncation = %q", got)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("FollowLogs error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FollowLogs did not stop after cancel")
	}
}
