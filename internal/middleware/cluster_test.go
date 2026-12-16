package middleware

import (
	"dst-admin-go/internal/pkg/context"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

type switchingConfig struct {
	mu  sync.RWMutex
	cfg dstConfig.DstConfig
}

func (s *switchingConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, nil
}

func (s *switchingConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

func (s *switchingConfig) setCluster(name string) {
	s.mu.Lock()
	s.cfg.Cluster = name
	s.mu.Unlock()
}

func TestClusterMiddlewareTracksRuntimeSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &switchingConfig{cfg: dstConfig.DstConfig{Cluster: "Cluster_Alpha"}}
	r := gin.New()
	r.Use(ClusterMiddleware(cfg))
	r.GET("/api/v2/probe", func(c *gin.Context) {
		c.String(http.StatusOK, context.GetClusterName(c))
	})

	call := func(clusterHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/probe", nil)
		if clusterHeader != "" {
			req.Header.Set("Cluster", clusterHeader)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	if w := call(""); w.Code != http.StatusOK || w.Body.String() != "Cluster_Alpha" {
		t.Fatalf("initial probe status=%d body=%q", w.Code, w.Body.String())
	}

	cfg.setCluster("Cluster_Beta")
	if w := call(""); w.Code != http.StatusOK || w.Body.String() != "Cluster_Beta" {
		t.Fatalf("switched probe status=%d body=%q", w.Code, w.Body.String())
	}

	w := call("Cluster_Alpha")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("stale header status=%d body=%s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
		t.Fatalf("v2 errorCode = %v", env["errorCode"])
	}
}
