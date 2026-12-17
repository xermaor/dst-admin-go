package luajit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dst-admin-go/internal/platform/fsutil"
)

type txEntry struct {
	Path       string `json:"path"`
	Existed    bool   `json:"existed"`
	BackupPath string `json:"backupPath"`
	IsDir      bool   `json:"isDir"`
}

type journal struct {
	Index     string    `json:"index"`
	Entries   []txEntry `json:"entries"`
	Committed bool      `json:"committed"`
}

// Transaction tracks a set of installation target paths that may be rolled
// back to their pre-transaction state.
type Transaction struct {
	root        string
	dir         string
	journalPath string
	entries     []txEntry
}

func resolveRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("luajit: empty installation root")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("luajit: resolve installation root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("luajit: resolve installation root %q: %w", abs, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("luajit: installation root %q is not a directory", resolved)
	}
	return resolved, nil
}

func splitSafeRelative(relPath string) ([]string, error) {
	if strings.TrimSpace(relPath) == "" {
		return nil, fmt.Errorf("%w: empty target path", ErrInvalidPackage)
	}
	if strings.ContainsRune(relPath, 0) {
		return nil, fmt.Errorf("%w: target path contains NUL", ErrInvalidPackage)
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, "\\") {
		return nil, fmt.Errorf("%w: target path must be relative: %q", ErrInvalidPackage, relPath)
	}
	if filepath.VolumeName(relPath) != "" || (len(relPath) >= 2 && relPath[1] == ':') {
		return nil, fmt.Errorf("%w: target path has drive prefix: %q", ErrInvalidPackage, relPath)
	}
	normalized := strings.ReplaceAll(relPath, "\\", "/")
	rawParts := strings.Split(normalized, "/")
	parts := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" || part == "." || part == ".." {
			return nil, fmt.Errorf("%w: unsafe target path: %q", ErrInvalidPackage, relPath)
		}
		if strings.Contains(part, ":") {
			return nil, fmt.Errorf("%w: unsafe target path: %q", ErrInvalidPackage, relPath)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: empty target path", ErrInvalidPackage)
	}
	return parts, nil
}

func normalizedRelative(parts []string) string {
	return strings.Join(parts, "/")
}

// safeParent validates relPath is inside root, contains no traversal, and does
// not traverse or end at a symbolic link. It returns the absolute path and the
// cleaned relative slash path.
func safeParent(root, relPath string) (string, string, error) {
	resolvedRoot, err := resolveRoot(root)
	if err != nil {
		return "", "", err
	}
	parts, err := splitSafeRelative(relPath)
	if err != nil {
		return "", "", err
	}
	// Refuse to operate on the transaction metadata directory itself.
	if parts[0] == transactionDirName {
		return "", "", fmt.Errorf("%w: target path is inside transaction directory: %q", ErrInvalidPackage, relPath)
	}
	current := resolvedRoot
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, fs.ErrNotExist) {
			break
		}
		if statErr != nil {
			return "", "", fmt.Errorf("luajit: inspect %q: %w", current, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: path contains symbolic link: %q", ErrInvalidPackage, relPath)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", "", fmt.Errorf("%w: parent path is not a directory: %q", ErrInvalidPackage, relPath)
		}
	}
	return filepath.Join(resolvedRoot, filepath.FromSlash(strings.Join(parts, "/"))), normalizedRelative(parts), nil
}

// SafeWrite atomically writes data to relPath below root after validating the
// path stays within root and does not traverse symbolic links.
func SafeWrite(root, relPath string, data []byte, perm fs.FileMode) error {
	target, _, err := safeParent(root, relPath)
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(target, data, perm)
}

