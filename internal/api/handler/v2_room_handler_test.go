package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/service/room"

	"github.com/gin-gonic/gin"
)

func newRoomTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	svc := room.NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewV2RoomHandler(svc)
	h.RegisterProtected(r.Group("/api/v2"))
	return r
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return env
}

func TestV2RoomHandlerGuards(t *testing.T) {
	r := newRoomTestRouter()

	t.Run("config put requires If-Match", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/api/v2/room/config", strings.NewReader(`{"maxPlayers":8}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusPreconditionRequired {
			t.Fatalf("status = %d, want 428; body=%s", w.Code, w.Body.String())
		}
		env := decodeEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_PRECONDITION_REQUIRED {
			t.Fatalf("errorCode = %v", env["errorCode"])
		}
	})

	t.Run("access list put requires If-Match", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/api/v2/room/access-lists/admins", strings.NewReader(`{"items":["KU_1"]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusPreconditionRequired {
			t.Fatalf("status = %d, want 428; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("action requires Idempotency-Key", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v2/room/actions", strings.NewReader(`{"action":"start"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_INVALID_REQUEST || env["msg"] != "Idempotency-Key required" {
			t.Fatalf("unexpected envelope: %v", env)
		}
	})

	t.Run("bad json body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/api/v2/room/config", strings.NewReader(`{bad`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"abc"`)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		env := decodeEnvelope(t, w)
		if env["errorCode"] != apperrors.ERR_INVALID_REQUEST || env["msg"] != "invalid request body" {
			t.Fatalf("unexpected envelope: %v", env)
		}
	})
}
