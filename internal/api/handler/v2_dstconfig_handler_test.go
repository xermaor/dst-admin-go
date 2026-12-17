package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appconfig "dst-admin-go/internal/config"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/service/dstConfig"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type v2DstConfigTestEnv struct {
	router *gin.Engine
	svc    dstConfig.Config
	db     *gorm.DB
	dir    string
}

func newV2DstConfigTestEnv(t *testing.T) *v2DstConfigTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir, err := os.MkdirTemp("", "v2-dstconfig-handler-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("db handle: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		_ = os.RemoveAll(dir)
	})
	if err := db.AutoMigrate(&model.AuditLog{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	seed := strings.Join([]string{
		"steamcmd=" + filepath.Join(dir, "steamcmd"),
		"force_install_dir=" + filepath.Join(dir, "install"),
		"donot_starve_server_directory=" + filepath.Join(dir, "server"),
		"ugc_directory=" + filepath.Join(dir, "ugc"),
		"conf_dir=DoNotStarveTogether",
		"persistent_storage_root=" + dir,
		"cluster=Cluster_1",
		"backup=" + filepath.Join(dir, "backup"),
		"mod_download_path=" + filepath.Join(dir, "mods"),
		"bin=32",
		"beta=0",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, dstConfig.DstConfigPath), []byte(seed), 0644); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	cfg := &appconfig.Config{DataDir: dir, Db: "test.db"}
	svc := dstConfig.NewOneDstConfig(cfg, db)
	auditSvc := audit.NewService(db)
	r := gin.New()
	NewV2DstConfigHandler(svc, auditSvc).RegisterProtected(r.Group("/api/v2"))
	return &v2DstConfigTestEnv{router: r, svc: svc, db: db, dir: dir}
}

func v2DstConfigRequest(t *testing.T, r *gin.Engine, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func v2DstConfigEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return env
}

func TestV2DstConfigHandlerGet(t *testing.T) {
	env := newV2DstConfigTestEnv(t)
	w := v2DstConfigRequest(t, env.router, http.MethodGet, "/api/v2/dst-config", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	body := v2DstConfigEnvelope(t, w)
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("data missing: %s", w.Body.String())
	}
	expected := map[string]any{
		"steamcmd":                   filepath.Join(env.dir, "steamcmd"),
		"forceInstallDir":            filepath.Join(env.dir, "install"),
		"doNotStarveServerDirectory": filepath.Join(env.dir, "server"),
		"cluster":                    "Cluster_1",
		"backup":                     filepath.Join(env.dir, "backup"),
		"modDownloadPath":            filepath.Join(env.dir, "mods"),
		"arch":                       float64(32),
		"flPatchEnabled":             false,
		"bin":                        float64(32),
		"beta":                       float64(0),
		"ugcDirectory":               filepath.Join(env.dir, "ugc"),
		"persistentStorageRoot":      env.dir,
		"confDir":                    "DoNotStarveTogether",
	}
	for key, want := range expected {
		if got := data[key]; got != want {
			t.Errorf("data[%q] = %v, want %v", key, got, want)
		}
	}
	if _, ok := data["containerMode"].(bool); !ok {
		t.Errorf("containerMode missing or not bool: %v", data["containerMode"])
	}
	if _, ok := data["flPatchSupported"].(bool); !ok {
		t.Errorf("flPatchSupported missing or not bool: %v", data["flPatchSupported"])
	}
	for _, legacy := range []string{"force_install_dir", "mod_download_path", "ugc_directory", "container_mode"} {
		if _, exists := data[legacy]; exists {
			t.Errorf("legacy snake_case key %q should not be present", legacy)
		}
	}
}

func TestV2DstConfigHandlerUpdateGuards(t *testing.T) {
	env := newV2DstConfigTestEnv(t)
	writeKey := map[string]string{"Idempotency-Key": "test-key"}

	t.Run("requires idempotency key", func(t *testing.T) {
		w := v2DstConfigRequest(t, env.router, http.MethodPut, "/api/v2/dst-config", `{"bin":64}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		body := v2DstConfigEnvelope(t, w)
		if body["errorCode"] != apperrors.ERR_INVALID_REQUEST {
			t.Fatalf("errorCode = %v", body["errorCode"])
		}
	})

	t.Run("rejects invalid json", func(t *testing.T) {
		w := v2DstConfigRequest(t, env.router, http.MethodPut, "/api/v2/dst-config", `{bad`, writeKey)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if body := v2DstConfigEnvelope(t, w); body["errorCode"] != apperrors.ERR_INVALID_REQUEST {
			t.Fatalf("errorCode = %v", body["errorCode"])
		}
	})

	t.Run("validation failures", func(t *testing.T) {
		cases := []struct {
			name string
			body string
		}{
			{"cluster traversal", `{"cluster":"../evil"}`},
			{"cluster slash", `{"cluster":"bad/cluster"}`},
			{"invalid bin", `{"bin":77}`},
			{"invalid arch", `{"arch":128}`},
			{"32-bit patch", `{"arch":32,"flPatchEnabled":true}`},
			{"invalid beta", `{"beta":2}`},
			{"newline in steamcmd", `{"steamcmd":"/opt/bad\npath"}`},
			{"carriage return in backup", `{"backup":"/opt/bad\rpath"}`},
			{"newline in modDownloadPath", `{"modDownloadPath":"/opt/bad\npath"}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				w := v2DstConfigRequest(t, env.router, http.MethodPut, "/api/v2/dst-config", tc.body, writeKey)
				if w.Code != http.StatusBadRequest {
					t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
				}
				if body := v2DstConfigEnvelope(t, w); body["errorCode"] != apperrors.ERR_INVALID_REQUEST {
					t.Fatalf("errorCode = %v", body["errorCode"])
				}
			})
		}
		cfg, err := env.svc.GetDstConfig("")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Cluster != "Cluster_1" || cfg.Arch != dstConfig.Arch32 || cfg.FlPatchEnabled || cfg.Bin != 32 || cfg.Beta != 0 {
			t.Fatalf("rejected updates must not persist: %+v", cfg)
		}
	})
}

