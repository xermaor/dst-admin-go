package app

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

func newTestApp(t *testing.T) (*App, *gin.Engine) {
	t.Helper()
	cfg := &config.Config{
		DataDir:      t.TempDir(),
		Db:           "test.db",
		Port:         "8082",
		GitHubAccess: "auto",
	}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	a := New(cfg, db)
	if a.InitErr() != nil {
		t.Fatalf("InitErr: %v", a.InitErr())
	}
	engine := gin.New()
	a.Register(engine)
	return a, engine
}

func TestProbesAndVersion(t *testing.T) {
	a, engine := newTestApp(t)

	serve := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	if w := serve(http.MethodGet, "/healthz"); w.Code != http.StatusOK {
		t.Fatalf("healthz = %d", w.Code)
	}
	if w := serve(http.MethodGet, "/readyz"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz before Start = %d, want 503", w.Code)
	}
	a.Start(context.Background())
	defer a.Stop()
	if w := serve(http.MethodGet, "/readyz"); w.Code != http.StatusOK {
		t.Fatalf("readyz after Start = %d, want 200", w.Code)
	}

	w := serve(http.MethodGet, "/api/v2/system/version")
	if w.Code != http.StatusOK {
		t.Fatalf("version = %d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Code != 200 || env.Data["version"] == "" {
		t.Fatalf("unexpected version envelope: %s", w.Body.String())
	}
}

