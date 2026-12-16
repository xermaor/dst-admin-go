package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/memstore"
	"github.com/gin-gonic/gin"
)

func init() { gin.SetMode(gin.TestMode) }

func TestSessionHelpersWithoutMiddleware(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	if got := GetUser(c); got != "" {
		t.Fatalf("GetUser without session = %q, want empty", got)
	}
	if err := SetUser(c, "alice"); err != ErrNoSession {
		t.Fatalf("SetUser without session = %v, want ErrNoSession", err)
	}
	if err := Clear(c); err != ErrNoSession {
		t.Fatalf("Clear without session = %v, want ErrNoSession", err)
	}
}

func TestSessionHelpersRoundTrip(t *testing.T) {
	r := gin.New()
	r.Use(sessions.Sessions("token", memstore.NewStore([]byte("test-secret"))))
	r.GET("/set", func(c *gin.Context) {
		if err := SetUser(c, "alice"); err != nil {
			t.Errorf("SetUser: %v", err)
		}
		c.Status(http.StatusOK)
	})
	r.GET("/get", func(c *gin.Context) { c.String(http.StatusOK, GetUser(c)) })
	r.GET("/clear", func(c *gin.Context) {
		if err := Clear(c); err != nil {
			t.Errorf("Clear: %v", err)
		}
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/set", nil))
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}

	do := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		for _, ck := range rec.Result().Cookies() {
			for i := range cookies {
				if cookies[i].Name == ck.Name {
					cookies[i] = ck
				}
			}
		}
		return rec.Body.String()
	}

	if got := do("/get"); got != "alice" {
		t.Fatalf("GetUser = %q, want alice", got)
	}
	if got := do("/clear"); got != "" {
		t.Fatalf("Clear response = %q, want empty", got)
	}
	if got := do("/get"); got != "" {
		t.Fatalf("GetUser after Clear = %q, want empty", got)
	}
}
