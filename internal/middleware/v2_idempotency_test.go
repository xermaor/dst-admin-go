package middleware

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/auth"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/memstore"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func newWriteRouter(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.IdempotencyRecord{}, &model.OperationJob{}); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(sessions.Sessions("test", memstore.NewStore([]byte("test"))), RequestID(), func(c *gin.Context) {
		sessions.Default(c).Set(auth.SessionKey, c.GetHeader("Test-User"))
		c.Set(clusterNameKey, c.GetHeader("Cluster"))
	}, V2Idempotency(db))
	return r, db
}

func TestV2WriteClaimConcurrentAndReplay(t *testing.T) {
	r, db := newWriteRouter(t)
	svc := jobs.NewService(db, nil)
	started := make(chan struct{})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	var first sync.Once
	r.POST("/api/v2/worlds/:uuid/actions", func(c *gin.Context) {
		first.Do(func() { close(started); <-resume })
		job, err := svc.Create(c.Request.Context(), jobs.CreateRequest{Kind: "world.start", ClusterName: c.GetHeader("Cluster"), Target: c.Param("uuid")})
		if err != nil {
			t.Error(err)
			c.Status(500)
			return
		}
		response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
	})
	do := func(actor, cluster, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set(idempotencyHeader, "shared")
		req.Header.Set("Test-User", actor)
		req.Header.Set("Cluster", cluster)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const path = "/api/v2/worlds/Master/actions"
	const body = `{"action":"start"}`
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- do("alice", "Forest", path, body) }()
	select {
	case <-started:
	case w := <-done:
		t.Fatalf("first request refused: %d %s", w.Code, w.Body)
	case <-time.After(3 * time.Second):
		t.Fatal("handler never entered")
	}
	if w := do("alice", "Forest", path, body); w.Code != 409 || !strings.Contains(w.Body.String(), "ERR_IDEMPOTENCY_CONFLICT") {
		t.Fatalf("concurrent request: %d %s", w.Code, w.Body)
	}
	release()
	original := <-done
	if original.Code != 202 || !strings.Contains(original.Body.String(), `"jobId":1`) {
		t.Fatalf("receipt: %d %s", original.Code, original.Body)
	}
	if err := svc.Start(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.IdempotencyRecord{}).Where("job_id = 1").Update("expires_at", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if w := do("alice", "Forest", path, body); w.Code != 202 || w.Header().Get("Idempotent-Replayed") != "true" || w.Body.String() != original.Body.String() {
		t.Fatalf("active job replay: %d %s, original %s", w.Code, w.Body, original.Body)
	}
	for _, input := range [][2]string{{path, `{"action":"stop"}`}, {path + "?force=true", body}, {"/api/v2/worlds/Caves/actions", body}} {
		if w := do("alice", "Forest", input[0], input[1]); w.Code != 409 {
			t.Fatalf("mismatched request: %d %s", w.Code, w.Body)
		}
	}
	for _, scope := range [][2]string{{"bob", "Forest"}, {"alice", "Desert"}} {
		if w := do(scope[0], scope[1], path, body); w.Code != 202 || w.Header().Get("Idempotent-Replayed") != "" {
			t.Fatalf("separate scope: %d %s", w.Code, w.Body)
		}
	}
	if err := svc.Succeed(context.Background(), 1, nil); err != nil {
		t.Fatal(err)
	}
	if w := do("alice", "Forest", path, body); w.Code != 202 || !strings.Contains(w.Body.String(), `"jobId":4`) {
		t.Fatalf("expired key: %d %s", w.Code, w.Body)
	}
}

func TestV2UploadReplayIgnoresRandomBoundaries(t *testing.T) {
	r, _ := newWriteRouter(t)
	const path = "/api/v2/backups/upload"
	calls := 0
	r.POST(path, func(c *gin.Context) {
		calls++
		file, err := c.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		response.Created(c, gin.H{"name": file.Filename})
	})
	for i, content := range []string{"archive", "archive", "changed"} {
		var data bytes.Buffer
		form := multipart.NewWriter(&data)
		part, err := form.CreateFormFile("file", "save.zip")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &data)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set(idempotencyHeader, "upload")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != []int{201, 201, 409}[i] || calls != 1 {
			t.Fatalf("upload %d: status=%d calls=%d body=%s", i, w.Code, calls, w.Body)
		}
	}
}
