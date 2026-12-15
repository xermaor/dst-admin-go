package agent

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAgentAuthHealthAndStatus(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{DataDir: dataDir, Db: "test.db", AgentToken: "agent-secret"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	storageRoot := t.TempDir()
	configSvc := dstConfig.NewDstConfig(cfg, db)
	if err := configSvc.SaveDstConfig("", dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: storageRoot,
		Conf_dir:                "DoNotStarveTogether",
		Force_install_dir:       t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(cfg, db)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()
	srv.Engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("health status = %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/agent/status", nil)
	w = httptest.NewRecorder()
	srv.Engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/agent/status", nil)
	req.Header.Set("X-Agent-Token", "agent-secret")
	w = httptest.NewRecorder()
	srv.Engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status code = %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			ClusterName string        `json:"clusterName"`
			Levels      []interface{} `json:"levels"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != 200 || resp.Data.ClusterName != "Cluster_1" || len(resp.Data.Levels) == 0 {
		t.Fatalf("unexpected status response: %+v", resp)
	}
}
