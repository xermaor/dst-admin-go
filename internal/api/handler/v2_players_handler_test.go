package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dst-admin-go/internal/service/playerstate"

	"github.com/gin-gonic/gin"
)

func TestV2PlayersHandlerRoutesAndQueryValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	svc := playerstate.NewService(nil, nil, nil, nil, nil, nil, nil, nil)
	NewV2PlayersHandler(svc).RegisterProtected(r.Group("/api/v2"))

	t.Run("online static route does not hit param route", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/players/online", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid pagination", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/players?page=abc", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		var env map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if env["errorCode"] != "ERR_INVALID_REQUEST" {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("invalid history time", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/players/KU_abc/history?from=not-a-date", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("actions route not owned", func(t *testing.T) {
		// Without the playerops handler, /players/actions falls through to the
		// :kuId route, which rejects "actions" as an invalid KuId.
		req := httptest.NewRequest(http.MethodGet, "/api/v2/players/actions", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}
