package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/playerops"
	"dst-admin-go/internal/service/playerstate"
	"dst-admin-go/internal/service/runtime"
	"dst-admin-go/internal/worker"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type opsStubDstConfig struct{}

func (opsStubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return dstConfig.DstConfig{Cluster: "Cluster_1"}, nil
}
func (opsStubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

type opsFakeState struct {
	before map[string]playerstate.PlayerSnapshot
	after  map[string]playerstate.PlayerSnapshot
}

func (f *opsFakeState) GetPlayer(ctx context.Context, kuID, world string) (playerstate.PlayerDetail, error) {
	snap, ok := f.before[kuID]
	if !ok || (world != "" && !strings.EqualFold(world, snap.WorldUUID)) {
		return playerstate.PlayerDetail{Online: false, Identity: playerstate.Identity{KuID: kuID, Roles: []string{}}}, nil
	}
	copied := snap
	return playerstate.PlayerDetail{
		Online:   true,
		Snapshot: &copied,
		Identity: playerstate.Identity{KuID: kuID, Name: snap.Name, Roles: []string{}},
	}, nil
}

func (f *opsFakeState) SnapshotWorld(ctx context.Context, world string) (playerstate.WorldSnapshot, error) {
	players := make([]playerstate.PlayerSnapshot, 0, len(f.after))
	for _, snap := range f.after {
		if snap.WorldUUID == "" || strings.EqualFold(snap.WorldUUID, world) {
			players = append(players, snap)
		}
	}
	return playerstate.WorldSnapshot{WorldUUID: world, RequestedAt: time.Now().UTC(), Players: players}, nil
}

type opsFakeConsole struct {
	mu    sync.Mutex
	calls []string
}

func (f *opsFakeConsole) Console(ctx context.Context, uuid, command, actor, requestID string) (runtime.ConsoleResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, command)
	f.mu.Unlock()
	return runtime.ConsoleResult{WorldUUID: uuid, Command: command, Success: true, Message: "success", RecordedAt: time.Now().UTC()}, nil
}

func opsSnapshot(kuID string, ratio float64) playerstate.PlayerSnapshot {
	return playerstate.PlayerSnapshot{
		KuID:        kuID,
		Name:        "Name-" + kuID,
		Prefab:      "wilson",
		WorldUUID:   "Master",
		Health:      playerstate.Vital{Current: new(150 * ratio), Max: new(float64(150)), Percent: new(ratio * 100)},
		Hunger:      playerstate.Vital{Current: new(float64(150)), Max: new(float64(150)), Percent: new(float64(100))},
		Sanity:      playerstate.Vital{Current: new(float64(200)), Max: new(float64(200)), Percent: new(float64(100))},
		Temperature: new(float64(25)),
		Roles:       []string{},
	}
}

func newPlayerOpsHandlerEnv(t *testing.T) (*gin.Engine, *playerops.Service, *opsFakeConsole) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir, err := os.MkdirTemp("", "playerops-handler-test-*")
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
	if err := db.AutoMigrate(&model.OperationJob{}, &model.IdempotencyRecord{}, &model.PlayerOperation{}, &model.AuditLog{}); err != nil {
		_ = sqlDB.Close()
		_ = os.RemoveAll(dir)
		t.Fatalf("migrate: %v", err)
	}
	jobSvc := jobs.NewService(db, nil)
	runner := worker.NewRunner(jobSvc, 2)
	runnerCtx, cancel := context.WithCancel(context.Background())
	runner.Start(runnerCtx)
	t.Cleanup(func() {
		cancel()
		runner.Stop()
		_ = sqlDB.Close()
		_ = os.RemoveAll(dir)
	})

	before1 := opsSnapshot("KU_1", 1)
	before2 := opsSnapshot("KU_2", 1)
	state := &opsFakeState{
		before: map[string]playerstate.PlayerSnapshot{"KU_1": before1, "KU_2": before2},
		after:  map[string]playerstate.PlayerSnapshot{"KU_1": opsSnapshot("KU_1", 0.5), "KU_2": opsSnapshot("KU_2", 0.5)},
	}
	console := &opsFakeConsole{}
	svc := playerops.NewService(&config.Config{DataDir: dir}, db, opsStubDstConfig{}, state, console, nil, jobSvc, runner, audit.NewService(db))
	r := gin.New()
	NewV2PlayerOpsHandler(svc).RegisterProtected(r.Group("/api/v2"))
	return r, svc, console
}

func playerOpsEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return env
}

func postOperation(t *testing.T, r *gin.Engine, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/players/operations", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestV2PlayerOpsRoutesCoexistWithKuIdParam(t *testing.T) {
	svc := playerops.NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil)
	build := func(opsFirst bool) *gin.Engine {
		r := gin.New()
		g := r.Group("/api/v2")
		registerOps := func() { NewV2PlayerOpsHandler(svc).RegisterProtected(g) }
		registerParam := func() {
			g.GET("/players/:kuId", func(c *gin.Context) {
				c.JSON(http.StatusOK, gin.H{"param": c.Param("kuId")})
			})
		}
		if opsFirst {
			registerOps()
			registerParam()
		} else {
			registerParam()
			registerOps()
		}
		return r
	}
	for _, order := range []struct {
		name     string
		opsFirst bool
	}{{"ops-first", true}, {"param-first", false}} {
		t.Run(order.name, func(t *testing.T) {
			var r *gin.Engine
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						t.Fatalf("gin route registration panicked: %v", rec)
					}
				}()
				r = build(order.opsFirst)
			}()
			if r == nil {
				return
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v2/players/actions", nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("actions status = %d body=%s", w.Code, w.Body.String())
			}
			env := playerOpsEnvelope(t, w)
			data, _ := env["data"].(map[string]any)
			if items, ok := data["items"].([]any); !ok || len(items) == 0 {
				t.Fatalf("actions route did not hit playerops handler: %s", w.Body.String())
			}

			req = httptest.NewRequest(http.MethodGet, "/api/v2/players/KU_abc", nil)
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("param route status = %d body=%s", w.Code, w.Body.String())
			}
			env = playerOpsEnvelope(t, w)
			if env["param"] != "KU_abc" {
				t.Fatalf("param route intercepted actions? body=%s", w.Body.String())
			}
		})
	}
}

