package fsutil

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAtomicWriteFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "deeper", "file.txt")

	if err := AtomicWriteFile(target, []byte("first"), 0o644); err != nil {
		t.Fatalf("AtomicWriteFile: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "first" {
		t.Fatalf("content = %q, want %q", got, "first")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o644 {
			t.Fatalf("perm = %o, want 644", perm)
		}
		if err := os.Chmod(target, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := AtomicWriteFile(target, []byte("second"), 0); err != nil {
		t.Fatalf("AtomicWriteFile preserve: %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "second" {
		t.Fatalf("content = %q, want %q", got, "second")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("preserved perm = %o, want 600", perm)
		}
	}

	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "file.txt" {
		t.Fatalf("unexpected directory entries after atomic writes: %v", entries)
	}
}

func TestAtomicWriteFileCleansUpOnError(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "isdir")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(target, []byte("data"), 0o644); err == nil {
		t.Fatal("expected error when target is a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "isdir" {
		t.Fatalf("temp file left behind after failure: %v", entries)
	}
}

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	data := bytes.Repeat([]byte{0x00, 0xFF, 0x10}, 1000)
	if err := os.WriteFile(src, data, 0o640); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out", "dst.bin")
	if err := CopyFile(src, dst, 0o644); err != nil {
		t.Fatalf("CopyFile: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("copied content differs")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("perm = %o, want 644", info.Mode().Perm())
		}
	}
	if err := CopyFile(filepath.Join(dir, "missing"), filepath.Join(dir, "x"), 0o644); err == nil {
		t.Fatal("expected error copying missing source")
	}
}

func TestCopyDir(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "top.txt"), []byte("top"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "b", "deep.txt"), []byte("deep"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst")
	if err := CopyDir(src, dst); err != nil {
		t.Fatalf("CopyDir: %v", err)
	}
	for rel, want := range map[string]string{
		"top.txt":                           "top",
		filepath.Join("a", "b", "deep.txt"): "deep",
	} {
		got, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
	if err := CopyDir(filepath.Join(src, "top.txt"), filepath.Join(dir, "x")); err == nil {
		t.Fatal("expected error when source is not a directory")
	}
}

func TestResolveWithin(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base")
	if err := os.MkdirAll(filepath.Join(base, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	baseReal, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}

	inside, err := ResolveWithin(base, filepath.Join(base, "sub", "new", "file.txt"))
	if err != nil {
		t.Fatalf("ResolveWithin inside: %v", err)
	}
	if want := filepath.Join(baseReal, "sub", "new", "file.txt"); inside != want {
		t.Fatalf("resolved = %q, want %q", inside, want)
	}

	relInside, err := ResolveWithin(base, filepath.Join("sub", "rel.txt"))
	if err != nil {
		t.Fatalf("ResolveWithin relative: %v", err)
	}
	if want := filepath.Join(baseReal, "sub", "rel.txt"); relInside != want {
		t.Fatalf("resolved relative = %q, want %q", relInside, want)
	}

	if _, err := ResolveWithin(base, filepath.Join(base, "..", "escape.txt")); err == nil {
		t.Fatal("expected error for .. escape")
	}
	if _, err := ResolveWithin(base, filepath.Join(root, "outside.txt")); err == nil {
		t.Fatal("expected error for absolute escape")
	}
	if _, err := ResolveWithin(base, filepath.Join(root, "base-sibling", "x")); err == nil {
		t.Fatal("expected error for sibling prefix path")
	}
	if _, err := ResolveWithin(filepath.Join(root, "missing-base"), "x"); err == nil {
		t.Fatal("expected error for missing base")
	}

	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "linkout")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := ResolveWithin(base, filepath.Join(link, "sub", "new.txt")); err == nil {
		t.Fatal("expected error for symlink escape through existing parent")
	}
	if _, err := ResolveWithin(base, link); err == nil {
		t.Fatal("expected error for direct symlink escape")
	}
}

type zipEntry struct {
	name string
	data []byte
	mode fs.FileMode
}

func writeTestZip(t *testing.T, entries []zipEntry) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("write zip entry %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	p := filepath.Join(t.TempDir(), "archive.zip")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func patchCentralUncompressedSize(t *testing.T, zipPath string, entryIndex int, size uint32) {
	t.Helper()
	data, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	sig := []byte{'P', 'K', 0x01, 0x02}
	count := 0
	for i := 0; i+46 <= len(data); i++ {
		if !bytes.Equal(data[i:i+4], sig) {
			continue
		}
		if count == entryIndex {
			binary.LittleEndian.PutUint32(data[i+24:i+28], size)
			if err := os.WriteFile(zipPath, data, 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		count++
	}
	t.Fatalf("central directory entry %d not found", entryIndex)
}

func TestSafeUnzipValid(t *testing.T) {
	zipPath := writeTestZip(t, []zipEntry{
		{name: "dir/", mode: fs.ModeDir | 0o755},
		{name: "dir/a.txt", data: []byte("hello"), mode: 0o644},
		{name: "dir/sub/b.txt", data: []byte("world"), mode: 0o644},
		{name: "bin/run.sh", data: []byte("#!/bin/sh\n"), mode: 0o755},
	})
	dest := filepath.Join(t.TempDir(), "dest")
	if err := SafeUnzip(zipPath, dest, Limits{}); err != nil {
		t.Fatalf("SafeUnzip: %v", err)
	}

	for rel, want := range map[string]string{
		filepath.Join("dir", "a.txt"):        "hello",
		filepath.Join("dir", "sub", "b.txt"): "world",
		filepath.Join("bin", "run.sh"):       "#!/bin/sh\n",
	} {
		got, err := os.ReadFile(filepath.Join(dest, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", rel, got, want)
		}
	}
	info, err := os.Stat(filepath.Join(dest, "bin", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable bit on run.sh, perm = %o", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Join(dest, "dir"))
	if err != nil {
		t.Fatal(err)
	}
	if !dirInfo.IsDir() {
		t.Fatal("dir entry was not created as directory")
	}
}

func TestSafeUnzipRejectsUnsafeEntries(t *testing.T) {
	cases := []struct {
		name    string
		entries []zipEntry
		limits  Limits
		wantErr string
	}{
		{
			name:    "traversal dotdot",
			entries: []zipEntry{{name: "../evil.txt", data: []byte("x"), mode: 0o644}},
			wantErr: "..",
		},
		{
			name:    "traversal nested dotdot",
			entries: []zipEntry{{name: "dir/../../evil.txt", data: []byte("x"), mode: 0o644}},
			wantErr: "..",
		},
		{
			name:    "absolute path",
			entries: []zipEntry{{name: "/abs/evil.txt", data: []byte("x"), mode: 0o644}},
			wantErr: "absolute",
		},
		{
			name:    "backslash",
			entries: []zipEntry{{name: `dir\file.txt`, data: []byte("x"), mode: 0o644}},
			wantErr: "backslash",
		},
		{
			name:    "symlink entry",
			entries: []zipEntry{{name: "link", data: []byte("target"), mode: fs.ModeSymlink | 0o777}},
			wantErr: "symlink",
		},
		{
			name: "duplicate cleaned path",
			entries: []zipEntry{
				{name: "dir//file.txt", data: []byte("a"), mode: 0o644},
				{name: "dir/file.txt", data: []byte("b"), mode: 0o644},
			},
			wantErr: "duplicate",
		},
		{
			name: "too many entries",
			entries: []zipEntry{
				{name: "a.txt", data: []byte("a"), mode: 0o644},
				{name: "b.txt", data: []byte("b"), mode: 0o644},
				{name: "c.txt", data: []byte("c"), mode: 0o644},
			},
			limits:  Limits{MaxEntries: 2},
			wantErr: "entries",
		},
		{
			name:    "declared file oversize",
			entries: []zipEntry{{name: "big.txt", data: bytes.Repeat([]byte("x"), 4096), mode: 0o644}},
			limits:  Limits{MaxFileBytes: 1024, MaxBytes: 1 << 20},
			wantErr: "declared size",
		},
		{
			name: "declared total oversize",
			entries: []zipEntry{
				{name: "a.txt", data: bytes.Repeat([]byte("a"), 600), mode: 0o644},
				{name: "b.txt", data: bytes.Repeat([]byte("b"), 600), mode: 0o644},
			},
			limits:  Limits{MaxFileBytes: 1000, MaxBytes: 1000},
			wantErr: "declared total",
		},
		{
			// The central directory claims a tiny size while the stream expands
			// to 4096 bytes. Go's zip reader and our streaming byte-count guard
			// must both reject an entry that expands beyond the limit.
			name:    "actual file oversize",
			entries: []zipEntry{{name: "big.txt", data: bytes.Repeat([]byte("x"), 4096), mode: 0o644}},
			limits:  Limits{MaxFileBytes: 1024, MaxBytes: 1 << 20},
		},
		{
			name: "actual total oversize",
			entries: []zipEntry{
				{name: "a.txt", data: bytes.Repeat([]byte("a"), 600), mode: 0o644},
				{name: "b.txt", data: bytes.Repeat([]byte("b"), 600), mode: 0o644},
			},
			limits: Limits{MaxFileBytes: 1000, MaxBytes: 1000},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			zipPath := writeTestZip(t, tc.entries)
			switch tc.name {
			case "actual file oversize":
				patchCentralUncompressedSize(t, zipPath, 0, 1)
			case "actual total oversize":
				patchCentralUncompressedSize(t, zipPath, 0, 1)
				patchCentralUncompressedSize(t, zipPath, 1, 1)
			}
			dest := filepath.Join(t.TempDir(), "dest")
			err := SafeUnzip(zipPath, dest, tc.limits)
			if err == nil {
				t.Fatalf("expected error (want substring %q)", tc.wantErr)
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("unexpected file outside destination: %v", statErr)
			}
		})
	}
}

func TestSafeUnzipWindowsAbsoluteRejected(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-specific path syntax")
	}
	zipPath := writeTestZip(t, []zipEntry{{name: "C:/evil.txt", data: []byte("x"), mode: 0o644}})
	if err := SafeUnzip(zipPath, filepath.Join(t.TempDir(), "dest"), Limits{}); err == nil {
		t.Fatal("expected error for drive-qualified absolute path")
	}
}
