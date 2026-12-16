package luajit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFindLibrary(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	if err := os.MkdirAll(dirA, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirB, "libdir.so"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "libfoo.so.1"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirA, "libbar.so"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if !findLibrary("libfoo.so.1", []string{dirA}) {
		t.Fatal("expected libfoo.so.1 to be found")
	}
	if !findLibrary("libbar.so", []string{dirB, dirA}) {
		t.Fatal("expected library to be found in second directory")
	}
	if findLibrary("libfoo.so.1", []string{dirB}) {
		t.Fatal("library should not be found in unrelated directory")
	}
	if findLibrary("libdir.so", []string{dirB}) {
		t.Fatal("directory should not count as a library")
	}
	if findLibrary("../a/libfoo.so.1", []string{root}) || findLibrary("a/b", []string{root}) || findLibrary("", []string{dirA}) {
		t.Fatal("invalid soname should not resolve")
	}
}

func TestExpandELFRunpaths(t *testing.T) {
	origin := filepath.Join(string(filepath.Separator), "pkg", "plugins", "plugin_core_vm")
	got := expandELFRunpaths([]string{"$ORIGIN/../..:${ORIGIN}/../../deps:/abs/lib:", "relative:bad\x00dir"}, origin)
	want := []string{
		filepath.Join(origin, "..", ".."),
		filepath.Join(origin, "..", "..", "deps"),
		filepath.Join(string(filepath.Separator), "abs", "lib"),
		filepath.Join(origin, "relative"),
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != filepath.Clean(want[i]) {
			t.Fatalf("dir[%d] = %q, want %q", i, got[i], filepath.Clean(want[i]))
		}
	}
}

func TestCheckDependenciesUnsupported(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux host performs real ELF dependency inspection")
	}
	missing, err := CheckDependencies(t.TempDir())
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("error = %v, want ErrUnsupported", err)
	}
	if missing != nil {
		t.Fatalf("missing = %v, want nil", missing)
	}
}

func TestCheckDependenciesMalformedLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux elf support")
	}
	root := t.TempDir()
	header := fakeELFHeader()
	for _, name := range elfFiles {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, header, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := CheckDependencies(root); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("error = %v, want ErrInvalidPackage", err)
	}
}
