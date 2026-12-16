package middleware

import (
	"net/http/httptest"
	"testing"
	"time"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"

	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

func TestCSRFProtect(t *testing.T) {
	r := gin.New()
	r.Use(CSRFProtect())
	r.POST("/x", func(c *gin.Context) { response.OK(c, nil) })

	do := func(origin, site string) int {
		req := httptest.NewRequest("POST", "http://panel.example/x", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	if got := do("", ""); got != 200 {
		t.Fatalf("no origin = %d, want 200", got)
	}
	if got := do("http://panel.example", ""); got != 200 {
		t.Fatalf("same origin = %d, want 200", got)
	}
	if got := do("http://evil.example", ""); got != 403 {
		t.Fatalf("cross origin = %d, want 403", got)
	}
	if got := do("", "cross-site"); got != 403 {
		t.Fatalf("cross-site fetch metadata = %d, want 403", got)
	}
}

func TestRateLimiter(t *testing.T) {
	l := NewRateLimiter(2, time.Minute)
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }
	if !l.Allow("a") || !l.Allow("a") {
		t.Fatal("first two requests should pass")
	}
	if l.Allow("a") {
		t.Fatal("third request should be limited")
	}
	if !l.Allow("b") {
		t.Fatal("other key should pass")
	}
	now = now.Add(time.Minute + time.Second)
	if !l.Allow("a") {
		t.Fatal("request after window should pass")
	}
}

func TestRateLimiterMiddlewareEnvelope(t *testing.T) {
	l := NewRateLimiter(1, time.Minute)
	r := gin.New()
	r.Use(l.Middleware(nil))
	r.GET("/x", func(c *gin.Context) { response.OK(c, nil) })
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest("GET", "http://panel.example/x", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if i == 0 && w.Code != 200 {
			t.Fatalf("first = %d", w.Code)
		}
		if i == 1 {
			if w.Code != 429 {
				t.Fatalf("second = %d, want 429", w.Code)
			}
			if !contains(w.Body.String(), apperrors.ERR_RATE_LIMITED) {
				t.Fatalf("body missing error code: %s", w.Body.String())
			}
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