func TestV2DstConfigHandlerPartialUpdate(t *testing.T) {
	env := newV2DstConfigTestEnv(t)
	before, err := env.svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}

	body := `{"cluster":"Cluster_2","arch":64,"flPatchEnabled":true,"beta":1,"ugcDirectory":"/opt/ugc2","containerMode":true,"flPatchSupported":true}`
	w := v2DstConfigRequest(t, env.router, http.MethodPut, "/api/v2/dst-config", body, map[string]string{"Idempotency-Key": "update-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	envl := v2DstConfigEnvelope(t, w)
	data, ok := envl["data"].(map[string]any)
	if !ok {
		t.Fatalf("data missing: %s", w.Body.String())
	}
	if data["cluster"] != "Cluster_2" || data["arch"] != float64(64) || data["flPatchEnabled"] != true ||
		data["bin"] != float64(164) || data["beta"] != float64(1) || data["ugcDirectory"] != "/opt/ugc2" {
		t.Fatalf("updated fields mismatch: %s", w.Body.String())
	}
	if data["steamcmd"] != before.Steamcmd || data["forceInstallDir"] != before.Force_install_dir {
		t.Fatalf("omitted fields changed: %s", w.Body.String())
	}
	if data["doNotStarveServerDirectory"] != before.DoNotStarveServerDirectory ||
		data["backup"] != before.Backup ||
		data["modDownloadPath"] != before.Mod_download_path ||
		data["persistentStorageRoot"] != before.Persistent_storage_root ||
		data["confDir"] != before.Conf_dir {
		t.Fatalf("omitted fields changed: %s", w.Body.String())
	}
	if data["containerMode"] != before.ContainerMode || data["flPatchSupported"] != before.FlPatchSupported {
		t.Fatalf("read-only fields changed: before=%v/%v after=%v/%v",
			before.ContainerMode, before.FlPatchSupported, data["containerMode"], data["flPatchSupported"])
	}

	after, err := env.svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if after.Cluster != "Cluster_2" || after.Arch != dstConfig.Arch64 || !after.FlPatchEnabled ||
		after.Bin != dstConfig.Bin64WithPatch || after.Beta != 1 || after.Ugc_directory != "/opt/ugc2" {
		t.Fatalf("persisted update mismatch: %+v", after)
	}
	if after.Steamcmd != before.Steamcmd || after.Backup != before.Backup {
		t.Fatalf("persisted omitted fields changed: %+v", after)
	}
	raw, err := os.ReadFile(filepath.Join(env.dir, dstConfig.DstConfigPath))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "container") || strings.Contains(string(raw), "container_mode") {
		t.Fatalf("read-only field persisted: %s", raw)
	}

	var rows []model.AuditLog
	if err := env.db.Where("action = ?", "dst_config.update").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	if rows[0].Result != "success" || rows[0].Detail != "" {
		t.Fatalf("unexpected audit row: %+v", rows[0])
	}
}

func TestV2DstConfigHandlerLegacyBinCompatibility(t *testing.T) {
	env := newV2DstConfigTestEnv(t)
	w := v2DstConfigRequest(t, env.router, http.MethodPut, "/api/v2/dst-config", `{"bin":100}`, map[string]string{"Idempotency-Key": "legacy-bin"})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	data, _ := v2DstConfigEnvelope(t, w)["data"].(map[string]any)
	if data["arch"] != float64(64) || data["flPatchEnabled"] != false || data["bin"] != float64(64) {
		t.Fatalf("legacy bin mapping mismatch: %s", w.Body.String())
	}
	cfg, err := env.svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Arch != dstConfig.Arch64 || cfg.FlPatchEnabled || cfg.Bin != 64 {
		t.Fatalf("persisted legacy mapping mismatch: %+v", cfg)
	}
}
