package room

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	platformconfig "dst-admin-go/internal/platform/config"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/worker"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type roomSwitchConfig struct {
	mu  sync.RWMutex
	cfg dstConfig.DstConfig
}

func (s *roomSwitchConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, nil
}

func (s *roomSwitchConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

func (s *roomSwitchConfig) setCluster(name string) {
	s.mu.Lock()
	s.cfg.Cluster = name
	s.mu.Unlock()
}

func prepareClusterDir(t *testing.T, resolver *archive.PathResolver, cluster, roomName string) {
	t.Helper()
	dir := resolver.ClusterPath(cluster)
	master := filepath.Join(dir, "Master")
	if err := os.MkdirAll(master, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "level.json"), []byte(`{"levelList":[{"name":"Forest","file":"Master"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	ini := "[GAMEPLAY]\ngame_mode = survival\nmax_players = 8\n[NETWORK]\ncluster_name = " + roomName + "\n"
	if err := os.WriteFile(filepath.Join(dir, "cluster.ini"), []byte(ini), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cluster_token.txt"), []byte("token-"+cluster), 0644); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"leveldataoverride.lua": "return {}",
		"modoverrides.lua":      "return {}",
	} {
		if err := os.WriteFile(filepath.Join(master, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRoomFollowsClusterSwitchAndKeepsJobTarget(t *testing.T) {
	base, err := os.MkdirTemp("", "dst-room-switch-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 10 {
			if err := os.RemoveAll(base); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	dstCfg := &roomSwitchConfig{cfg: dstConfig.DstConfig{
		Cluster:                 "Cluster_Alpha",
		Persistent_storage_root: base,
		Conf_dir:                "DoNotStarveTogether",
		Force_install_dir:       filepath.Join(base, "dst"),
		Backup:                  filepath.Join(base, "backup"),
		Mod_download_path:       filepath.Join(base, "mods"),
	}}
	cfg := &platformconfig.Config{DataDir: dataDir}
	resolver, err := archive.NewPathResolver(cfg, dstCfg)
	if err != nil {
		t.Fatal(err)
	}
	prepareClusterDir(t, resolver, "Cluster_Alpha", "Alpha Room")
	prepareClusterDir(t, resolver, "Cluster_Beta", "Beta Room")

	levelCfgUtils := levelConfig.NewLevelConfigUtils(resolver)
	gameCfg := gameConfig.NewGameConfig(resolver, levelCfgUtils)
	proc := newFakeProcess()
	levelSvc := level.NewLevelService(proc, dstCfg, resolver, levelCfgUtils)
	saveHealthSvc := savehealth.NewService(resolver, dstCfg)

	db, err := gorm.Open(sqlite.Open(filepath.Join(base, "room-switch.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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
	svc := NewService(cfg, dstCfg, gameCfg, resolver, proc, levelSvc, saveHealthSvc, auditSvc, jobSvc, runner)

	ctx := context.Background()
	if got := svc.ClusterName(); got != "Cluster_Alpha" {
		t.Fatalf("initial cluster = %q", got)
	}
	overview, err := svc.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if overview.ClusterName != "Cluster_Alpha" || overview.TotalWorlds != 1 || overview.Worlds[0].Uuid != "Master" {
		t.Fatalf("initial overview = %+v", overview)
	}
	configDTO, _, err := svc.GetConfig(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if configDTO.ClusterName != "Alpha Room" {
		t.Fatalf("initial room config = %+v", configDTO)
	}

	job, err := svc.Action(ctx, "start", "alice", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	if job.ClusterName != "Cluster_Alpha" {
		t.Fatalf("initial job cluster = %q", job.ClusterName)
	}
	waitRoomJobStatus(t, jobSvc, job.ID, jobs.StatusSucceeded)
	proc.mu.Lock()
	alphaStarted := proc.running["Cluster_Alpha/Master"]
	proc.mu.Unlock()
	if !alphaStarted {
		t.Fatal("alpha Master should be running after start")
	}

	dstCfg.setCluster("Cluster_Beta")
	if got := svc.ClusterName(); got != "Cluster_Beta" {
		t.Fatalf("switched cluster = %q", got)
	}
	overview, err = svc.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if overview.ClusterName != "Cluster_Beta" || overview.TotalWorlds != 1 {
		t.Fatalf("switched overview = %+v", overview)
	}
	configDTO, _, err = svc.GetConfig(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if configDTO.ClusterName != "Beta Room" {
		t.Fatalf("switched room config = %+v", configDTO)
	}

	betaJob, err := svc.Action(ctx, "start", "alice", "req-2")
	if err != nil {
		t.Fatal(err)
	}
	if betaJob.ClusterName != "Cluster_Beta" {
		t.Fatalf("beta job cluster = %q", betaJob.ClusterName)
	}
	waitRoomJobStatus(t, jobSvc, betaJob.ID, jobs.StatusSucceeded)
	proc.mu.Lock()
	betaStarted := proc.running["Cluster_Beta/Master"]
	proc.mu.Unlock()
	if !betaStarted {
		t.Fatal("beta Master should be running after start")
	}

	// A job must always act on the cluster captured when it was created, even
	// if settings switch before the task runs.
	proc.mu.Lock()
	proc.running["Cluster_Alpha/Master"] = true
	proc.running["Cluster_Beta/Master"] = true
	proc.mu.Unlock()
	if _, err := svc.runRoomAction(ctx, 0, "Cluster_Alpha", "stop"); err != nil {
		t.Fatal(err)
	}
	proc.mu.Lock()
	alphaRunning := proc.running["Cluster_Alpha/Master"]
	betaRunning := proc.running["Cluster_Beta/Master"]
	proc.mu.Unlock()
	if alphaRunning {
		t.Fatal("alpha task should stop alpha world")
	}
	if !betaRunning {
		t.Fatal("alpha task must not touch beta world")
	}
}

func waitRoomJobStatus(t *testing.T, svc *jobs.Service, id uint, want string) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, err := svc.Get(context.Background(), id)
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
	t.Fatalf("timeout waiting for job %d status %s", id, want)
	return nil
}
