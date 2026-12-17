package handler

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dst-admin-go/internal/service/workbench"

	"github.com/gin-gonic/gin"
)

func buildWorkbenchTestArchive(t *testing.T) []byte {
	t.Helper()
	catalog := []byte(`{"gameVersion":"test-1","entities":2,"illustrated":1,"items":[{"id":"twigs","nameZhCN":"树枝","nameEn":"Twigs","type":"item","image":"images/0123456789abcdef01234567.webp"},{"id":"rock","nameZhCN":"岩石","nameEn":"Rock","type":"structure"}]}`)
	image := append([]byte("RIFF\x00\x00\x00\x00WEBP"), []byte("payload")...)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"workbench/catalog.json", catalog},
		{"workbench/images/0123456789abcdef01234567.webp", image},
	} {
		hdr := &tar.Header{Name: entry.name, Mode: 0o644, Size: int64(len(entry.data))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatalf("write tar body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func newWorkbenchTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc, err := workbench.NewFromArchive(buildWorkbenchTestArchive(t))
	if err != nil {
		t.Fatalf("NewFromArchive: %v", err)
	}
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
	if w.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("Content-Type = %q", w.Header().Get("Content-Type"))
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte("RIFF")) {
		t.Fatalf("artwork body is not WebP: %q", w.Body.Bytes())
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
}

func TestV2WorkbenchHandlerWithoutService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewV2WorkbenchHandler(nil).RegisterProtected(r.Group("/api/v2"))
	req := httptest.NewRequest(http.MethodGet, "/api/v2/workbench/catalog", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("nil service status = %d body=%s", w.Code, w.Body.String())
	}
}
