package backup

import (
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"strings"
	"testing"
)

type stubConfig struct {
	cfg dstConfig.DstConfig
}

func (s stubConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s stubConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

func TestBackupRejectsPathTraversal(t *testing.T) {
	base := t.TempDir()
	cfg := dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Backup:                  base,
		Persistent_storage_root: base,
		Conf_dir:                "DoNotStarveTogether",
	}
	resolver, err := archive.NewPathResolver(nil, stubConfig{cfg: cfg})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewBackupService(nil, resolver, stubConfig{cfg: cfg}, nil)
	if err := svc.RenameBackup("Cluster_1", "a.zip", "../evil.zip"); err == nil {
		t.Fatal("rename traversal should be rejected")
	}
	if err := svc.DeleteBackup("Cluster_1", []string{"../evil.zip"}); err == nil {
		t.Fatal("delete traversal should be rejected")
	}
	if err := svc.RestoreBackup("Cluster_1", "../evil.zip"); err == nil {
		t.Fatal("restore traversal should be rejected")
	}
	if err := svc.CreateBackup("Cluster_1", "../evil.zip"); err == nil || !strings.Contains(err.Error(), "文件名") {
		t.Fatalf("create traversal error = %v", err)
	}
}
