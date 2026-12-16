package fsutil

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	defaultMaxBytes     int64 = 1 << 30
	defaultMaxEntries         = 20000
	defaultMaxFileBytes int64 = 1 << 30
)

// Limits bounds the resources consumed while extracting an archive. Zero
// values select defaults: 1 GiB total uncompressed, 20000 entries, and 1 GiB
// per file.
type Limits struct {
	MaxBytes     int64
	MaxEntries   int
	MaxFileBytes int64
}

func (l Limits) withDefaults() Limits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = defaultMaxBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = defaultMaxEntries
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = defaultMaxFileBytes
	}
	return l
}

// ResolveWithin resolves target relative to base and verifies that the final
// path stays inside base. base must exist; it is resolved through symlinks.
// target does not need to exist: the nearest existing ancestor is resolved
// through symlinks and the remaining components are appended literally.
//
// A relative target is interpreted relative to base.
func ResolveWithin(base, target string) (string, error) {
	if base == "" {
		return "", fmt.Errorf("fsutil: base path is empty")
	}
	if target == "" {
		return "", fmt.Errorf("fsutil: target path is empty")
	}
	if strings.ContainsRune(target, '\x00') {
		return "", fmt.Errorf("fsutil: target path contains NUL")
	}

	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("fsutil: absolutize base %q: %w", base, err)
	}
	baseReal, err := filepath.EvalSymlinks(baseAbs)
	if err != nil {
		return "", fmt.Errorf("fsutil: resolve base %q: %w", base, err)
	}

	clean := filepath.Clean(target)
	if !filepath.IsAbs(clean) {
		clean = filepath.Join(baseReal, clean)
	}
	resolved, err := resolveExistingPrefix(clean)
	if err != nil {
		return "", fmt.Errorf("fsutil: resolve target %q: %w", target, err)
	}

	rel, err := filepath.Rel(baseReal, resolved)
	if err != nil {
		return "", fmt.Errorf("fsutil: compare target %q with base %q: %w", target, base, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("fsutil: path %q escapes base %q", target, base)
	}
	return resolved, nil
}

// resolveExistingPrefix evaluates symlinks on the longest existing prefix of
// path and appends the non-existing remainder unchanged.
func resolveExistingPrefix(p string) (string, error) {
	cur := p
	var remainder []string
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(remainder) - 1; i >= 0; i-- {
				real = filepath.Join(real, remainder[i])
			}
			return filepath.Clean(real), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		remainder = append(remainder, filepath.Base(cur))
		cur = parent
	}
}

// SafeUnzip extracts the archive at zipPath into destDir, enforcing the
// supplied limits. Entries with absolute paths, ".." components, backslashes,
// NUL bytes, duplicate cleaned paths, symlinks, or irregular file types are
// rejected, as are archives whose entry count or sizes exceed the limits.
func SafeUnzip(zipPath, destDir string, limits Limits) error {
	if destDir == "" {
		return fmt.Errorf("fsutil: destination directory is empty")
	}
	limits = limits.withDefaults()

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("fsutil: open zip %q: %w", zipPath, err)
	}
	defer zr.Close()

	if len(zr.File) > limits.MaxEntries {
		return fmt.Errorf("fsutil: archive has %d entries, limit %d", len(zr.File), limits.MaxEntries)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("fsutil: create destination directory %q: %w", destDir, err)
	}
	base, err := filepath.Abs(destDir)
	if err != nil {
		return fmt.Errorf("fsutil: absolutize destination directory %q: %w", destDir, err)
	}

	seen := make(map[string]struct{}, len(zr.File))
	var declaredTotal, actualTotal int64
	for _, f := range zr.File {
		if err := extractZipEntry(f, base, limits, seen, &declaredTotal, &actualTotal); err != nil {
			return fmt.Errorf("fsutil: extract %q: %w", f.Name, err)
		}
	}
	return nil
}

func extractZipEntry(f *zip.File, base string, limits Limits, seen map[string]struct{}, declaredTotal, actualTotal *int64) error {
	name := f.Name
	if name == "" {
		return fmt.Errorf("empty entry name")
	}
	if strings.ContainsRune(name, '\x00') {
		return fmt.Errorf("entry name contains NUL byte")
	}
	if strings.ContainsRune(name, '\\') {
		return fmt.Errorf("entry name contains backslash")
	}
	if strings.HasPrefix(name, "/") || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return fmt.Errorf("absolute entry path")
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return fmt.Errorf("entry path contains '..'")
		}
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("invalid entry path")
	}

	key := clean
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	if _, dup := seen[key]; dup {
		return fmt.Errorf("duplicate entry path %q", clean)
	}
	seen[key] = struct{}{}

	mode := f.Mode()
	if mode&fs.ModeSymlink != 0 {
		return fmt.Errorf("symlink entries are not allowed")
	}
	isDir := strings.HasSuffix(name, "/") || mode.IsDir()
	if !isDir && !mode.IsRegular() {
		return fmt.Errorf("irregular entry type %s", mode.Type())
	}

	if f.UncompressedSize64 > math.MaxInt64 {
		return fmt.Errorf("declared size %d overflows", f.UncompressedSize64)
	}
	size := int64(f.UncompressedSize64)
	if size > limits.MaxFileBytes {
		return fmt.Errorf("declared size %d exceeds max file size %d", size, limits.MaxFileBytes)
	}
	*declaredTotal += size
	if *declaredTotal > limits.MaxBytes {
		return fmt.Errorf("declared total size exceeds max total %d", limits.MaxBytes)
	}

	target := filepath.Join(base, filepath.FromSlash(clean))
	resolved, err := ResolveWithin(base, target)
	if err != nil {
		return err
	}
	if isDir {
		if err := os.MkdirAll(resolved, 0o755); err != nil {
			return fmt.Errorf("create directory: %w", err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return fmt.Errorf("create parent directory: %w", err)
	}

	perm := fs.FileMode(0o644)
	if mode.Perm()&0o111 != 0 {
		perm = 0o755
	}

	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("open entry: %w", err)
	}
	defer rc.Close()

	allowed := limits.MaxFileBytes
	if remaining := limits.MaxBytes - *actualTotal; remaining < allowed {
		allowed = remaining
	}
	if allowed < 0 {
		allowed = 0
	}

	out, err := os.OpenFile(resolved, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, allowed+1))
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("write file: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close file: %w", closeErr)
	}
	if n > allowed {
		if allowed == limits.MaxFileBytes {
			return fmt.Errorf("actual size exceeds max file size %d", limits.MaxFileBytes)
		}
		return fmt.Errorf("actual total size exceeds max total %d", limits.MaxBytes)
	}
	*actualTotal += n
	return nil
}