func TestV2PlayerOpsHandlerActionsAndValidation(t *testing.T) {
	r, _, _ := newPlayerOpsHandlerEnv(t)

	t.Run("actions catalog", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/players/actions", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := playerOpsEnvelope(t, w)
		if env["code"] != float64(200) {
			t.Fatalf("code = %v", env["code"])
		}
		data := env["data"].(map[string]any)
		items := data["items"].([]any)
		found := false
		for _, raw := range items {
			item := raw.(map[string]any)
			if item["id"] == "set_health" {
				found = true
				if item["enabled"] != true || item["group"] != "vitals" {
					t.Fatalf("set_health metadata = %+v", item)
				}
			}
			if item["id"] == "set_moisture" && item["enabled"] != false {
				t.Fatalf("set_moisture should be disabled: %+v", item)
			}
		}
		if !found {
			t.Fatal("set_health missing from catalog response")
		}
	})

	t.Run("missing idempotency key", func(t *testing.T) {
		w := postOperation(t, r, "", `{"playerIds":["KU_1"],"action":"set_health","params":{"value":0.5},"confirm":true}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := playerOpsEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_INVALID_REQUEST || env["msg"] != "Idempotency-Key required" {
			t.Fatalf("envelope = %v", env)
		}
	})

	t.Run("bad json", func(t *testing.T) {
		w := postOperation(t, r, "bad-json-key", `{bad`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := playerOpsEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_INVALID_REQUEST || env["msg"] != "invalid request body" {
			t.Fatalf("envelope = %v", env)
		}
	})

	t.Run("unknown action", func(t *testing.T) {
		w := postOperation(t, r, "unknown-key", `{"playerIds":["KU_1"],"action":"nope","confirm":true}`)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := playerOpsEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_INVALID_ACTION {
			t.Fatalf("envelope = %v", env)
		}
	})

	t.Run("sync success and history", func(t *testing.T) {
		body := `{"worldUuid":"Master","playerIds":["KU_1"],"action":"set_health","params":{"value":0.5},"confirm":true}`
		w := postOperation(t, r, "handler-sync-1", body)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := playerOpsEnvelope(t, w)
		if env["code"] != float64(200) || env["msg"] != "success" {
			t.Fatalf("envelope = %v", env)
		}
		data := env["data"].(map[string]any)
		if data["jobId"] != nil {
			t.Fatalf("sync jobId = %v", data["jobId"])
		}
		results := data["results"].([]any)
		if len(results) != 1 {
			t.Fatalf("results = %+v", results)
		}
		res := results[0].(map[string]any)
		if res["status"] != "confirmed" || res["ok"] != true || res["kuId"] != "KU_1" {
			t.Fatalf("result = %+v", res)
		}
		if res["before"] == nil || res["after"] == nil {
			t.Fatalf("before/after missing: %+v", res)
		}

		// Replay returns the cached result without re-executing.
		w = postOperation(t, r, "handler-sync-1", body)
		if w.Code != http.StatusOK {
			t.Fatalf("replay status = %d body=%s", w.Code, w.Body.String())
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v2/players/operations?page=1&pageSize=10&action=set_health", nil)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("history status = %d body=%s", w.Code, w.Body.String())
		}
		env = playerOpsEnvelope(t, w)
		data = env["data"].(map[string]any)
		if data["total"] != float64(1) || data["page"] != float64(1) || data["pageSize"] != float64(10) || data["totalPages"] != float64(1) {
			t.Fatalf("history page = %+v", data)
		}
		items := data["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("history items = %+v", items)
		}
		item := items[0].(map[string]any)
		if item["action"] != "set_health" || item["kuId"] != "KU_1" || item["status"] != "confirmed" || item["operator"] != "system" {
			t.Fatalf("history item = %+v", item)
		}
	})

	t.Run("async batch accepted", func(t *testing.T) {
		body := `{"worldUuid":"Master","playerIds":["KU_1","KU_2"],"action":"set_health","params":{"value":0.5},"confirm":true}`
		w := postOperation(t, r, "handler-batch-1", body)
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		env := playerOpsEnvelope(t, w)
		if env["code"] != float64(202) || env["msg"] != "accepted" {
			t.Fatalf("envelope = %v", env)
		}
		data := env["data"].(map[string]any)
		jobID, ok := data["jobId"].(float64)
		if !ok || jobID <= 0 {
			t.Fatalf("jobId = %v", data["jobId"])
		}
		if results, ok := data["results"].([]any); !ok || len(results) != 0 {
			t.Fatalf("results = %v", data["results"])
		}
	})

	t.Run("history query validation", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/players/operations?page=abc", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
		req = httptest.NewRequest(http.MethodGet, "/api/v2/players/operations?from=not-a-time", nil)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
	})
}
