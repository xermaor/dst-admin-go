package luajit

import (
	"archive/zip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	MaxArchiveBytes = 256 << 20
	MaxExtractBytes = 1 << 30
	MaxEntries      = 20000
)

var requiredFiles = []string{
	"modinfo.lua",
	"modmain.lua",
	"inject_server_only_mod.lua",
	"plugins/init.lua",
	"libInjector.so",
	"bin64/linux/lib64/libInjector.so",
	"plugins/plugin_core_vm/plugin_core_vm.so",
	"deps/liblua51DS.so",
}

var elfFiles = []string{
	"libInjector.so",
	"bin64/linux/lib64/libInjector.so",
	"plugins/plugin_core_vm/plugin_core_vm.so",
	"deps/liblua51DS.so",
}

var versionPattern = regexp.MustCompile(`(?m)^\s*version\s*=\s*["']([^"']+)["']`)

// ArchiveInfo describes a validated LuaJIT2 package archive.
type ArchiveInfo struct {
	Version  string
	Revision string
	Channel  string
	Root     string
	Files    []string
}

type buildMetadata struct {
	Distribution string `json:"distribution"`
	Revision     string `json:"revision"`
}

// ValidateArchive validates a LuaJIT2 package ZIP archive by unpacking it into
// a temporary directory and removing that directory afterwards.
func ValidateArchive(zipPath string) (ArchiveInfo, error) {
	tmpDir, err := os.MkdirTemp("", "luajit-validate-*")
	if err != nil {
		return ArchiveInfo{}, fmt.Errorf("create validation dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	return unpackArchive(zipPath, tmpDir)
}

// UnpackArchive validates and extracts a LuaJIT2 package ZIP archive into
// destDir.
func UnpackArchive(zipPath, destDir string) (ArchiveInfo, error) {
	if strings.TrimSpace(destDir) == "" {
		return ArchiveInfo{}, fmt.Errorf("%w: empty destination directory", ErrInvalidPackage)
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return ArchiveInfo{}, fmt.Errorf("create destination directory: %w", err)
	}
	return unpackArchive(zipPath, destDir)
}

func normalizeArchiveEntry(raw string) (string, bool, error) {
	if raw == "" {
		return "", false, fmt.Errorf("%w: empty archive entry name", ErrInvalidPackage)
	}
	if strings.ContainsRune(raw, 0) {
		return "", false, fmt.Errorf("%w: archive entry contains NUL byte", ErrInvalidPackage)
	}
	if strings.Contains(raw, "\\") {
		return "", false, fmt.Errorf("%w: archive entry contains backslash: %q", ErrInvalidPackage, raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", false, fmt.Errorf("%w: archive entry is absolute: %q", ErrInvalidPackage, raw)
	}
	if len(raw) >= 2 && raw[1] == ':' {
		c := raw[0]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return "", false, fmt.Errorf("%w: archive entry has drive prefix: %q", ErrInvalidPackage, raw)
		}
	}
	isDir := strings.HasSuffix(raw, "/")
	name := raw
	if strings.HasPrefix(name, "Mod/") {
		name = strings.TrimPrefix(name, "Mod/")
	}
	if isDir && name == "" {
		return "", true, nil
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", false, fmt.Errorf("%w: archive entry contains path traversal: %q", ErrInvalidPackage, raw)
		}
	}
	cleaned := path.Clean(name)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", false, fmt.Errorf("%w: archive entry escapes package root: %q", ErrInvalidPackage, raw)
	}
	return cleaned, isDir, nil
}

