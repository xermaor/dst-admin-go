package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/playerlog"
	"dst-admin-go/internal/service/statistics"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newPlayerLogTestEnv(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir, err := os.MkdirTemp("", "v2-playerlog-handler-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("db handle: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	if err := db.AutoMigrate(&model.PlayerLog{}, &model.Regenerate{}, &model.Connect{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	r := gin.New()
	NewV2PlayerLogHandler(playerlog.NewService(db), statistics.NewService(db)).RegisterProtected(r.Group("/api/v2"))
	return r, db
}

func decodePlayerLogEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return env
}

func seedPlayerLogs(t *testing.T, db *gorm.DB) {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	day1 := time.Date(2026, 1, 10, 12, 0, 0, 0, loc)
	day2 := time.Date(2026, 1, 11, 12, 0, 0, 0, loc)
	for _, log := range []model.PlayerLog{
		{Name: "Wilson", Role: "wilson", KuId: "KU_wilson", SteamId: "111", Action: "[JoinAnnouncement]", ActionDesc: "join", Ip: "1.2.3.4", ClusterName: "Cluster_1", CreatedAt: day1},
		{Name: "Willow", Role: "willow", KuId: "KU_willow", SteamId: "222", Action: "[DeathAnnouncement]", ActionDesc: "death", Ip: "2.2.2.2", ClusterName: "Cluster_1", CreatedAt: day1.Add(time.Hour)},
		{Name: "Wilson", Role: "wilson", KuId: "KU_wilson", SteamId: "111", Action: "[DeathAnnouncement]", ActionDesc: "death", Ip: "1.2.3.4", ClusterName: "Cluster_1", CreatedAt: day2},
	} {
		if err := db.Create(&log).Error; err != nil {
			t.Fatalf("seed player log: %v", err)
		}
	}
	if err := db.Create(&model.Connect{Name: "Wilson", KuId: "KU_wilson", SteamId: "111", Ip: "1.2.3.4", ClusterName: "Cluster_1"}).Error; err != nil {
		t.Fatalf("seed connect: %v", err)
	}
	if err := db.Create(&model.Regenerate{ClusterName: "Cluster_1"}).Error; err != nil {
		t.Fatalf("seed regenerate: %v", err)
	}
}

func TestV2PlayerLogsListPaginationAndFilters(t *testing.T) {
	r, db := newPlayerLogTestEnv(t)
	seedPlayerLogs(t, db)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/player-logs?page=1&pageSize=2&name=Wilson", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	env := decodePlayerLogEnvelope(t, w)
	if env["code"] != float64(200) || env["msg"] != "success" {
		t.Fatalf("unexpected envelope: %s", w.Body.String())
	}
	data, ok := env["data"].(map[string]any)
	if !ok {
		t.Fatalf("data is not object: %s", w.Body.String())
	}
	if data["total"] != float64(2) || data["page"] != float64(1) || data["pageSize"] != float64(2) || data["totalPages"] != float64(1) {
		t.Fatalf("unexpected pagination: %s", w.Body.String())
	}
	items, ok := data["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("unexpected items: %s", w.Body.String())
	}
	first, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("item is not object: %s", w.Body.String())
	}
	if first["kuId"] != "KU_wilson" || first["steamId"] != "111" || first["action"] == "" {
		t.Fatalf("unexpected camelCase item: %s", w.Body.String())
	}
	if _, exists := first["ID"]; exists {
		t.Fatalf("raw model field leaked: %s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/player-logs?type=DeathAnnouncement&page=2&pageSize=2", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	data = decodePlayerLogEnvelope(t, w)["data"].(map[string]any)
	if data["total"] != float64(2) || data["page"] != float64(2) || data["totalPages"] != float64(1) {
		t.Fatalf("unexpected type filter pagination: %s", w.Body.String())
	}
	if items, ok := data["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("expected empty second page: %s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/player-logs?page=abc", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
	if env := decodePlayerLogEnvelope(t, w); env["errorCode"] != "ERR_INVALID_REQUEST" {
		t.Fatalf("errorCode = %v", env["errorCode"])
	}
}

func TestV2PlayerLogsDeleteRequiresIdempotencyAndDeletes(t *testing.T) {
	r, db := newPlayerLogTestEnv(t)
	seedPlayerLogs(t, db)

	var firstID uint
	if err := db.Model(&model.PlayerLog{}).Select("id").Order("id asc").Limit(1).Scan(&firstID).Error; err != nil {
		t.Fatalf("load first id: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/v2/player-logs", strings.NewReader(`{"ids":[1]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing key status = %d, want 400; body=%s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v2/player-logs", strings.NewReader(`{"ids":[`+strconv.FormatUint(uint64(firstID), 10)+`]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "delete-1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	env := decodePlayerLogEnvelope(t, w)
	if env["code"] != float64(200) {
		t.Fatalf("unexpected envelope: %s", w.Body.String())
	}
	data := env["data"].(map[string]any)
	if data["deleted"] != float64(1) {
		t.Fatalf("unexpected delete result: %s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/player-logs", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if data := decodePlayerLogEnvelope(t, w)["data"].(map[string]any); data["total"] != float64(2) {
		t.Fatalf("expected 2 remaining logs: %s", w.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v2/player-logs?all=true", nil)
	req.Header.Set("Idempotency-Key", "delete-all")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete all status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v2/player-logs", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if data := decodePlayerLogEnvelope(t, w)["data"].(map[string]any); data["total"] != float64(0) {
		t.Fatalf("expected no logs after delete all: %s", w.Body.String())
	}
}

func TestV2StatisticsRoutes(t *testing.T) {
	r, db := newPlayerLogTestEnv(t)
	seedPlayerLogs(t, db)

	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 1, 10, 0, 0, 0, 0, loc).Add(-time.Hour)
	end := time.Date(2026, 1, 11, 23, 0, 0, 0, loc).Add(time.Hour)
	query := url.Values{}
	query.Set("startDate", start.Format(time.RFC3339Nano))
	query.Set("endDate", end.Format(time.RFC3339Nano))

	t.Run("active users", func(t *testing.T) {
		q := url.Values{}
		for k, v := range query {
			q[k] = v
		}
		q.Set("unit", "DAY")
		req := httptest.NewRequest(http.MethodGet, "/api/v2/statistics/active/user?"+q.Encode(), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		env := decodePlayerLogEnvelope(t, w)
		data, ok := env["data"].(map[string]any)
		if !ok {
			t.Fatalf("unexpected data: %s", w.Body.String())
		}
		xs, xok := data["x"].([]any)
		y1s, y1ok := data["y1"].([]any)
		y2s, y2ok := data["y2"].([]any)
		if !xok || !y1ok || !y2ok || len(xs) == 0 || len(xs) != len(y1s) || len(xs) != len(y2s) {
			t.Fatalf("unexpected axis: %s", w.Body.String())
		}
		hasPlayed := false
		for _, v := range y1s {
			if v.(float64) > 0 {
				hasPlayed = true
			}
		}
		if !hasPlayed {
			t.Fatalf("active axis has no active users: %s", w.Body.String())
		}
	})

	t.Run("invalid unit", func(t *testing.T) {
		q := url.Values{}
		for k, v := range query {
			q[k] = v
		}
		q.Set("unit", "YEAR")
		req := httptest.NewRequest(http.MethodGet, "/api/v2/statistics/active/user?"+q.Encode(), nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		if env := decodePlayerLogEnvelope(t, w); env["errorCode"] != "ERR_INVALID_REQUEST" {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("top and role statistics", func(t *testing.T) {
		q := url.Values{}
		for k, v := range query {
			q[k] = v
		}
		q.Set("N", "5")
		for _, path := range []string{
			"/api/v2/statistics/top/death?" + q.Encode(),
			"/api/v2/statistics/top/login?" + q.Encode(),
			"/api/v2/statistics/top/active?" + q.Encode(),
			"/api/v2/statistics/rate/role?" + q.Encode(),
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body=%s", path, w.Code, w.Body.String())
			}
			env := decodePlayerLogEnvelope(t, w)
			if env["code"] != float64(200) || env["msg"] != "success" {
				t.Fatalf("%s unexpected envelope: %s", path, w.Body.String())
			}
			if _, ok := env["data"].([]any); !ok {
				t.Fatalf("%s data is not array: %s", path, w.Body.String())
			}
		}
	})

	t.Run("regenerate", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/statistics/regenerate?N=5", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		env := decodePlayerLogEnvelope(t, w)
		items, ok := env["data"].([]any)
		if !ok || len(items) != 1 {
			t.Fatalf("unexpected regenerate data: %s", w.Body.String())
		}
		item := items[0].(map[string]any)
		if item["clusterName"] != "Cluster_1" {
			t.Fatalf("unexpected regenerate item: %s", w.Body.String())
		}
	})

	t.Run("invalid date", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/statistics/top/death?startDate=bad", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}
