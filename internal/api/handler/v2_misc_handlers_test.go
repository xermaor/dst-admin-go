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
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/autoCheck"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/mod"
	"dst-admin-go/internal/service/moddownload"
	"dst-admin-go/internal/service/savehealth"
	"dst-admin-go/internal/service/schedule"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type v2MiscStubDstConfig struct {
	cfg dstConfig.DstConfig
}

func (s v2MiscStubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return s.cfg, nil
}

func (s v2MiscStubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

func v2MiscSetup(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir, err := os.MkdirTemp("", "v2-misc-handler-test-*")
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
	if err := db.AutoMigrate(
		&model.OperationJob{},
		&model.IdempotencyRecord{},
		&model.AuditLog{},
		&model.ModInfo{},
		&model.BackupSnapshot{},
		&model.JobTask{},
		&model.AutoCheck{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	backupDir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		t.Fatalf("backup dir: %v", err)
	}
	installDir := filepath.Join(dir, "install")
	if err := os.MkdirAll(filepath.Join(installDir, "bin64", "fl_server_patch"), 0755); err != nil {
		t.Fatalf("install dir: %v", err)
	}
	dstCfg := v2MiscStubDstConfig{cfg: dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Backup:                  backupDir,
		Mod_download_path:       filepath.Join(dir, "mods"),
		Force_install_dir:       installDir,
		Persistent_storage_root: dir,
		Conf_dir:                "DoNotStarveTogether",
	}}
	resolver, err := archive.NewPathResolver(&appconfig.Config{DataDir: dir}, dstCfg)
	if err != nil {
		t.Fatalf("resolver: %v", err)
	}
	modSvc := mod.NewModService(db, dstCfg, resolver)
	modDownloadSvc := moddownload.NewService(dstCfg, dir)
	backupSvc := backup.NewBackupService(db, resolver, dstCfg, nil)
	saveHealthSvc := savehealth.NewService(resolver, dstCfg)
	scheduleSvc := schedule.NewScheduleService(db, nil, backupSvc, nil, dstCfg, nil)
	autoCheckSvc := autoCheck.NewService(db, nil)
	patchSvc := flpatch.NewService(dstCfg)
	jobsSvc := jobs.NewService(db, nil)
	auditSvc := audit.NewService(db)

	r := gin.New()
	g := r.Group("/api/v2")
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				t.Fatalf("route registration panicked: %v", rec)
			}
		}()
		NewV2ModsHandler(modSvc, modDownloadSvc, dstCfg).RegisterProtected(g)
		NewV2BackupHandler(backupSvc, saveHealthSvc, dstCfg, auditSvc).RegisterProtected(g)
		NewV2AutomationHandler(scheduleSvc, autoCheckSvc, patchSvc, jobsSvc, dstCfg, auditSvc).RegisterProtected(g)
	}()
	return r, db
}

func v2MiscRequest(t *testing.T, r *gin.Engine, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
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

func v2MiscEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return env
}

func TestV2ModsHandlerRoutesAndValidation(t *testing.T) {
	r, _ := v2MiscSetup(t)
	writeKey := map[string]string{"Idempotency-Key": "test-key"}

	t.Run("list subscribed mods paginated envelope", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/mods", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		if _, ok := data["items"].([]any); !ok {
			t.Fatalf("items missing: %s", w.Body.String())
		}
		if _, ok := data["total"]; !ok {
			t.Fatalf("total missing: %s", w.Body.String())
		}
	})

	t.Run("invalid pagination", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/mods?page=abc", "", nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if env := v2MiscEnvelope(t, w); env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("catalog returns entries", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/mods/catalog", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		entries, _ := data["entries"].([]any)
		if len(entries) == 0 {
			t.Fatalf("expected builtin catalog entries: %s", w.Body.String())
		}
	})

	t.Run("unknown mod detail is 404", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/mods/999999/detail", "", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if env := v2MiscEnvelope(t, w); env["errorCode"] != apperrors.ERR_NOT_FOUND {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("state changing endpoints require idempotency key", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodPost, "/api/v2/mods/catalog/123/install", ""},
			{http.MethodPost, "/api/v2/mods/123/install", ""},
			{http.MethodPost, "/api/v2/mods/repair-download", ""},
			{http.MethodPost, "/api/v2/mods/modinfo", `{"modId":"123"}`},
			{http.MethodPut, "/api/v2/mods/123", ""},
			{http.MethodDelete, "/api/v2/mods/123", ""},
		}
		for _, tc := range cases {
			w := v2MiscRequest(t, r, tc.method, tc.path, tc.body, nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s %s status = %d body=%s", tc.method, tc.path, w.Code, w.Body.String())
			}
			if env := v2MiscEnvelope(t, w); env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
				t.Fatalf("%s %s errorCode = %v", tc.method, tc.path, env["errorCode"])
			}
		}
	})

	t.Run("save mod info with idempotency key", func(t *testing.T) {
		body := `{"modId":"12345","name":"Test Mod","modConfig":{"enabled":true},"update":true}`
		w := v2MiscRequest(t, r, http.MethodPost, "/api/v2/mods/modinfo", body, writeKey)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		if data["modId"] != "12345" || data["update"] != true {
			t.Fatalf("unexpected data: %s", w.Body.String())
		}
		if _, ok := data["modConfig"].(map[string]any); !ok {
			t.Fatalf("modConfig should be an object: %s", w.Body.String())
		}
	})
}

