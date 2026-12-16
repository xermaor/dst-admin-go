package luajit

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

type testZipEntry struct {
	Name string
	Data []byte
	Mode os.FileMode
}

func fakeELFHeader() []byte {
	h := make([]byte, 64)
	copy(h[0:4], []byte{0x7f, 'E', 'L', 'F'})
	h[4] = 2                                    // ELFCLASS64
	h[5] = 1                                    // ELFDATA2LSB
	h[6] = 1                                    // EV_CURRENT
	binary.LittleEndian.PutUint16(h[16:18], 3)  // ET_DYN
	binary.LittleEndian.PutUint16(h[18:20], 62) // EM_X86_64
	binary.LittleEndian.PutUint32(h[20:24], 1)  // EV_CURRENT
	return h
}

func basePackageFiles() map[string][]byte {
	return map[string][]byte{
		"modinfo.lua":                              []byte("name = \"LuaJIT2\"\nversion = \"3.4.3\"\ndescription = \"test\"\n"),
		"modmain.lua":                              []byte("-- modmain\n"),
		"inject_server_only_mod.lua":               []byte("-- inject\n"),
		"plugins/init.lua":                         []byte("-- plugins init\n"),
		"libInjector.so":                           fakeELFHeader(),
		"bin64/linux/lib64/libInjector.so":         fakeELFHeader(),
		"plugins/plugin_core_vm/plugin_core_vm.so": fakeELFHeader(),
		"deps/liblua51DS.so":                       fakeELFHeader(),
	}
}

func entriesFromFiles(files map[string][]byte, prefix string) []testZipEntry {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]testZipEntry, 0, len(names)+2)
	if prefix != "" {
		entries = append(entries, testZipEntry{Name: prefix, Mode: os.ModeDir | 0755})
	}
	for _, name := range names {
		entries = append(entries, testZipEntry{Name: prefix + name, Data: files[name], Mode: 0644})
	}
	return entries
}

