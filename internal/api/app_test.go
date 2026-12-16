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
