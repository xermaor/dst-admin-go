package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apperrors "dst-admin-go/internal/platform/errors"

	"github.com/gin-gonic/gin"
)

func TestV2WorldApplyPreinstallValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewV2WorldHandler(nil).RegisterProtected(r.Group("/api/v2"))

	request := func(body string, headers map[string]string) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v2/preinstall", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var env map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode response %q: %v", w.Body.String(), err)
		}
		return w, env
	}

	w, env := request(`{"name":"Survival"}`, nil)
	if w.Code != http.StatusBadRequest || env["errorCode"] != apperrors.ERR_INVALID_REQUEST {
		t.Fatalf("missing idempotency key: status=%d body=%s", w.Code, w.Body.String())
	}

	w, env = request(`{}`, map[string]string{"Idempotency-Key": "req-preinstall-test"})
	if w.Code != http.StatusUnprocessableEntity || env["errorCode"] != apperrors.ERR_INVALID_PARAMS {
		t.Fatalf("missing template name: status=%d body=%s", w.Code, w.Body.String())
	}
}