func zipBytes(t *testing.T, entries []testZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.Name, Method: zip.Deflate}
		mode := entry.Mode
		if mode == 0 {
			mode = 0644
		}
		header.SetMode(mode)
		w, err := zw.CreateHeader(header)
		if err != nil {
			t.Fatalf("create zip entry %q: %v", entry.Name, err)
		}
		if len(entry.Data) > 0 {
			if _, err := w.Write(entry.Data); err != nil {
				t.Fatalf("write zip entry %q: %v", entry.Name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func writeZipFile(t *testing.T, entries []testZipEntry) string {
	t.Helper()
	data := zipBytes(t, entries)
	path := filepath.Join(t.TempDir(), "package.zip")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("write zip file: %v", err)
	}
	return path
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validPackageZip(t *testing.T) ([]byte, string) {
	t.Helper()
	data := zipBytes(t, entriesFromFiles(basePackageFiles(), "Mod/"))
	return data, sha256Hex(data)
}

func fakeSHA(suffix string) string {
	suffix = strings.ToLower(suffix)
	if len(suffix) > 64 {
		suffix = suffix[:64]
	}
	return strings.Repeat("0", 64-len(suffix)) + suffix
}

func TestValidateAndUnpackArchive(t *testing.T) {
	files := basePackageFiles()
	files["dst_admin_build.json"] = []byte(`{"distribution":"compatibility","revision":"abc123-debian12"}`)
	files["scripts/helper.sh"] = []byte("#!/bin/sh\necho hi\n")
	entries := entriesFromFiles(files, "Mod/")
	for i := range entries {
		if entries[i].Name == "Mod/scripts/helper.sh" {
			entries[i].Mode = 0755
		}
	}

	zipPath := writeZipFile(t, entries)
	info, err := ValidateArchive(zipPath)
	if err != nil {
		t.Fatalf("ValidateArchive: %v", err)
	}
	if info.Version != "3.4.3" {
		t.Fatalf("version = %q, want 3.4.3", info.Version)
	}
	if info.Revision != "abc123-debian12" {
		t.Fatalf("revision = %q", info.Revision)
	}
	if info.Channel != ChannelCompatibility {
		t.Fatalf("channel = %q, want compatibility", info.Channel)
	}
	if info.Root == "" {
		t.Fatal("expected temp root")
	}
	if _, err := os.Stat(info.Root); !os.IsNotExist(err) {
		t.Fatalf("validation temp dir was not removed: %v", err)
	}
	for _, required := range requiredFiles {
		if _, ok := findString(info.Files, required); !ok {
			t.Fatalf("required file %q missing from files list", required)
		}
	}

	dest := filepath.Join(t.TempDir(), "unpacked")
	unpacked, err := UnpackArchive(zipPath, dest)
	if err != nil {
		t.Fatalf("UnpackArchive: %v", err)
	}
	if unpacked.Root != filepath.Clean(dest) {
		t.Fatalf("root = %q, want %q", unpacked.Root, filepath.Clean(dest))
	}
	data, err := os.ReadFile(filepath.Join(dest, "modinfo.lua"))
	if err != nil || !strings.Contains(string(data), "3.4.3") {
		t.Fatalf("extracted modinfo.lua: %v %q", err, data)
	}
	if _, err := os.Stat(filepath.Join(dest, "Mod")); !os.IsNotExist(err) {
		t.Fatalf("Mod/ prefix should be stripped")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dest, "scripts", "helper.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0111 == 0 {
			t.Fatalf("executable mode not preserved: %v", info.Mode())
		}
		info, err = os.Stat(filepath.Join(dest, "modmain.lua"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0111 != 0 {
			t.Fatalf("non-executable file got execute bits: %v", info.Mode())
		}
	}
}

func findString(list []string, needle string) (int, bool) {
	for i, item := range list {
		if item == needle {
			return i, true
		}
	}
	return -1, false
}

func mutateFiles(fn func(map[string][]byte)) []testZipEntry {
	files := basePackageFiles()
	fn(files)
	return entriesFromFiles(files, "")
}

func TestValidateArchiveRejections(t *testing.T) {
	baseFiles := basePackageFiles()
	without := func(name string) []testZipEntry {
		return mutateFiles(func(files map[string][]byte) { delete(files, name) })
	}
	badELF := func(mutate func([]byte)) []testZipEntry {
		return mutateFiles(func(files map[string][]byte) {
			h := fakeELFHeader()
			mutate(h)
			files["libInjector.so"] = h
		})
	}

	cases := []struct {
		name    string
		entries []testZipEntry
	}{
		{"missing required file", without("modmain.lua")},
		{"missing version", mutateFiles(func(files map[string][]byte) {
			files["modinfo.lua"] = []byte("name = \"LuaJIT2\"\n")
		})},
		{"malformed build json", mutateFiles(func(files map[string][]byte) {
			files["dst_admin_build.json"] = []byte("{bad")
		})},
		{"not ELF", mutateFiles(func(files map[string][]byte) { files["libInjector.so"] = []byte("not an elf") })},
		{"truncated ELF", mutateFiles(func(files map[string][]byte) { files["libInjector.so"] = fakeELFHeader()[:32] })},
		{"ELF32", badELF(func(h []byte) { h[4] = 1 })},
		{"ELF big endian", badELF(func(h []byte) { h[5] = 2 })},
		{"ELF exec type", badELF(func(h []byte) { binary.LittleEndian.PutUint16(h[16:18], 2) })},
		{"ELF wrong machine", badELF(func(h []byte) { binary.LittleEndian.PutUint16(h[18:20], 3) })},
		{"path traversal", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "../evil.txt", Data: []byte("x"), Mode: 0644})},
		{"Mod traversal", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "Mod/../evil.txt", Data: []byte("x"), Mode: 0644})},
		{"absolute path", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "/etc/evil", Data: []byte("x"), Mode: 0644})},
		{"drive path", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "C:/evil", Data: []byte("x"), Mode: 0644})},
		{"backslash", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "dir\\evil", Data: []byte("x"), Mode: 0644})},
		{"duplicate after Mod strip", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "Mod/modmain.lua", Data: []byte("dup"), Mode: 0644})},
		{"symlink", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "link", Data: []byte("modmain.lua"), Mode: os.ModeSymlink | 0777})},
		{"irregular mode", append(entriesFromFiles(baseFiles, ""), testZipEntry{Name: "fifo", Mode: os.ModeNamedPipe | 0600})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			zipPath := writeZipFile(t, tc.entries)
			if _, err := ValidateArchive(zipPath); !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("ValidateArchive error = %v, want ErrInvalidPackage", err)
			}
		})
	}
}

func TestValidateArchiveEntryCount(t *testing.T) {
	if _, err := ValidateArchive(writeZipFileBytes(t, zipBytes(t, nil))); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("empty archive error = %v, want ErrInvalidPackage", err)
	}
	entries := entriesFromFiles(basePackageFiles(), "")
	for i := len(entries); i <= MaxEntries; i++ {
		entries = append(entries, testZipEntry{Name: fmt.Sprintf("extra/%05d.txt", i), Data: []byte("x"), Mode: 0644})
	}
	if _, err := ValidateArchive(writeZipFileBytes(t, zipBytes(t, entries))); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("too many entries error = %v, want ErrInvalidPackage", err)
	}
}

func writeZipFileBytes(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.zip")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