// BeginTransaction snapshots the existing state of every target path into a
// transaction directory below root and writes an atomic journal before any
// target is modified.
func BeginTransaction(root string, targetRelPaths []string) (*Transaction, error) {
	resolvedRoot, err := resolveRoot(root)
	if err != nil {
		return nil, err
	}
	type target struct {
		abs string
		rel string
	}
	targets := make([]target, 0, len(targetRelPaths))
	seen := make(map[string]struct{}, len(targetRelPaths))
	for _, relPath := range targetRelPaths {
		abs, cleanRel, err := safeParent(resolvedRoot, relPath)
		if err != nil {
			return nil, err
		}
		if _, exists := seen[cleanRel]; exists {
			return nil, fmt.Errorf("%w: duplicate transaction target: %q", ErrInvalidPackage, relPath)
		}
		seen[cleanRel] = struct{}{}
		targets = append(targets, target{abs: abs, rel: cleanRel})
	}

	txRoot := filepath.Join(resolvedRoot, transactionDirName)
	if err := os.MkdirAll(txRoot, 0o700); err != nil {
		return nil, fmt.Errorf("luajit: create transaction directory: %w", err)
	}
	if info, err := os.Lstat(txRoot); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: transaction directory is a symbolic link", ErrInvalidPackage)
	}

	baseIndex := fmt.Sprintf("%d", time.Now().UnixNano())
	index := baseIndex
	var txDir string
	for attempt := range 100 {
		if attempt > 0 {
			index = fmt.Sprintf("%s-%d", baseIndex, attempt)
		}
		txDir = filepath.Join(txRoot, index)
		if err := os.Mkdir(txDir, 0o700); err == nil {
			break
		} else if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("luajit: create transaction index: %w", err)
		}
		txDir = ""
	}
	if txDir == "" {
		return nil, errors.New("luajit: unable to allocate transaction index")
	}

	entries := make([]txEntry, 0, len(targets))
	cleanup := func() {
		_ = os.RemoveAll(txDir)
		_ = os.Remove(txRoot)
	}
	for i, tgt := range targets {
		entry := txEntry{Path: tgt.rel}
		info, statErr := os.Lstat(tgt.abs)
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			entries = append(entries, entry)
			continue
		case statErr != nil:
			cleanup()
			return nil, fmt.Errorf("luajit: inspect transaction target %q: %w", tgt.rel, statErr)
		case info.Mode()&os.ModeSymlink != 0:
			cleanup()
			return nil, fmt.Errorf("%w: transaction target is a symbolic link: %q", ErrInvalidPackage, tgt.rel)
		}
		backupRel := fmt.Sprintf("backup/%d", i)
		backupAbs := filepath.Join(txDir, filepath.FromSlash(backupRel))
		entry.Existed = true
		entry.IsDir = info.IsDir()
		if info.IsDir() {
			if err := fsutil.CopyDir(tgt.abs, backupAbs); err != nil {
				cleanup()
				return nil, fmt.Errorf("luajit: backup directory %q: %w", tgt.rel, err)
			}
		} else if info.Mode().IsRegular() {
			if err := fsutil.CopyFile(tgt.abs, backupAbs, 0); err != nil {
				cleanup()
				return nil, fmt.Errorf("luajit: backup file %q: %w", tgt.rel, err)
			}
		} else {
			cleanup()
			return nil, fmt.Errorf("luajit: unsupported transaction target type: %q", tgt.rel)
		}
		entry.BackupPath = backupRel
		entries = append(entries, entry)
	}

	tx := &Transaction{
		root:        resolvedRoot,
		dir:         txDir,
		journalPath: filepath.Join(txDir, "journal.json"),
		entries:     entries,
	}
	if err := tx.writeJournal(false); err != nil {
		cleanup()
		return nil, err
	}
	return tx, nil
}

func (t *Transaction) writeJournal(committed bool) error {
	if t == nil {
		return errors.New("luajit: nil transaction")
	}
	j := journal{
		Index:     filepath.Base(t.dir),
		Entries:   t.entries,
		Committed: committed,
	}
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return fmt.Errorf("luajit: encode transaction journal: %w", err)
	}
	if err := fsutil.AtomicWriteFile(t.journalPath, data, 0o600); err != nil {
		return fmt.Errorf("luajit: write transaction journal: %w", err)
	}
	return nil
}

// Commit marks the transaction complete and removes its backup directory.
func (t *Transaction) Commit() error {
	if t == nil {
		return nil
	}
	if err := t.writeJournal(true); err != nil {
		return err
	}
	if err := os.RemoveAll(t.dir); err != nil {
		return fmt.Errorf("luajit: remove transaction directory: %w", err)
	}
	_ = os.Remove(filepath.Dir(t.dir))
	return nil
}

// Rollback restores targets in reverse order. On failure the backup and
// journal are preserved for recovery and the failing path is reported.
func (t *Transaction) Rollback() error {
	if t == nil {
		return nil
	}
	for i := len(t.entries) - 1; i >= 0; i-- {
		entry := t.entries[i]
		if err := t.rollbackEntry(entry); err != nil {
			return fmt.Errorf("luajit: rollback failed for %q: %w", entry.Path, err)
		}
	}
	if err := os.RemoveAll(t.dir); err != nil {
		return fmt.Errorf("luajit: remove transaction directory after rollback: %w", err)
	}
	_ = os.Remove(filepath.Dir(t.dir))
	return nil
}

