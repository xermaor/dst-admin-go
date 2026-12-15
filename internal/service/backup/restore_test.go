package backup

import (
	archivezip "archive/zip"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"os"
	"path/filepath"
	"testing"
)

func makeClusterZipAt(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := archivezip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreBackupAtomicReplacement(t *testing.T) {
	base := t.TempDir()
	backupDir := filepath.Join(base, "backup")
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := dstConfig.DstConfig{Cluster: "Cluster_1", Backup: backupDir, Persistent_storage_root: base, Conf_dir: "DoNotStarveTogether"}
	resolver, err := archive.NewPathResolver(nil, stubConfig{cfg: cfg})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewBackupService(nil, resolver, stubConfig{cfg: cfg}, nil)
	clusterDir := resolver.ClusterPath("Cluster_1")
	if err := os.MkdirAll(filepath.Join(clusterDir, "Master"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clusterDir, "old.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	makeClusterZipAt(t, filepath.Join(backupDir, "new.zip"), map[string]string{
		"Cluster_1/cluster.ini":                  "[GAMEPLAY]",
		"Cluster_1/Master/server.ini":            "[SHARD]",
		"Cluster_1/Master/modoverrides.lua":      "return {}",
		"Cluster_1/Master/leveldataoverride.lua": "return {}",
	})
	if err := svc.RestoreBackup("Cluster_1", "new.zip"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(clusterDir, "cluster.ini")); err != nil {
		t.Fatalf("restored cluster.ini missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(clusterDir, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("old file should be removed: %v", err)
	}

	// Corrupt archive must leave the current cluster untouched.
	if err := os.WriteFile(filepath.Join(backupDir, "bad.zip"), []byte("not a zip"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := svc.RestoreBackup("Cluster_1", "bad.zip"); err == nil {
		t.Fatal("corrupt archive should fail")
	}
	if _, err := os.Stat(filepath.Join(clusterDir, "cluster.ini")); err != nil {
		t.Fatalf("existing cluster changed after failed restore: %v", err)
	}
}
