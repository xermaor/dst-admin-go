package gameConfig

import (
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/levelConfig"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type stubConfig struct {
	cfg dstConfig.DstConfig
}

func (s stubConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s stubConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

func TestClusterIniPasswordWithEqualsAndAdminListOverwrite(t *testing.T) {
	base := t.TempDir()
	cfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Persistent_storage_root: base,
		Conf_dir:                "DoNotStarveTogether",
	}
	resolver, err := archive.NewPathResolver(nil, stubConfig{cfg: cfg})
	if err != nil {
		t.Fatal(err)
	}
	levelConfigUtils := levelConfig.NewLevelConfigUtils(resolver)
	svc := NewGameConfig(resolver, levelConfigUtils)
	clusterDir := resolver.ClusterPath("Cluster_1")
	if err := os.MkdirAll(clusterDir, 0755); err != nil {
		t.Fatal(err)
	}
	iniContent := "[NETWORK]\ncluster_name = My World\ncluster_password = abc=def\ncluster_description = desc\n"
	if err := os.WriteFile(filepath.Join(clusterDir, "cluster.ini"), []byte(iniContent), 0644); err != nil {
		t.Fatal(err)
	}
	ini, err := svc.GetClusterIni("Cluster_1")
	if err != nil {
		t.Fatal(err)
	}
	if ini.ClusterPassword != "abc=def" || ini.ClusterName != "My World" {
		t.Fatalf("unexpected cluster ini: %+v", ini)
	}

	if err := svc.SaveAdminList("Cluster_1", []string{"one", "two", "two"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveAdminList("Cluster_1", []string{"three"}); err != nil {
		t.Fatal(err)
	}
	admins, err := svc.GetAdminList("Cluster_1")
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Join(admins, ",")
	if content != "three" {
		t.Fatalf("admin list should be overwritten, got %q", content)
	}
}
