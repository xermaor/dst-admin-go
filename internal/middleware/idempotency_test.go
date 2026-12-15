package middleware

import (
	"bytes"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	pkgcontext "dst-admin-go/internal/pkg/context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestIdempotencyReplaysResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	r := gin.New()
	r.Use(Idempotency(db))
	r.POST("/idem", func(c *gin.Context) {
		calls++
		c.JSON(http.StatusCreated, gin.H{"calls": calls})
	})

	do := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/idem", bytes.NewBufferString(`{}`))
		req.Header.Set(idempotencyHeader, "key-1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	w1 := do()
	w2 := do()
	if calls != 1 {
		t.Fatalf("handler called %d times, want 1", calls)
	}
	if w1.Code != http.StatusCreated || w2.Code != http.StatusCreated {
		t.Fatalf("status codes = %d, %d", w1.Code, w2.Code)
	}
	if w1.Body.String() != w2.Body.String() {
		t.Fatalf("body mismatch: %q vs %q", w1.Body.String(), w2.Body.String())
	}
	if w2.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatal("missing replay header")
	}
	var body map[string]interface{}
	if err := json.Unmarshal(w2.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["calls"].(float64) != 1 {
		t.Fatalf("unexpected body: %v", body)
	}
}

func TestRequestIDPropagatesAndGenerates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequestID())
	r.GET("/id", func(c *gin.Context) {
		c.String(http.StatusOK, pkgcontext.GetRequestID(c))
	})
	req := httptest.NewRequest(http.MethodGet, "/id", nil)
	req.Header.Set("X-Request-ID", "provided-id")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Body.String() != "provided-id" || w.Header().Get("X-Request-ID") != "provided-id" {
		t.Fatalf("request id not propagated: body=%q header=%q", w.Body.String(), w.Header().Get("X-Request-ID"))
	}
	req2 := httptest.NewRequest(http.MethodGet, "/id", nil)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Body.String() == "" {
		t.Fatal("request id not generated")
	}
}
