package dstConfig

import (
	"dst-admin-go/internal/config"
	"os"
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
	if initial.Cluster != "Cluster_1" || initial.Arch != Arch32 || initial.FlPatchEnabled || initial.Bin != 32 {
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
	if got.Steamcmd != want.Steamcmd || got.Force_install_dir != want.Force_install_dir ||
		got.Arch != Arch64 || got.FlPatchEnabled || got.Bin != 64 || got.Beta != 1 {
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

func TestLegacyBinConfigIsMarkedForMigration(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	svc := NewDstConfig(cfg, nil)
	path := filepath.Join(cfg.DataDir, DstConfigPath)
	if err := os.WriteFile(path, []byte("cluster=Cluster_1\nbin=200\nbeta=0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if !got.LegacyConfig || got.LegacyDefaultRuntimeMode != "luajit" {
		t.Fatalf("legacy markers missing: %+v", got)
	}
	if got.Arch != Arch64 || !got.FlPatchEnabled || got.Bin != 200 {
		t.Fatalf("legacy fields mismatch: %+v", got)
	}
	got.NormalizeLaunchConfig()
	if got.Bin != Bin64WithPatch {
		t.Fatalf("normalized bin = %d, want %d", got.Bin, Bin64WithPatch)
	}
}

func TestStructuredLaunchConfigPersistsCanonicalFields(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	svc := NewDstConfig(cfg, nil)
	got, err := svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	got.Arch = Arch64
	got.FlPatchEnabled = true
	if err := svc.SaveDstConfig("", got); err != nil {
		t.Fatal(err)
	}
	saved, err := svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if saved.LegacyConfig || saved.Arch != Arch64 || !saved.FlPatchEnabled || saved.Bin != Bin64WithPatch {
		t.Fatalf("saved launch fields mismatch: %+v", saved)
	}
	raw, err := os.ReadFile(filepath.Join(cfg.DataDir, DstConfigPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"arch=64", "fl_patch_enabled=true", "bin=164"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("config file missing %q:\n%s", want, raw)
		}
	}
}
