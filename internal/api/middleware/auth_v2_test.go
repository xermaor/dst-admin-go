package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/login"

	"github.com/gin-gonic/gin"
)

func TestV2AuthenticationWithoutSessionMiddleware(t *testing.T) {
	r := gin.New()
	r.GET("/protected", V2Authentication(login.NewLoginService(nil)), func(c *gin.Context) {
		response.OK(c, nil)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/protected", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	var env response.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Code != 401 || env.ErrorCode != apperrors.ERR_UNAUTHORIZED {
		t.Fatalf("unexpected envelope: %+v", env)
	}
}