func unpackArchive(zipPath, destDir string) (ArchiveInfo, error) {
	stat, err := os.Stat(zipPath)
	if err != nil {
		return ArchiveInfo{}, fmt.Errorf("%w: stat archive: %v", ErrInvalidPackage, err)
	}
	if !stat.Mode().IsRegular() {
		return ArchiveInfo{}, fmt.Errorf("%w: archive is not a regular file", ErrInvalidPackage)
	}
	if stat.Size() <= 0 {
		return ArchiveInfo{}, fmt.Errorf("%w: archive is empty", ErrInvalidPackage)
	}
	if stat.Size() > MaxArchiveBytes {
		return ArchiveInfo{}, fmt.Errorf("%w: archive exceeds %d bytes", ErrInvalidPackage, MaxArchiveBytes)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return ArchiveInfo{}, fmt.Errorf("%w: open zip: %v", ErrInvalidPackage, err)
	}
	defer zr.Close()

	if len(zr.File) < 1 || len(zr.File) > MaxEntries {
		return ArchiveInfo{}, fmt.Errorf("%w: archive has %d entries (allowed 1..%d)", ErrInvalidPackage, len(zr.File), MaxEntries)
	}

	seen := make(map[string]struct{}, len(zr.File))
	entries := make([]*zip.File, 0, len(zr.File))
	var declaredTotal uint64
	for _, f := range zr.File {
		cleaned, isDir, err := normalizeArchiveEntry(f.Name)
		if err != nil {
			return ArchiveInfo{}, err
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return ArchiveInfo{}, fmt.Errorf("%w: archive entry is a symlink: %q", ErrInvalidPackage, f.Name)
		}
		if cleaned == "" {
			if isDir {
				continue
			}
			return ArchiveInfo{}, fmt.Errorf("%w: invalid archive entry: %q", ErrInvalidPackage, f.Name)
		}
		if isDir {
			if mode != 0 && !mode.IsDir() {
				return ArchiveInfo{}, fmt.Errorf("%w: archive entry has invalid directory mode: %q", ErrInvalidPackage, f.Name)
			}
			continue
		}
		if mode != 0 && !mode.IsRegular() {
			return ArchiveInfo{}, fmt.Errorf("%w: archive entry is not a regular file: %q", ErrInvalidPackage, f.Name)
		}
		if _, exists := seen[cleaned]; exists {
			return ArchiveInfo{}, fmt.Errorf("%w: duplicate archive entry: %q", ErrInvalidPackage, cleaned)
		}
		seen[cleaned] = struct{}{}
		size := f.UncompressedSize64
		if size > MaxExtractBytes || declaredTotal > MaxExtractBytes-size {
			return ArchiveInfo{}, fmt.Errorf("%w: archive expands beyond %d bytes", ErrInvalidPackage, MaxExtractBytes)
		}
		declaredTotal += size
		entries = append(entries, f)
	}

	files := make([]string, 0, len(entries))
	requiredSet := make(map[string]struct{}, len(requiredFiles))
	for _, name := range requiredFiles {
		requiredSet[name] = struct{}{}
	}
	var extractedTotal int64
	cleanDest := filepath.Clean(destDir)

	for _, f := range entries {
		cleaned, _, err := normalizeArchiveEntry(f.Name)
		if err != nil {
			return ArchiveInfo{}, err
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(cleaned))
		rel, err := filepath.Rel(cleanDest, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return ArchiveInfo{}, fmt.Errorf("%w: archive entry escapes destination: %q", ErrInvalidPackage, f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return ArchiveInfo{}, fmt.Errorf("create directory for %q: %w", cleaned, err)
		}
		rc, err := f.Open()
		if err != nil {
			return ArchiveInfo{}, fmt.Errorf("%w: open archive entry %q: %v", ErrInvalidPackage, f.Name, err)
		}
		mode := os.FileMode(0644)
		if f.Mode()&0111 != 0 {
			mode = 0755
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return ArchiveInfo{}, fmt.Errorf("create extracted file %q: %w", cleaned, err)
		}
		remaining := MaxExtractBytes - extractedTotal
		written, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
		rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return ArchiveInfo{}, fmt.Errorf("%w: extract %q: %v", ErrInvalidPackage, cleaned, copyErr)
		}
		if closeErr != nil {
			return ArchiveInfo{}, fmt.Errorf("close extracted file %q: %w", cleaned, closeErr)
		}
		if written > remaining {
			return ArchiveInfo{}, fmt.Errorf("%w: archive expands beyond %d bytes", ErrInvalidPackage, MaxExtractBytes)
		}
		extractedTotal += written
		if uint64(written) != f.UncompressedSize64 {
			return ArchiveInfo{}, fmt.Errorf("%w: entry %q size mismatch", ErrInvalidPackage, cleaned)
		}
		files = append(files, cleaned)
	}

	fileSet := make(map[string]struct{}, len(files))
	for _, name := range files {
		fileSet[name] = struct{}{}
	}
	for _, name := range requiredFiles {
		if _, ok := fileSet[name]; !ok {
			return ArchiveInfo{}, fmt.Errorf("%w: missing required file %s", ErrInvalidPackage, name)
		}
	}
	for _, name := range elfFiles {
		if err := validateELF(filepath.Join(cleanDest, filepath.FromSlash(name))); err != nil {
			return ArchiveInfo{}, fmt.Errorf("%w: %s: %v", ErrInvalidPackage, name, err)
		}
	}

	modInfo, err := os.ReadFile(filepath.Join(cleanDest, "modinfo.lua"))
	if err != nil {
		return ArchiveInfo{}, fmt.Errorf("%w: read modinfo.lua: %v", ErrInvalidPackage, err)
	}
	match := versionPattern.FindSubmatch(modInfo)
	if len(match) < 2 || strings.TrimSpace(string(match[1])) == "" {
		return ArchiveInfo{}, fmt.Errorf("%w: modinfo.lua does not declare a version", ErrInvalidPackage)
	}
	version := strings.TrimSpace(string(match[1]))

	channel := ChannelUpstream
	revision := ""
	buildPath := filepath.Join(cleanDest, "dst_admin_build.json")
	if data, err := os.ReadFile(buildPath); err == nil {
		var build buildMetadata
		if err := json.Unmarshal(data, &build); err != nil {
			return ArchiveInfo{}, fmt.Errorf("%w: parse dst_admin_build.json: %v", ErrInvalidPackage, err)
		}
		revision = strings.TrimSpace(build.Revision)
		if strings.EqualFold(strings.TrimSpace(build.Distribution), ChannelCompatibility) {
			channel = ChannelCompatibility
		}
	} else if !os.IsNotExist(err) {
		return ArchiveInfo{}, fmt.Errorf("%w: read dst_admin_build.json: %v", ErrInvalidPackage, err)
	}

	sort.Strings(files)
	return ArchiveInfo{
		Version:  version,
		Revision: revision,
		Channel:  channel,
		Root:     cleanDest,
		Files:    files,
	}, nil
}

func validateELF(filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [64]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return fmt.Errorf("ELF header is missing or truncated: %v", err)
	}
	if header[0] != 0x7f || header[1] != 'E' || header[2] != 'L' || header[3] != 'F' {
		return fmt.Errorf("not an ELF file")
	}
	if header[4] != 2 { // ELFCLASS64
		return fmt.Errorf("ELF is not 64-bit")
	}
	if header[5] != 1 { // ELFDATA2LSB
		return fmt.Errorf("ELF is not little-endian")
	}
	elfType := binary.LittleEndian.Uint16(header[16:18])
	if elfType != 3 { // ET_DYN
		return fmt.Errorf("ELF type is %d, want ET_DYN", elfType)
	}
	machine := binary.LittleEndian.Uint16(header[18:20])
	if machine != 62 { // EM_X86_64
		return fmt.Errorf("ELF machine is %d, want x86-64", machine)
	}
	return nil
}
