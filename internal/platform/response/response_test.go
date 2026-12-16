package response

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	pkgcontext "dst-admin-go/internal/pkg/context"
	apperrors "dst-admin-go/internal/platform/errors"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func newTestContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	return c, w
}

func decodeEnvelope(t *testing.T, w *httptest.ResponseRecorder) (Envelope, map[string]any) {
	t.Helper()
	var env Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v; body=%s", err, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	return env, raw
}

func TestSuccessHelpers(t *testing.T) {
	tests := []struct {
		name       string
		call       func(c *gin.Context)
		wantStatus int
		wantCode   int
		wantMsg    string
	}{
		{"OK", func(c *gin.Context) { OK(c, gin.H{"a": 1}) }, http.StatusOK, 200, "success"},
		{"Created", func(c *gin.Context) { Created(c, gin.H{"id": 1}) }, http.StatusCreated, 201, "success"},
		{"Accepted", func(c *gin.Context) { Accepted(c, gin.H{"id": 2}) }, http.StatusAccepted, 202, "accepted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, w := newTestContext(t)
			tt.call(c)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			env, _ := decodeEnvelope(t, w)
			if env.Code != tt.wantCode || env.Msg != tt.wantMsg {
				t.Errorf("envelope = %+v", env)
			}
			if env.Data == nil {
				t.Error("data should not be nil")
			}
		})
	}
}

func TestOKNilDataSerializesNull(t *testing.T) {
	c, w := newTestContext(t)
	OK(c, nil)
	_, raw := decodeEnvelope(t, w)
	v, exists := raw["data"]
	if !exists {
		t.Fatal("data key missing")
	}
	if v != nil {
		t.Errorf("data = %v, want null", v)
	}
}

func TestRequestID(t *testing.T) {
	t.Run("from pkg context", func(t *testing.T) {
		c, w := newTestContext(t)
		pkgcontext.SetRequestID(c, "req-1")
		OK(c, nil)
		env, _ := decodeEnvelope(t, w)
		if env.RequestID != "req-1" {
			t.Errorf("requestId = %q, want req-1", env.RequestID)
		}
	})
	t.Run("fallback c.GetString", func(t *testing.T) {
		c, w := newTestContext(t)
		c.Set("request_id", "req-2")
		OK(c, nil)
		env, _ := decodeEnvelope(t, w)
		if env.RequestID != "req-2" {
			t.Errorf("requestId = %q, want req-2", env.RequestID)
		}
	})
}

func TestPaginated(t *testing.T) {
	tests := []struct {
		name      string
		total     int64
		page      int
		pageSize  int
		wantPage  int
		wantSize  int
		wantPages int
	}{
		{"normal", 21, 2, 10, 2, 10, 3},
		{"exact", 20, 1, 10, 1, 10, 2},
		{"zero total", 0, 1, 10, 1, 10, 0},
		{"normalize zero", 5, 0, 0, 1, 1, 5},
		{"negative", 10, -2, -3, 1, 1, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, w := newTestContext(t)
			Paginated(c, []string{"a"}, tt.total, tt.page, tt.pageSize)
			if w.Code != http.StatusOK {
				t.Errorf("status = %d", w.Code)
			}
			var out struct {
				Code int  `json:"code"`
				Data Page `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			p := out.Data
			if out.Code != 200 || p.Page != tt.wantPage || p.PageSize != tt.wantSize ||
				p.TotalPages != tt.wantPages || p.Total != tt.total {
				t.Errorf("page = %+v", p)
			}
		})
	}
}

func TestFailAppError(t *testing.T) {
	appErr := apperrors.WithDetails(
		apperrors.Conflict(apperrors.ERR_VERSION_CONFLICT, "stale version"),
		map[string]any{"expected": 3},
	)
	c, w := newTestContext(t)
	Fail(c, appErr)

	if w.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", w.Code)
	}
	env, _ := decodeEnvelope(t, w)
	if env.Code != 409 || env.ErrorCode != apperrors.ERR_VERSION_CONFLICT || env.Msg != "stale version" {
		t.Errorf("envelope = %+v", env)
	}
	if env.Details == nil {
		t.Error("details should be present")
	}
}

func TestFailNonAppError(t *testing.T) {
	c, w := newTestContext(t)
	Fail(c, errors.New("secret details"))

	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", w.Code)
	}
	env, raw := decodeEnvelope(t, w)
	if env.Code != 500 || env.ErrorCode != apperrors.ERR_INTERNAL || env.Msg != "internal server error" {
		t.Errorf("envelope = %+v", env)
	}
	if v, ok := raw["data"]; !ok || v != nil {
		t.Errorf("data = %v (exists=%v), want null", v, ok)
	}
	if env.Msg == "secret details" {
		t.Error("internal error details leaked")
	}
}

func TestAbort(t *testing.T) {
	calledNext := false
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		Abort(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "bad"))
	})
	engine.GET("/abort", func(c *gin.Context) { calledNext = true })
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/abort", nil)
	engine.ServeHTTP(w, req)

	if calledNext {
		t.Error("next handler should not run after Abort")
	}
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
	env, _ := decodeEnvelope(t, w)
	if env.Code != 400 || env.ErrorCode != apperrors.ERR_INVALID_REQUEST || env.Msg != "bad" {
		t.Errorf("envelope = %+v", env)
	}
}
