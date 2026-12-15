package validate

import (
	"path/filepath"
	"testing"
)

func TestSafeName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{"Master", true},
		{"level_1700000000", true},
		{"mod-123", true},
		{"", false},
		{".", false},
		{"..", false},
		{"a..b", false},
		{"a/b", false},
		{`a\b`, false},
		{"a;b", false},
		{"a b", false},
		{".hidden", false},
	}
	for _, tc := range cases {
		if got := SafeName(tc.name); got != tc.ok {
			t.Errorf("SafeName(%q) = %v, want %v", tc.name, got, tc.ok)
		}
	}
}

func TestDisplayName(t *testing.T) {
	if !DisplayName("森林世界") {
		t.Fatal("expected Chinese display name to be valid")
	}
	for _, value := range []string{"", ".", "..", "a/b", `a\b`, "a..b", "line\nbreak"} {
		if DisplayName(value) {
			t.Errorf("DisplayName(%q) should be false", value)
		}
	}
}

func TestWorkshopAndKuID(t *testing.T) {
	if !WorkshopID("123456789") {
		t.Fatal("numeric workshop id should be valid")
	}
	for _, value := range []string{"", "abc", "12/34", "123456789012345678901"} {
		if WorkshopID(value) {
			t.Errorf("WorkshopID(%q) should be false", value)
		}
	}
	if !KuID("KU_Mt-zrX8K_") {
		t.Fatal("valid ku id rejected")
	}
	for _, value := range []string{"", "KU_", "../KU_x", "KU_x/y", "KU_a b"} {
		if KuID(value) {
			t.Errorf("KuID(%q) should be false", value)
		}
	}
}

func TestBackupZipName(t *testing.T) {
	valid := []string{"2024年01月01日_MyDediServer.zip", "(snapshot)test.zip", "backup.zip"}
	for _, name := range valid {
		if !BackupZipName(name) {
			t.Errorf("BackupZipName(%q) should be true", name)
		}
	}
	invalid := []string{"", "backup", "../backup.zip", "a/b.zip", `a\b.zip`, "a:b.zip", "..zip", "a..b.zip"}
	for _, name := range invalid {
		if BackupZipName(name) {
			t.Errorf("BackupZipName(%q) should be false", name)
		}
	}
}

func TestSafeJoin(t *testing.T) {
	base := filepath.Join(t.TempDir(), "backup")
	got, err := SafeJoin(base, "file.zip")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(base, "file.zip") {
		t.Fatalf("unexpected join: %s", got)
	}
	for _, name := range []string{"", ".", "..", "../file.zip", "a/b.zip", `a\b.zip`} {
		if _, err := SafeJoin(base, name); err == nil {
			t.Errorf("SafeJoin(%q) should fail", name)
		}
	}
}

func TestCleanZipEntry(t *testing.T) {
	got, err := CleanZipEntry("cluster/Master/server.ini")
	if err != nil || got != "cluster/Master/server.ini" {
		t.Fatalf("got %q err %v", got, err)
	}
	for _, name := range []string{"", "../evil", "a/../../evil", `/abs`, "a\\b", "a:b", "a\x00b"} {
		if _, err := CleanZipEntry(name); err == nil {
			t.Errorf("CleanZipEntry(%q) should fail", name)
		}
	}
}

func TestPathWithin(t *testing.T) {
	base := filepath.Join(t.TempDir(), "root")
	if !PathWithin(base, filepath.Join(base, "a")) {
		t.Fatal("child should be within base")
	}
	if PathWithin(base, filepath.Join(base, "..", "other")) {
		t.Fatal("parent traversal should not be within base")
	}
}
