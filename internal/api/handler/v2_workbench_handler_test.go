package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dst-admin-go/internal/service/workbench"

	"github.com/gin-gonic/gin"
)

func writeWorkbenchHandlerPack(t *testing.T, dataDir string) {
	t.Helper()
	storeDir := filepath.Join(dataDir, "workbench-artwork")
	packDir := filepath.Join(storeDir, "packs", "test-pack")
	if err := os.MkdirAll(filepath.Join(packDir, "images"), 0o755); err != nil {
		t.Fatalf("mkdir pack: %v", err)
	}
	image := []byte("\x89PNG\r\n\x1a\npayload")
	if err := os.WriteFile(filepath.Join(packDir, "images", "0123456789abcdef01234567.png"), image, 0o644); err != nil {
		t.Fatalf("write image: %v", err)
	}
	catalog := `{"gameVersion":"test-1","entities":2,"illustrated":1,"items":[{"id":"twigs","nameZhCN":"树枝","nameEn":"Twigs","type":"item","image":"images/0123456789abcdef01234567.png"},{"id":"rock","nameZhCN":"岩石","nameEn":"Rock","type":"structure"}]}`
	meta := `{"formatVersion":1,"version":"test-1.1","gameVersion":"test-1","entities":2,"illustrated":1,"images":1,"generatedAt":"2026-01-01T00:00:00Z","source":"/dst"}`
	if err := os.WriteFile(filepath.Join(packDir, "catalog.json"), []byte(catalog), 0o644); err != nil {
		t.Fatalf("write catalog: %v", err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "pack.json"), []byte(meta), 0o644); err != nil {
		t.Fatalf("write pack meta: %v", err)
	}
	active := `{"pack":"packs/test-pack","updatedAt":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(storeDir, "active.json"), []byte(active), 0o644); err != nil {
		t.Fatalf("write active: %v", err)
	}
}

func newWorkbenchTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dataDir := t.TempDir()
	writeWorkbenchHandlerPack(t, dataDir)
	svc := workbench.New(dataDir)
	r := gin.New()
	NewV2WorkbenchHandler(svc).RegisterProtected(r.Group("/api/v2"))
	return r
}

func TestV2WorkbenchCatalogAndArtwork(t *testing.T) {
	r := newWorkbenchTestEngine(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v2/workbench/catalog", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("catalog status = %d body=%s", w.Code, w.Body.String())
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			GameVersion string `json:"gameVersion"`
			Entities    int    `json:"entities"`
			Illustrated int    `json:"illustrated"`
			Items       []struct {
				ID       string `json:"id"`
				NameZhCN string `json:"nameZhCN"`
				ImageURL string `json:"imageUrl"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode catalog: %v body=%s", err, w.Body.String())
	}
	if env.Code != 200 || env.Data.GameVersion != "test-1" || len(env.Data.Items) != 2 {
		t.Fatalf("unexpected catalog envelope: %+v", env)
	}
	if env.Data.Items[0].ID != "twigs" || env.Data.Items[0].ImageURL != "/api/v2/workbench/artwork/twigs" {
		t.Fatalf("unexpected catalog item: %+v", env.Data.Items[0])
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/workbench/artwork/twigs", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("artwork status = %d body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("Content-Type = %q", w.Header().Get("Content-Type"))
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("artwork body is not PNG: %q", w.Body.Bytes())
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/workbench/artwork/twigs", nil)
	req.Header.Set("If-None-Match", etag)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotModified {
		t.Fatalf("conditional artwork status = %d body=%s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/workbench/artwork/rock", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing artwork status = %d body=%s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v2/workbench/pack", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("pack status = %d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode pack status: %v", err)
	}
	if env.Code != 200 {
		t.Fatalf("pack status envelope: %s", w.Body.String())
	}
}

func TestV2WorkbenchSyncRequiresIdempotencyKey(t *testing.T) {
	r := newWorkbenchTestEngine(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v2/workbench/pack/sync", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("sync without idempotency key status = %d body=%s", w.Code, w.Body.String())
	}
}

func TestV2WorkbenchHandlerWithoutService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewV2WorkbenchHandler(nil).RegisterProtected(r.Group("/api/v2"))
	for _, path := range []string{"/api/v2/workbench/catalog", "/api/v2/workbench/pack", "/api/v2/workbench/artwork/twigs"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("nil service %s status = %d body=%s", path, w.Code, w.Body.String())
		}
	}
}
