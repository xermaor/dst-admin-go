package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/dstMap"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/worker"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type v2MapStubDstConfig struct {
	cfg dstConfig.DstConfig
}

func (s v2MapStubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s v2MapStubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

func v2MapWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newV2MapTestEnv(t *testing.T) (*gin.Engine, *jobs.Service, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	dstCfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: filepath.Join(root, "storage"),
		Conf_dir:                "DoNotStarveTogether",
	}
	stub := v2MapStubDstConfig{cfg: dstCfg}
	resolver, err := archive.NewPathResolver(nil, stub)
	if err != nil {
		t.Fatal(err)
	}
	clusterDir := resolver.ClusterPath("Cluster_1")
	v2MapWriteFile(t, filepath.Join(clusterDir, "level.json"), `{"levelList":[{"name":"Forest","file":"Master"},{"name":"Caves","file":"Caves"}]}`)
	for _, world := range []string{"Master", "Caves"} {
		v2MapWriteFile(t, filepath.Join(clusterDir, world, "server.ini"), "[SHARD]\nname = "+world+"\n")
		v2MapWriteFile(t, filepath.Join(clusterDir, world, "leveldataoverride.lua"), "return {}")
		v2MapWriteFile(t, filepath.Join(clusterDir, world, "modoverrides.lua"), "return {}")
	}
	tiles := base64.StdEncoding.EncodeToString([]byte{0, 7, 0, 31, 0, 6, 0, 39})
	v2MapWriteFile(t, filepath.Join(clusterDir, "Master", "save", "session", "0123456789ABCDEF", "0000000001"),
		fmt.Sprintf(`height=2,width=2,tiles="%s"`, tiles))

	db, err := gorm.Open(sqlite.Open(filepath.Join(root, "test.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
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

	levelSvc := level.NewLevelService(nil, stub, resolver, levelConfig.NewLevelConfigUtils(resolver))
	jobsSvc := jobs.NewService(db, nil)
	runner := worker.NewRunner(jobsSvc, 1)
	runner.Start(context.Background())
	t.Cleanup(runner.Stop)
	svc := dstMap.NewService(resolver, stub, levelSvc, dstMap.NewDSTMapGenerator(), jobsSvc, runner, audit.NewService(db))

	r := gin.New()
	NewV2MapHandler(svc).RegisterProtected(r.Group("/api/v2"))
	return r, jobsSvc, clusterDir
}

func v2MapRequest(t *testing.T, r *gin.Engine, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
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

func v2MapEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return env
}

func v2MapWaitJob(t *testing.T, jobsSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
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
	t.Fatalf("job %d did not finish in time", id)
	return nil
}

func TestV2MapHandlerStatusRenderAndImage(t *testing.T) {
	r, jobsSvc, _ := newV2MapTestEnv(t)

	t.Run("status before render", func(t *testing.T) {
		w := v2MapRequest(t, r, http.MethodGet, "/api/v2/worlds/Master/map", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		data, _ := v2MapEnvelope(t, w)["data"].(map[string]any)
		if data["worldUuid"] != "Master" || data["worldName"] != "Forest" {
			t.Fatalf("unexpected identity: %s", w.Body.String())
		}
		if data["saveAvailable"] != true || data["imageAvailable"] != false || data["stale"] != false {
			t.Fatalf("unexpected availability: %s", w.Body.String())
		}
		if data["width"] != float64(2) || data["height"] != float64(2) {
			t.Fatalf("unexpected dimensions: %s", w.Body.String())
		}
	})

	t.Run("image missing before render", func(t *testing.T) {
		w := v2MapRequest(t, r, http.MethodGet, "/api/v2/worlds/Master/map/image", "", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if env := v2MapEnvelope(t, w); env["errorCode"] != apperrors.ERR_NOT_FOUND {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("render requires idempotency key", func(t *testing.T) {
		w := v2MapRequest(t, r, http.MethodPost, "/api/v2/worlds/Master/map/render", `{}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if env := v2MapEnvelope(t, w); env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("render then image", func(t *testing.T) {
		w := v2MapRequest(t, r, http.MethodPost, "/api/v2/worlds/Master/map/render", `{}`,
			map[string]string{"Idempotency-Key": "map-render-1"})
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		data, _ := v2MapEnvelope(t, w)["data"].(map[string]any)
		jobID, ok := data["jobId"].(float64)
		if !ok || jobID <= 0 {
			t.Fatalf("missing jobId: %s", w.Body.String())
		}
		job := v2MapWaitJob(t, jobsSvc, uint(jobID))
		if job.Status != jobs.StatusSucceeded {
			t.Fatalf("job status = %s error=%s", job.Status, job.Error)
		}

		w = v2MapRequest(t, r, http.MethodGet, "/api/v2/worlds/Master/map/image", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("image status = %d body=%s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
			t.Fatalf("content-type = %q", ct)
		}
		if !bytes.HasPrefix(w.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
			t.Fatalf("image body is not PNG: %q", w.Body.Bytes()[:min(len(w.Body.Bytes()), 16)])
		}

		w = v2MapRequest(t, r, http.MethodGet, "/api/v2/worlds/Master/map", "", nil)
		data, _ = v2MapEnvelope(t, w)["data"].(map[string]any)
		if data["imageAvailable"] != true || data["stale"] != false || data["imageVersion"] == "" {
			t.Fatalf("unexpected post-render status: %s", w.Body.String())
		}
	})

	t.Run("missing save and unknown world", func(t *testing.T) {
		w := v2MapRequest(t, r, http.MethodGet, "/api/v2/worlds/Caves/map", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		data, _ := v2MapEnvelope(t, w)["data"].(map[string]any)
		if data["saveAvailable"] != false {
			t.Fatalf("expected no save: %s", w.Body.String())
		}
		w = v2MapRequest(t, r, http.MethodPost, "/api/v2/worlds/Caves/map/render", `{}`,
			map[string]string{"Idempotency-Key": "map-render-missing"})
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		if env := v2MapEnvelope(t, w); env["errorCode"] != apperrors.ERR_INVALID_PARAMS {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
		w = v2MapRequest(t, r, http.MethodGet, "/api/v2/worlds/Unknown/map", "", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
	})
}
