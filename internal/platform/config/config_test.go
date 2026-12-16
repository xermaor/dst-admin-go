package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DST_ADMIN_DATA_DIR", dir)
	c := &Config{}
	c.applyDefaults()
	if c.Port != DefaultPort || c.DataDir != DefaultDataDir {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if c.Db != "dst-db" || c.GitHubAccess != "auto" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if c.GetLuaJitReleaseDir() != filepath.Join(DefaultDataDir, "luajit-releases") {
		t.Fatalf("unexpected release dir: %s", c.GetLuaJitReleaseDir())
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("DST_ADMIN_PORT", "9090")
	t.Setenv("DST_ADMIN_BIND_ADDRESS", "127.0.0.1")
	t.Setenv("DST_ADMIN_DATA_DIR", "/tmp/dst-data")
	t.Setenv("DST_ADMIN_DATABASE", "custom.db")
	t.Setenv("DST_ADMIN_GITHUB_ACCESS", "Proxy")
	t.Setenv("DST_ADMIN_LUAJIT_RELEASE_DIR", "/tmp/releases")
	c := &Config{}
	c.applyDefaults()
	c.applyEnv()
	if c.Port != "9090" || c.BindAddress != "127.0.0.1" || c.DataDir != "/tmp/dst-data" {
		t.Fatalf("env not applied: %+v", c)
	}
	if c.Db != "custom.db" || c.GitHubAccess != "proxy" {
		t.Fatalf("env not applied: %+v", c)
	}
	if c.GetLuaJitReleaseDir() != "/tmp/releases" {
		t.Fatalf("release dir override not applied: %s", c.GetLuaJitReleaseDir())
	}
}

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Port: "8082", DataDir: dir, Db: "dst-db", GitHubAccess: "auto"}
	if err := c.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := []*Config{
		{Port: "abc", DataDir: dir},
		{Port: "70000", DataDir: dir},
		{Port: "8082", DataDir: dir, GitHubAccess: "bogus"},
		{Port: "8082", DataDir: dir, LuaJitCatalogURL: "http://example.com/c.json"},
		{Port: "8082", DataDir: dir, ModCatalogURL: "http://example.com/c.json"},
	}
	for i, cfg := range bad {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
	// data dir must be creatable/writable; a file used as directory fails.
	file := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{Port: "8082", DataDir: file}).Validate(); err == nil {
		t.Fatal("expected error for non-directory data dir")
	}
}
