package fsutil

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// AtomicWriteFile writes data to path atomically by writing to a temporary
// file in the same directory, syncing it, and renaming it over the target.
//
// The parent directory is created with mode 0755 when missing. When perm is 0
// the existing file's permission bits are preserved (or 0644 when the file
// does not exist); otherwise perm is applied.
func AtomicWriteFile(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("fsutil: create parent directory for %q: %w", path, err)
	}

	mode := perm
	if mode == 0 {
		mode = 0o644
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			mode = info.Mode().Perm()
		}
	}

	tmp, err := os.CreateTemp(dir, ".fsutil-tmp-*")
	if err != nil {
		return fmt.Errorf("fsutil: create temp file for %q: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("fsutil: write temp file for %q: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("fsutil: sync temp file for %q: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("fsutil: chmod temp file for %q: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("fsutil: close temp file for %q: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("fsutil: rename temp file to %q: %w", path, err)
	}
	return nil
}
