package handler

import (
	"context"
	"dst-admin-go/internal/middleware"
	"dst-admin-go/internal/service/container"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
)

type containerSwitchConfig struct {
	mu  sync.RWMutex
	cfg dstConfig.DstConfig
}

func (s *containerSwitchConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, nil
}

func (s *containerSwitchConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

func (s *containerSwitchConfig) setCluster(name string) {
	s.mu.Lock()
	s.cfg.Cluster = name
	s.mu.Unlock()
}

type recordingDocker struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *recordingDocker) Run(_ context.Context, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, append([]string(nil), args...))
	call := append([]string(nil), args...)
	r.mu.Unlock()
	if len(call) == 0 {
		return nil, nil
	}
	switch call[0] {
	case "version":
		return []byte("27.0.1"), nil
	case "ps":
		cluster := "Cluster_Alpha"
		containerName := "dst-alpha-master"
		for _, arg := range call {
			if strings.Contains(arg, "Cluster_Beta") {
				cluster = "Cluster_Beta"
				containerName = "dst-beta-master"
			}
		}
		return []byte(containerName + "|dst:latest|running|Up|dst-admin.cluster=" + cluster + ",dst-admin.level=Master"), nil
	case "logs":
		return []byte("log line"), nil
	default:
		return nil, nil
	}
}

func (r *recordingDocker) last() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		return nil
	}
	return append([]string(nil), r.calls[len(r.calls)-1]...)
}

func (r *recordingDocker) hasCall(first, want string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.calls {
		if len(call) == 0 || call[0] != first {
			continue
		}
		if containsArg(call, want) {
			return true
		}
	}
	return false
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func TestV2ContainerUsesConfiguredClusterBeforeAndAfterSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &containerSwitchConfig{cfg: dstConfig.DstConfig{Cluster: "Cluster_Alpha"}}
	runtime := container.NewRuntime()
	docker := &recordingDocker{}
	runtime.SetRunner(docker)

	r := gin.New()
	r.Use(middleware.ClusterMiddleware(cfg))
	NewV2ContainerHandler(runtime).RegisterProtected(r.Group("/api/v2"))

	do := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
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

	w := do(http.MethodGet, "/api/v2/container/logs?levelName=Master&tail=10", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("alpha logs status=%d body=%s", w.Code, w.Body.String())
	}
	if !docker.hasCall("ps", "label=dst-admin.cluster=Cluster_Alpha") {
		t.Fatalf("alpha logs did not filter by Cluster_Alpha: %+v", docker.calls)
	}

	actionHeaders := map[string]string{"Idempotency-Key": "container-action-1"}
	w = do(http.MethodPost, "/api/v2/container/game/start", `{"levelName":"Master","confirm":true}`, actionHeaders)
	if w.Code != http.StatusOK {
		t.Fatalf("alpha action status=%d body=%s", w.Code, w.Body.String())
	}
	if args := docker.last(); len(args) < 2 || args[0] != "start" || args[1] != "dst-alpha-master" {
		t.Fatalf("alpha action docker args = %v", args)
	}

	cfg.setCluster("Cluster_Beta")
	w = do(http.MethodGet, "/api/v2/container/logs?levelName=Master&tail=10", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("beta logs status=%d body=%s", w.Code, w.Body.String())
	}
	if !docker.hasCall("ps", "label=dst-admin.cluster=Cluster_Beta") {
		t.Fatalf("beta logs did not filter by Cluster_Beta: %+v", docker.calls)
	}

	actionHeaders = map[string]string{"Idempotency-Key": "container-action-2"}
	w = do(http.MethodPost, "/api/v2/container/game/start", `{"levelName":"Master","confirm":true}`, actionHeaders)
	if w.Code != http.StatusOK {
		t.Fatalf("beta action status=%d body=%s", w.Code, w.Body.String())
	}
	if args := docker.last(); len(args) < 2 || args[0] != "start" || args[1] != "dst-beta-master" {
		t.Fatalf("beta action docker args = %v", args)
	}

	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env["code"] != float64(200) {
		t.Fatalf("unexpected envelope: %v", env)
	}
}
