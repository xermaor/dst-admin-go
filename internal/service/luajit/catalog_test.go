package luajit

import (
	"context"
	"crypto/sha256"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCatalogListInstallAndCache(t *testing.T) {
	payload := makeZip(t, map[string]string{
		"bin64/" + executableName: "binary",
		"version.txt":             "3.4.3-catalog",
	})
	data := make([]byte, payload.Len())
	if _, err := payload.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"releases": []map[string]interface{}{{
					"id":      "3.4.3-test",
					"version": "3.4.3",
					"channel": "compatibility",
					"url":     server.URL + "/luajit.zip",
					"sha256":  sha,
					"size":    len(data),
				}},
			})
		case "/luajit.zip":
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	installDir := t.TempDir()
	cacheDir := t.TempDir()
	svc := NewService(stubConfig{cfg: dstConfig.DstConfig{
		Cluster:           "Cluster_1",
		Force_install_dir: installDir,
	}})
	svc.platformCheck = func() error { return nil }
	svc.httpClient = server.Client()
	svc.SetCacheDir(cacheDir)
	svc.SetCatalogURL(server.URL + "/catalog.json")

	ctx := context.Background()
	releases, err := svc.ListReleases(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 1 || releases[0].ID != "3.4.3-test" || releases[0].Channel != "compatibility" || releases[0].Cached {
		t.Fatalf("unexpected releases: %+v", releases)
	}

	status, err := svc.InstallFromCatalog(ctx, "Cluster_1", "3.4.3-test")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Installed || status.Version != "3.4.3-catalog" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if _, err := os.Stat(filepath.Join(installDir, "bin64", executableName)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, sha+".zip")); err != nil {
		t.Fatalf("release not cached: %v", err)
	}

	releases, err = svc.ListReleases(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 1 || !releases[0].Cached {
		t.Fatalf("expected cached release, got %+v", releases)
	}

	// Reinstalling from cache must work even without the upstream server.
	server.Close()
	status, err = svc.InstallFromCatalog(ctx, "Cluster_1", "3.4.3-test")
	if err != nil || !status.Installed {
		t.Fatalf("install from cache failed: %+v %v", status, err)
	}

	if _, err := svc.InstallFromCatalog(ctx, "Cluster_1", "missing"); err == nil {
		t.Fatal("unknown release should fail")
	}
}
