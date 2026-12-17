package api

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/dstConfig"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppWiringAndLifecycle(t *testing.T) {
	cfg := &config.Config{DataDir: retryTempDir(t, "dst-app-wiring-*"), Db: "test.db", Port: "0"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	storageRoot := retryTempDir(t, "dst-app-wiring-storage-*")
	configSvc := dstConfig.NewDstConfig(cfg, db)
	if err := configSvc.SaveDstConfig("", dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Force_install_dir:       t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(storageRoot, "DoNotStarveTogether", "Cluster_1", "Master")
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"server_log.txt", "server_chat_log.txt"} {
		if err := fileUtils.WriterTXT(filepath.Join(base, name), ""); err != nil {
			t.Fatal(err)
		}
	}

	app := NewApp(cfg, db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.Start(ctx)
	defer app.Stop()

	routes := map[string]bool{}
	for _, route := range app.Engine.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"POST /api/fleet/agents", "GET /api/fleet/agents",
		"GET /api/operations/jobs", "GET /api/openapi.json",
		"GET /api/luajit/releases", "POST /mcp",
		"GET /api/mod/catalog", "POST /api/mod/catalog/:modId/install",
		"GET /api/container/status", "POST /api/dst/map/render",
		"GET /api/player/inventory", "GET /api/game/save/health",
		"GET /api/system/diagnostics",
	} {
		if !routes[want] {
			t.Errorf("missing route %s", want)
		}
	}

	serve := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		app.Engine.ServeHTTP(w, req)
		return w
	}
	if w := serve(http.MethodGet, "/hello"); w.Code != http.StatusOK {
		t.Fatalf("/hello = %d", w.Code)
	}
	if w := serve(http.MethodGet, "/api/version"); w.Code != http.StatusOK {
		t.Fatalf("/api/version = %d", w.Code)
	}
	if w := serve(http.MethodGet, "/api/fleet/agents"); w.Code != http.StatusUnauthorized {
		t.Fatalf("protected route status = %d, want 401", w.Code)
	}
}

func TestAppMigratesLegacyLaunchConfigAndWorldModes(t *testing.T) {
	dataDir := retryTempDir(t, "dst-app-legacy-*")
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
	storageRoot := retryTempDir(t, "dst-app-legacy-storage-*")
	clusterDir := filepath.Join(storageRoot, "DoNotStarveTogether", "Cluster_1")
	if err := os.MkdirAll(clusterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	levelJSON := filepath.Join(clusterDir, "level.json")
	if err := os.WriteFile(levelJSON, []byte(`{"levelList":[{"name":"Forest","file":"Master"},{"name":"Caves","file":"Caves","runtimeMode":"arena-gc"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		"steamcmd=" + filepath.Join(dataDir, "steamcmd"),
		"force_install_dir=" + filepath.Join(dataDir, "install"),
		"cluster=Cluster_1",
		"persistent_storage_root=" + storageRoot,
		"conf_dir=DoNotStarveTogether",
		"backup=" + filepath.Join(dataDir, "backup"),
		"mod_download_path=" + filepath.Join(dataDir, "mods"),
		"bin=200",
		"beta=0",
	}
	if err := os.WriteFile(filepath.Join(dataDir, dstConfig.DstConfigPath), []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	_ = NewApp(cfg, db)

	cfgSvc := dstConfig.NewDstConfig(cfg, db)
	gotCfg, err := cfgSvc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if gotCfg.LegacyConfig || gotCfg.Arch != dstConfig.Arch64 || !gotCfg.FlPatchEnabled || gotCfg.Bin != dstConfig.Bin64WithPatch {
		t.Fatalf("legacy config was not normalized: %+v", gotCfg)
	}
	raw, err := os.ReadFile(levelJSON)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"file":"Master","runVersion":0,"Version":0,"runtimeMode":"luajit"`) {
		t.Fatalf("Master runtime mode was not migrated: %s", text)
	}
	if !strings.Contains(text, `"runtimeMode":"arena-gc"`) {
		t.Fatalf("explicit world mode was lost: %s", text)
	}
}
