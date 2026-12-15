// Package validate provides shared input and path validation helpers.
package validate

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	safeNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	workshopPattern = regexp.MustCompile(`^\d{1,20}$`)
	kuIDPattern     = regexp.MustCompile(`^KU_[A-Za-z0-9_.-]{1,64}$`)
)

// SafeName reports whether s is a safe single path component (world ids, uuids,
// local mod directory names, etc). It rejects empty values, separators, parent
// references and shell-sensitive characters.
func SafeName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.Contains(s, "..") &&
		!strings.ContainsAny(s, `/\`) && safeNamePattern.MatchString(s)
}

// DisplayName reports whether s is a safe display-only world name. It is not
// used as a path component but still rejects separators and control characters.
func DisplayName(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 128 || strings.Contains(s, "..") {
		return false
	}
	if !utf8.ValidString(s) || strings.ContainsAny(s, "/\\\x00\r\n") {
		return false
	}
	return true
}

// WorkshopID reports whether s is a numeric Steam Workshop id.
func WorkshopID(s string) bool {
	return workshopPattern.MatchString(s)
}

// KuID reports whether s looks like a DST player KU id.
func KuID(s string) bool {
	return kuIDPattern.MatchString(s)
}

// BackupZipName reports whether name is a plain .zip file name without path
// separators or parent references. Backup display names may contain Unicode and
// spaces, so this intentionally does not use SafeName.
func BackupZipName(name string) bool {
	if name == "" || len(name) > 255 || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") || strings.ContainsAny(name, "\x00\r\n") {
		return false
	}
	return strings.EqualFold(filepath.Ext(name), ".zip")
}

// SafeJoin joins base and name, rejecting names that are not a single safe path
// component and ensuring the result stays directly inside base.
func SafeJoin(base, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", errors.New("非法的文件名")
	}
	cleanBase := filepath.Clean(base)
	joined := filepath.Join(cleanBase, name)
	if filepath.Dir(joined) != cleanBase {
		return "", errors.New("非法路径")
	}
	return joined, nil
}

// PathWithin reports whether target is inside base (or equal to base).
func PathWithin(base, target string) bool {
	cleanBase := filepath.Clean(base)
	cleanTarget := filepath.Clean(target)
	if cleanTarget == cleanBase {
		return true
	}
	return strings.HasPrefix(cleanTarget, cleanBase+string(os.PathSeparator))
}

// CleanZipEntry validates a zip entry name and returns its cleaned slash form.
func CleanZipEntry(name string) (string, error) {
	if name == "" {
		return "", errors.New("空的压缩包条目")
	}
	if strings.ContainsAny(name, "\\:\x00") {
		return "", errors.New("压缩包条目包含非法字符")
	}
	cleaned := filepath.ToSlash(filepath.Clean(name))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", errors.New("压缩包条目路径不允许")
	}
	return cleaned, nil
}
