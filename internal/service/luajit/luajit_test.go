package luajit

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func makeZip(t *testing.T, entries map[string]string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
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
	return bytes.NewReader(buf.Bytes())
}

func TestInstallArchiveAndUninstallRestoresOriginal(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, executableName)
	if err := os.WriteFile(original, []byte("old-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	reader := makeZip(t, map[string]string{
		"bin64/" + executableName: "new-binary",
		"bin64/liblua51DS.so":     "lib",
		"version.txt":             "3.4.3-test",
	})
	size := int64(reader.Len())
	if _, err := InstallArchiveToDir(reader, size, dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(original)
	if err != nil || string(data) != "new-binary" {
		t.Fatalf("binary not installed: %q %v", data, err)
	}
	meta, err := readMetadata(dir)
	if err != nil || meta == nil || meta.Version != "3.4.3-test" {
		t.Fatalf("metadata = %+v err=%v", meta, err)
	}
	if err := UninstallFromDir(dir); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(original)
	if err != nil || string(data) != "old-binary" {
		t.Fatalf("original not restored: %q %v", data, err)
	}
	if _, err := readMetadata(dir); err == nil {
		meta, _ := readMetadata(dir)
		if meta != nil {
			t.Fatal("metadata should be removed")
		}
	}
}

func TestInstallRejectsUnsafeArchive(t *testing.T) {
	dir := t.TempDir()
	reader := makeZip(t, map[string]string{
		"../evil": "x",
	})
	if _, err := InstallArchiveToDir(reader, int64(reader.Len()), dir); err == nil {
		t.Fatal("expected unsafe archive rejection")
	}
	reader = makeZip(t, map[string]string{
		"bin64/readme.txt": "missing executable",
	})
	if _, err := InstallArchiveToDir(reader, int64(reader.Len()), dir); err == nil {
		t.Fatal("expected missing executable rejection")
	}
}
