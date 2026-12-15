package zip

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func writeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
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
	return path
}

func TestZipAndUnzipRoundTrip(t *testing.T) {
	src := filepath.Join(t.TempDir(), "cluster")
	if err := os.MkdirAll(filepath.Join(src, "Master"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "Master", "server.ini"), []byte("server"), 0644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "out.zip")
	if err := Zip(src, target); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := Unzip(target, dest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "cluster", "Master", "server.ini"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "server" {
		t.Fatalf("unexpected content %q", data)
	}
}

func TestUnzipRejectsTraversal(t *testing.T) {
	zipPath := writeZip(t, map[string]string{
		"ok.txt":      "ok",
		"../evil.txt": "evil",
	})
	parent := t.TempDir()
	dest := filepath.Join(parent, "dest")
	if err := os.MkdirAll(dest, 0755); err != nil {
		t.Fatal(err)
	}
	if err := Unzip(zipPath, dest); err == nil {
		t.Fatal("expected traversal error")
	}
	if _, err := os.Stat(filepath.Join(parent, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal file was written: %v", err)
	}
}

func TestUnzip3ExtractsCluster(t *testing.T) {
	zipPath := writeZip(t, map[string]string{
		"MyCluster/cluster.ini":                "ini",
		"MyCluster/Master/server.ini":          "server",
		"MyCluster/Master/save/session/a.meta": "meta",
	})
	dest := t.TempDir()
	if err := Unzip3(zipPath, dest); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{
		"cluster.ini":                "ini",
		"Master/server.ini":          "server",
		"Master/save/session/a.meta": "meta",
	} {
		data, err := os.ReadFile(filepath.Join(dest, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(data) != want {
			t.Fatalf("%s = %q, want %q", rel, data, want)
		}
	}
}

func TestUnzip3RejectsEscape(t *testing.T) {
	zipPath := writeZip(t, map[string]string{
		"MyCluster/cluster.ini": "ini",
		"../evil.txt":           "evil",
	})
	parent := t.TempDir()
	dest := filepath.Join(parent, "dest")
	if err := os.MkdirAll(dest, 0755); err != nil {
		t.Fatal(err)
	}
	if err := Unzip3(zipPath, dest); err == nil {
		t.Fatal("expected traversal error")
	}
	if _, err := os.Stat(filepath.Join(parent, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal file was written: %v", err)
	}
}
