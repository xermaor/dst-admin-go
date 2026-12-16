package api

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/dstConfig"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func retryTempDir(t *testing.T, pattern string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", pattern)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 10 {
			if err := os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	return dir
}

func prepareLiveCluster(t *testing.T, storageRoot, cluster string) string {
	t.Helper()
	dir := filepath.Join(storageRoot, "DoNotStarveTogether", cluster)
	master := filepath.Join(dir, "Master")
	if err := os.MkdirAll(master, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "level.json"), []byte(`{"levelList":[{"name":"Forest","file":"Master"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cluster.ini"), []byte("[NETWORK]\ncluster_name = "+cluster+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cluster_token.txt"), []byte("token-"+cluster), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"server_log.txt", "server_chat_log.txt"} {
		if err := fileUtils.WriterTXT(filepath.Join(master, name), ""); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"leveldataoverride.lua": "return {}",
		"modoverrides.lua":      "return {}",
	} {
		if err := os.WriteFile(filepath.Join(master, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return master
}

func TestAppLiveCollectorAndMonitorSwitchCluster(t *testing.T) {
	dataDir := retryTempDir(t, "dst-app-data-*")
	cfg := &config.Config{DataDir: dataDir, Db: "test.db", Port: "0"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	storageRoot := retryTempDir(t, "dst-app-switch-*")
	alphaMaster := prepareLiveCluster(t, storageRoot, "Cluster_Alpha")
	betaMaster := prepareLiveCluster(t, storageRoot, "Cluster_Beta")

	configSvc := dstConfig.NewDstConfig(cfg, db)
	if err := configSvc.SaveDstConfig("", dstConfig.DstConfig{
		Cluster:                 "Cluster_Alpha",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Force_install_dir:       t.TempDir(),
		Backup:                  t.TempDir(),
		Mod_download_path:       t.TempDir(),
		Bin:                     32,
	}); err != nil {
		t.Fatal(err)
	}

	app := NewApp(cfg, db)
	ctx, cancel := context.WithCancel(context.Background())
	app.Start(ctx)
	defer func() {
		app.Stop()
		cancel()
	}()

	if got := app.Monitor.Scope(); got != "Cluster_Alpha" {
		t.Fatalf("initial monitor scope = %q", got)
	}
	if got := app.Room.ClusterName(); got != "Cluster_Alpha" {
		t.Fatalf("initial room cluster = %q", got)
	}

	next, err := app.DstConfig.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	next.Cluster = "Cluster_Beta"
	if err := app.DstConfig.SaveDstConfig("", next); err != nil {
		t.Fatal(err)
	}

	if got := app.Monitor.Scope(); got != "Cluster_Beta" {
		t.Fatalf("switched monitor scope = %q", got)
	}
	if got := app.Room.ClusterName(); got != "Cluster_Beta" {
		t.Fatalf("switched room cluster = %q", got)
	}
	snap := app.Monitor.Snapshot(context.Background())
	if snap.ClusterName != "Cluster_Beta" {
		t.Fatalf("switched snapshot cluster = %q", snap.ClusterName)
	}

	if err := os.WriteFile(filepath.Join(betaMaster, "server_chat_log.txt"),
		[]byte("[2026-12-16 10:00:00]: [Say] (KU_beta) BetaPlayer: live-beta-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Old cluster log writes must not leak into the new monitor state.
	if err := os.WriteFile(filepath.Join(alphaMaster, "server_chat_log.txt"),
		[]byte("[2026-12-16 10:00:01]: [Say] (KU_alpha) AlphaPlayer: stale-alpha-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		snap = app.Monitor.Snapshot(context.Background())
		foundBeta := false
		foundAlpha := false
		for _, ev := range snap.Events {
			if ev.Name == "BetaPlayer" && ev.Detail == "live-beta-line" {
				foundBeta = true
			}
			if ev.Name == "AlphaPlayer" {
				foundAlpha = true
			}
		}
		if foundBeta {
			if foundAlpha {
				t.Fatalf("collector leaked old cluster event into new monitor: %+v", snap.Events)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for switched collector event; events=%+v", snap.Events)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