func (t *Transaction) rollbackEntry(entry txEntry) error {
	target, _, err := safeParent(t.root, entry.Path)
	if err != nil {
		return err
	}
	info, statErr := os.Lstat(target)
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to remove symbolic link at target %q", entry.Path)
		}
		if info.IsDir() {
			if err := os.RemoveAll(target); err != nil {
				return err
			}
		} else {
			if err := os.Remove(target); err != nil {
				return err
			}
		}
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}

	if !entry.Existed {
		return nil
	}
	backup, err := t.backupAbs(entry.BackupPath)
	if err != nil {
		return err
	}
	backupInfo, err := os.Lstat(backup)
	if err != nil {
		return fmt.Errorf("backup missing: %w", err)
	}
	if backupInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("backup path %q is a symbolic link", entry.BackupPath)
	}
	if backupInfo.IsDir() || entry.IsDir {
		if err := fsutil.CopyDir(backup, target); err != nil {
			return err
		}
	} else {
		if err := fsutil.CopyFile(backup, target, 0); err != nil {
			return err
		}
	}
	return nil
}

func (t *Transaction) backupAbs(rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", errors.New("missing backup path")
	}
	parts, err := splitSafeRelative(rel)
	if err != nil {
		return "", err
	}
	current := t.dir
	for _, part := range parts {
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, fs.ErrNotExist) {
			break
		}
		if statErr != nil {
			return "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("backup path contains symbolic link: %q", rel)
		}
	}
	relCheck, err := filepath.Rel(t.dir, current)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
		return "", fmt.Errorf("backup path escapes transaction directory: %q", rel)
	}
	return current, nil
}

// RecoverTransaction inspects the installation transaction directory and
// finishes or cleans up interrupted transactions. A journal whose index or
// paths do not match the transaction directory is never auto-deleted.
func RecoverTransaction(root string) (recovered bool, err error) {
	resolvedRoot, err := resolveRoot(root)
	if err != nil {
		return false, err
	}
	txRoot := filepath.Join(resolvedRoot, transactionDirName)
	rootInfo, statErr := os.Lstat(txRoot)
	if errors.Is(statErr, fs.ErrNotExist) {
		return false, nil
	}
	if statErr != nil {
		return false, statErr
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: transaction directory is a symbolic link", ErrInvalidPackage)
	}
	if !rootInfo.IsDir() {
		return false, fmt.Errorf("luajit: transaction path is not a directory: %s", txRoot)
	}
	children, err := os.ReadDir(txRoot)
	if err != nil {
		return false, err
	}
	for _, child := range children {
		if !child.IsDir() {
			continue
		}
		childDir := filepath.Join(txRoot, child.Name())
		info, lstatErr := os.Lstat(childDir)
		if lstatErr != nil {
			return recovered, lstatErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return recovered, fmt.Errorf("%w: transaction entry is a symbolic link: %s", ErrInvalidPackage, child.Name())
		}
		journalPath := filepath.Join(childDir, "journal.json")
		data, readErr := os.ReadFile(journalPath)
		if errors.Is(readErr, fs.ErrNotExist) {
			if err := os.RemoveAll(childDir); err != nil {
				return recovered, fmt.Errorf("luajit: clean incomplete transaction %q: %w", child.Name(), err)
			}
			recovered = true
			continue
		}
		if readErr != nil {
			return recovered, fmt.Errorf("luajit: read transaction journal %q: %w", child.Name(), readErr)
		}
		var j journal
		if unmarshalErr := json.Unmarshal(data, &j); unmarshalErr != nil {
			return recovered, fmt.Errorf("luajit: malformed transaction journal %q: %w", child.Name(), unmarshalErr)
		}
		if j.Index != child.Name() {
			return recovered, fmt.Errorf("luajit: transaction journal index %q does not match directory %q", j.Index, child.Name())
		}
		tx := &Transaction{
			root:        resolvedRoot,
			dir:         childDir,
			journalPath: journalPath,
			entries:     j.Entries,
		}
		for _, entry := range j.Entries {
			if _, _, pathErr := safeParent(resolvedRoot, entry.Path); pathErr != nil {
				return recovered, fmt.Errorf("luajit: unsafe transaction journal path %q: %w", entry.Path, pathErr)
			}
			if entry.Existed {
				if _, backupErr := tx.backupAbs(entry.BackupPath); backupErr != nil {
					return recovered, fmt.Errorf("luajit: unsafe transaction backup path for %q: %w", entry.Path, backupErr)
				}
			}
		}
		if j.Committed {
			if err := os.RemoveAll(childDir); err != nil {
				return recovered, fmt.Errorf("luajit: clean committed transaction %q: %w", child.Name(), err)
			}
			recovered = true
			continue
		}
		if err := tx.Rollback(); err != nil {
			return recovered, err
		}
		recovered = true
	}
	// Remove the transaction root when it is empty. A non-empty directory is
	// preserved because it may contain unrelated or unsafe entries.
	_ = os.Remove(txRoot)
	return recovered, nil
}
