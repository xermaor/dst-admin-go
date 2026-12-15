package dstConfig

import (
	"dst-admin-go/internal/config"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetAndSaveConfigPreservesEqualsValues(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	svc := NewDstConfig(cfg, nil)
	initial, err := svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if initial.Cluster != "Cluster_1" || initial.Bin != 32 {
		t.Fatalf("unexpected defaults: %+v", initial)
	}
	want := DstConfig{
		Steamcmd:                   filepath.Join(t.TempDir(), "steam=cmd"),
		Force_install_dir:          "/opt/dst=server",
		DoNotStarveServerDirectory: "/opt/dst",
		Cluster:                    "Cluster_1",
		Backup:                     t.TempDir(),
		Mod_download_path:          t.TempDir(),
		Bin:                        100,
		Beta:                       1,
	}
	if err := svc.SaveDstConfig("", want); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetDstConfig("any-header-ignored-in-single-cluster")
	if err != nil {
		t.Fatal(err)
	}
	if got.Steamcmd != want.Steamcmd || got.Force_install_dir != want.Force_install_dir || got.Bin != 100 || got.Beta != 1 {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if !strings.Contains(got.Cluster, "Cluster_1") {
		t.Fatalf("cluster mismatch: %+v", got)
	}
	bad := want
	bad.Cluster = "bad\nvalue"
	if err := svc.SaveDstConfig("", bad); err == nil {
		t.Fatal("newline injection should be rejected")
	}
	bad = want
	bad.Cluster = "../evil"
	if err := svc.SaveDstConfig("", bad); err == nil {
		t.Fatal("invalid cluster name should be rejected")
	}
}
