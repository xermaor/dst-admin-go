package handler

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/service/autoCheck"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestV2AutomationUsesConfiguredClusterFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		_ = os.RemoveAll(dir)
	})
	if err := db.AutoMigrate(&model.AutoCheck{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}

	dstCfg := v2MiscStubDstConfig{cfg: dstConfig.DstConfig{Cluster: "Cluster_Alpha"}}
	autoCheckSvc := autoCheck.NewService(db, nil)
	auditSvc := audit.NewService(db)
	r := gin.New()
	NewV2AutomationHandler(nil, autoCheckSvc, nil, nil, dstCfg, auditSvc).
		RegisterProtected(r.Group("/api/v2"))

	body := `{"checkType":"LEVEL_DOWN","levelName":"Forest","uuid":"Master","enable":1,"interval":15}`
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auto-check", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "auto-check-1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	data, _ := env["data"].(map[string]any)
	if data["clusterName"] != "Cluster_Alpha" {
		t.Fatalf("response clusterName = %v body=%s", data["clusterName"], w.Body.String())
	}
	var row model.AutoCheck
	if err := db.Where("uuid = ?", "Master").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ClusterName != "Cluster_Alpha" {
		t.Fatalf("stored clusterName = %q, want Cluster_Alpha", row.ClusterName)
	}
}
