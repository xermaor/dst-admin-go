package luajit

import (
	"crypto/sha256"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type stubConfig struct {
	cfg dstConfig.DstConfig
}

func (s stubConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s stubConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

func TestInstallFromURLVerifiesSHA256(t *testing.T) {
	payload := makeZip(t, map[string]string{
		"bin64/" + executableName: "binary",
		"version.txt":             "3.4.3-url",
	})
	data := make([]byte, payload.Len())
	if _, err := payload.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/luajit.zip" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()

	installDir := t.TempDir()
	svc := NewService(stubConfig{cfg: dstConfig.DstConfig{
		Cluster:           "Cluster_1",
		Force_install_dir: installDir,
	}})
	svc.platformCheck = func() error { return nil }
	svc.httpClient = server.Client()

	if _, err := svc.InstallFromURL("Cluster_1", "http://insecure/luajit.zip", sha); err == nil {
		t.Fatal("http URL should be rejected")
	}
	if _, err := svc.InstallFromURL("Cluster_1", server.URL+"/luajit.zip", "deadbeef"); err == nil {
		t.Fatal("invalid sha256 format should be rejected")
	}
	if _, err := svc.InstallFromURL("Cluster_1", server.URL+"/luajit.zip", "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("wrong sha256 should be rejected")
	}
	status, err := svc.InstallFromURL("Cluster_1", server.URL+"/luajit.zip", sha)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Installed || status.Version != "3.4.3-url" {
		t.Fatalf("unexpected status: %+v", status)
	}
	installed, err := os.ReadFile(filepath.Join(installDir, "bin64", executableName))
	if err != nil || string(installed) != "binary" {
		t.Fatalf("binary not installed: %q %v", installed, err)
	}
}