func TestV2BackupAndSaveHealthHandler(t *testing.T) {
	r, db := v2MiscSetup(t)

	t.Run("list backups paginated", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/backups", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		if _, ok := data["items"].([]any); !ok {
			t.Fatalf("items missing: %s", w.Body.String())
		}
	})

	t.Run("create requires idempotency key", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodPost, "/api/v2/backups", `{}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if env := v2MiscEnvelope(t, w); env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("restore requires key and confirmation", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodPost, "/api/v2/backups/restore", `{"backupName":"x.zip","confirm":true}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("missing key status = %d body=%s", w.Code, w.Body.String())
		}
		w = v2MiscRequest(t, r, http.MethodPost, "/api/v2/backups/restore", `{"backupName":"x.zip"}`, map[string]string{"Idempotency-Key": "restore-1"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("missing confirm status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_CONFIRM_REQUIRED {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("delete rejects invalid backup name", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodDelete, "/api/v2/backups", `{"fileNames":["../evil.zip"]}`, map[string]string{"Idempotency-Key": "del-1"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("rename missing backup writes audit record", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodPut, "/api/v2/backups/rename", `{"fileName":"missing.zip","newName":"new.zip"}`, map[string]string{"Idempotency-Key": "rename-1"})
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		var count int64
		if err := db.Model(&model.AuditLog{}).Where("action = ?", "backup.rename").Count(&count).Error; err != nil {
			t.Fatalf("count audit: %v", err)
		}
		if count == 0 {
			t.Fatal("expected audit record for failed rename")
		}
	})

	t.Run("snapshot setting round trip", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/backups/snapshot/setting", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("get status = %d body=%s", w.Code, w.Body.String())
		}
		body := `{"name":"snap","enable":1,"interval":30,"maxSnapshots":5,"isCSave":1}`
		w = v2MiscRequest(t, r, http.MethodPut, "/api/v2/backups/snapshot/setting", body, map[string]string{"Idempotency-Key": "snap-1"})
		if w.Code != http.StatusOK {
			t.Fatalf("put status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		if data["interval"] != float64(30) || data["maxSnapshots"] != float64(5) {
			t.Fatalf("unexpected snapshot data: %s", w.Body.String())
		}
	})

	t.Run("save health envelope", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/save-health", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		if data["status"] != "unhealthy" || data["healthy"] != false {
			t.Fatalf("unexpected save health: %s", w.Body.String())
		}
		if _, ok := data["issues"].([]any); !ok {
			t.Fatalf("issues should be an array: %s", w.Body.String())
		}
	})
}

func TestV2AutomationHandlerRoutesAndValidation(t *testing.T) {
	r, _ := v2MiscSetup(t)

	t.Run("tasks list instruct and time", func(t *testing.T) {
		for _, path := range []string{"/api/v2/tasks", "/api/v2/tasks/instruct", "/api/v2/tasks/time"} {
			w := v2MiscRequest(t, r, http.MethodGet, path, "", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d body=%s", path, w.Code, w.Body.String())
			}
			env := v2MiscEnvelope(t, w)
			if env["code"] != float64(200) {
				t.Fatalf("GET %s envelope = %v", path, env)
			}
		}
	})

	t.Run("write endpoints require idempotency key", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodPost, "/api/v2/tasks", `{}`},
			{http.MethodDelete, "/api/v2/tasks?jobId=1", ""},
			{http.MethodPost, "/api/v2/auto-check", `{}`},
			{http.MethodDelete, "/api/v2/auto-check?uuid=Master", ""},
			{http.MethodPut, "/api/v2/fl-patch/enabled", `{"enabled":true}`},
			{http.MethodPut, "/api/v2/fl-patch/config", `{"config":""}`},
			{http.MethodPost, "/api/v2/fl-patch/install", ""},
		}
		for _, tc := range cases {
			w := v2MiscRequest(t, r, tc.method, tc.path, tc.body, nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("%s %s status = %d body=%s", tc.method, tc.path, w.Code, w.Body.String())
			}
			if env := v2MiscEnvelope(t, w); env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
				t.Fatalf("%s %s errorCode = %v", tc.method, tc.path, env["errorCode"])
			}
		}
	})

	t.Run("create task rejects bad cron and bad json", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodPost, "/api/v2/tasks", `{"cron":"not a cron","uuid":"Master","category":"backup"}`, map[string]string{"Idempotency-Key": "task-1"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad cron status = %d body=%s", w.Code, w.Body.String())
		}
		w = v2MiscRequest(t, r, http.MethodPost, "/api/v2/tasks", `{`, map[string]string{"Idempotency-Key": "task-2"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad json status = %d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("auto check requires checkType", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/auto-check", "", nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := v2MiscEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("fl patch status envelope", func(t *testing.T) {
		w := v2MiscRequest(t, r, http.MethodGet, "/api/v2/fl-patch", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q", got)
		}
		env := v2MiscEnvelope(t, w)
		data, _ := env["data"].(map[string]any)
		if _, ok := data["supported"]; !ok {
			t.Fatalf("supported missing: %s", w.Body.String())
		}
	})
}
