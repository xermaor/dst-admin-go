package savehealth

import (
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"os"
	"path/filepath"
	"testing"
)

type stubConfig struct {
	cfg dstConfig.DstConfig
}

func (s stubConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s stubConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

func TestCheckHealthyAndBrokenCluster(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "DoNotStarveTogether")
	clusterDir := filepath.Join(root, "Cluster_1")
	if err := os.MkdirAll(filepath.Join(clusterDir, "Master", "save", "session"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(clusterDir, "cluster.ini"), "[GAMEPLAY]")
	write(filepath.Join(clusterDir, "cluster_token.txt"), "token")
	write(filepath.Join(clusterDir, "level.json"), `{"levelList":[{"name":"Forest","file":"Master"}]}`)
	write(filepath.Join(clusterDir, "Master", "server.ini"), "[SHARD]")
	write(filepath.Join(clusterDir, "Master", "modoverrides.lua"), "return {}")
	write(filepath.Join(clusterDir, "Master", "leveldataoverride.lua"), "return {}")
	write(filepath.Join(root, "Cluster_1", "dedicated_server_mods_setup.lua"), "-- setup")

	cfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: base,
		Conf_dir:                "DoNotStarveTogether",
	}
	resolver, err := archive.NewPathResolver(nil, stubConfig{cfg: cfg})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(resolver, stubConfig{cfg: cfg})
	report, err := svc.Check("Cluster_1")
	if err != nil {
		t.Fatal(err)
	}
	if !report.Healthy || len(report.Issues) != 0 {
		t.Fatalf("expected healthy, got %+v", report)
	}
	if len(report.Levels) != 1 || !report.Levels[0].SessionDir {
		t.Fatalf("unexpected levels: %+v", report.Levels)
	}

	if err := os.Remove(filepath.Join(clusterDir, "Master", "server.ini")); err != nil {
		t.Fatal(err)
	}
	report, err = svc.Check("Cluster_1")
	if err != nil {
		t.Fatal(err)
	}
	if report.Healthy {
		t.Fatal("expected unhealthy report after removing server.ini")
	}
	if _, err := svc.Check("../bad"); err == nil {
		t.Fatal("invalid cluster name should be rejected")
	}
}
