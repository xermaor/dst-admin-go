package fsutil

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// CopyFile copies the regular file src to dst, creating missing parent
// directories with mode 0755. When perm is 0, the source file's permission
// bits are used; otherwise perm is applied. The destination is written
// atomically via a temporary file in the same directory.
func CopyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("fsutil: open source %q: %w", src, err)
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("fsutil: stat source %q: %w", src, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("fsutil: source %q is not a regular file", src)
	}

	mode := perm
	if mode == 0 {
		mode = info.Mode().Perm()
	}

	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("fsutil: create parent directory for %q: %w", dst, err)
	}

	tmp, err := os.CreateTemp(dir, ".fsutil-tmp-*")
	if err != nil {
		return fmt.Errorf("fsutil: create temp file for %q: %w", dst, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	if _, err := io.Copy(tmp, in); err != nil {
		cleanup()
		return fmt.Errorf("fsutil: copy %q to %q: %w", src, dst, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("fsutil: sync temp file for %q: %w", dst, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return fmt.Errorf("fsutil: chmod temp file for %q: %w", dst, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("fsutil: close temp file for %q: %w", dst, err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("fsutil: rename temp file to %q: %w", dst, err)
	}
	return nil
}

// CopyDir recursively copies the directory tree at src into dst. Directories
// are created with mode 0755, regular files retain their permission bits, and
// symbolic links are recreated with the same target. Missing destinations are
// created.
func CopyDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("fsutil: stat source directory %q: %w", src, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("fsutil: source %q is not a directory", src)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("fsutil: create destination directory %q: %w", dst, err)
	}

	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return fmt.Errorf("fsutil: resolve relative path for %q: %w", path, err)
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("fsutil: create directory %q: %w", target, err)
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return fmt.Errorf("fsutil: read symlink %q: %w", path, err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("fsutil: create parent directory for %q: %w", target, err)
			}
			_ = os.Remove(target)
			if err := os.Symlink(link, target); err != nil {
				return fmt.Errorf("fsutil: create symlink %q: %w", target, err)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("fsutil: unsupported file type at %q", path)
		}
		return CopyFile(path, target, 0)
	})
}
