package luajit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mustWriteTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustReadTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTransactionRollbackRestoresAndRemovesTargets(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, filepath.Join(root, "keep.txt"), "original")
	mustWriteTestFile(t, filepath.Join(root, "tree", "child.txt"), "tree-original")

	tx, err := BeginTransaction(root, []string{"keep.txt", "tree", "new.txt"})
	if err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	if _, err := os.Stat(tx.journalPath); err != nil {
		t.Fatalf("journal missing: %v", err)
	}
	if len(tx.entries) != 3 || !tx.entries[0].Existed || !tx.entries[1].IsDir || tx.entries[2].Existed {
		t.Fatalf("unexpected journal entries: %+v", tx.entries)
	}

	mustWriteTestFile(t, filepath.Join(root, "keep.txt"), "changed")
	if err := os.RemoveAll(filepath.Join(root, "tree")); err != nil {
		t.Fatal(err)
	}
	mustWriteTestFile(t, filepath.Join(root, "tree", "child.txt"), "tree-changed")
	mustWriteTestFile(t, filepath.Join(root, "new.txt"), "created")

	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if got := mustReadTestFile(t, filepath.Join(root, "keep.txt")); got != "original" {
		t.Fatalf("keep.txt = %q, want original", got)
	}
	if got := mustReadTestFile(t, filepath.Join(root, "tree", "child.txt")); got != "tree-original" {
		t.Fatalf("tree/child.txt = %q, want tree-original", got)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("new.txt should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(tx.dir); !os.IsNotExist(err) {
		t.Fatalf("transaction directory should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, transactionDirName)); !os.IsNotExist(err) {
		t.Fatalf("transaction root should be removed after rollback, stat err = %v", err)
	}
}

func TestTransactionCommitRemovesTransactionRoot(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, filepath.Join(root, "target.txt"), "original")
	tx, err := BeginTransaction(root, []string{"target.txt"})
	if err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, transactionDirName)); !os.IsNotExist(err) {
		t.Fatalf("transaction root should be removed after commit, stat err = %v", err)
	}
}

func TestTransactionRollbackFailurePreservesBackupAndJournal(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, filepath.Join(root, "a.txt"), "A")
	mustWriteTestFile(t, filepath.Join(root, "b.txt"), "B")

	tx, err := BeginTransaction(root, []string{"a.txt", "b.txt"})
	if err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	mustWriteTestFile(t, filepath.Join(root, "a.txt"), "A2")
	mustWriteTestFile(t, filepath.Join(root, "b.txt"), "B2")
	// Corrupt the second backup so rollback fails after modifying targets.
	if len(tx.entries) != 2 || tx.entries[1].BackupPath == "" {
		t.Fatalf("unexpected entries: %+v", tx.entries)
	}
	brokenBackup := filepath.Join(tx.dir, filepath.FromSlash(tx.entries[1].BackupPath))
	if err := os.Remove(brokenBackup); err != nil {
		t.Fatal(err)
	}
	err = tx.Rollback()
	if err == nil {
		t.Fatal("Rollback succeeded with missing backup")
	}
	if !strings.Contains(err.Error(), "b.txt") {
		t.Fatalf("Rollback error = %v, want failing path b.txt", err)
	}
	if _, statErr := os.Stat(tx.journalPath); statErr != nil {
		t.Fatalf("journal should be preserved: %v", statErr)
	}
	firstBackup := filepath.Join(tx.dir, filepath.FromSlash(tx.entries[0].BackupPath))
	if got := mustReadTestFile(t, firstBackup); got != "A" {
		t.Fatalf("first backup = %q, want A", got)
	}
}

func TestRecoverTransactionInterrupted(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, filepath.Join(root, "target.txt"), "original")
	tx, err := BeginTransaction(root, []string{"target.txt"})
	if err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	mustWriteTestFile(t, filepath.Join(root, "target.txt"), "interrupted")

	recovered, err := RecoverTransaction(root)
	if err != nil {
		t.Fatalf("RecoverTransaction: %v", err)
	}
	if !recovered {
		t.Fatal("expected recovered=true")
	}
	if got := mustReadTestFile(t, filepath.Join(root, "target.txt")); got != "original" {
		t.Fatalf("target.txt = %q, want original", got)
	}
	if _, err := os.Stat(tx.dir); !os.IsNotExist(err) {
		t.Fatalf("transaction directory should be removed, stat err = %v", err)
	}
}

func TestRecoverTransactionCommittedCleanup(t *testing.T) {
	root := t.TempDir()
	mustWriteTestFile(t, filepath.Join(root, "target.txt"), "original")
	tx, err := BeginTransaction(root, []string{"target.txt"})
	if err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	mustWriteTestFile(t, filepath.Join(root, "target.txt"), "committed-content")
	if err := tx.writeJournal(true); err != nil {
		t.Fatalf("write committed journal: %v", err)
	}
	recovered, err := RecoverTransaction(root)
	if err != nil {
		t.Fatalf("RecoverTransaction: %v", err)
	}
	if !recovered {
		t.Fatal("expected recovered=true")
	}
	if got := mustReadTestFile(t, filepath.Join(root, "target.txt")); got != "committed-content" {
		t.Fatalf("committed target should not be rolled back, got %q", got)
	}
	if _, err := os.Stat(tx.dir); !os.IsNotExist(err) {
		t.Fatalf("committed transaction directory should be removed, stat err = %v", err)
	}
}

func TestRecoverTransactionNoJournalRemovesDirectory(t *testing.T) {
	root := t.TempDir()
	txDir := filepath.Join(root, transactionDirName, "orphan")
	if err := os.MkdirAll(txDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustWriteTestFile(t, filepath.Join(txDir, "partial"), "x")
	recovered, err := RecoverTransaction(root)
	if err != nil {
		t.Fatalf("RecoverTransaction: %v", err)
	}
	if !recovered {
		t.Fatal("expected recovered=true")
	}
	if _, err := os.Stat(txDir); !os.IsNotExist(err) {
		t.Fatalf("orphan transaction directory should be removed, stat err = %v", err)
	}
}

func TestRecoverTransactionJournalMismatchRefusesAutoDelete(t *testing.T) {
	root := t.TempDir()
	txDir := filepath.Join(root, transactionDirName, "actual")
	if err := os.MkdirAll(txDir, 0o700); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(txDir, "journal.json")
	mustWriteTestFile(t, journalPath, `{"index":"different","entries":[],"committed":false}`)
	_, err := RecoverTransaction(root)
	if err == nil {
		t.Fatal("expected error for journal index mismatch")
	}
	if _, statErr := os.Stat(journalPath); statErr != nil {
		t.Fatalf("journal must be preserved: %v", statErr)
	}
}

func TestTransactionRejectsTraversalAndAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	for _, target := range []string{"../escape.txt", "/tmp/escape.txt", "a/../b", "", "a//b", `C:\escape`} {
		if _, err := BeginTransaction(root, []string{target}); err == nil {
			t.Fatalf("BeginTransaction accepted unsafe path %q", target)
		}
	}
	if err := SafeWrite(root, "../escape.txt", []byte("x"), 0o644); err == nil {
		t.Fatal("SafeWrite accepted traversal path")
	}
	if err := SafeWrite(root, "nested/ok.txt", []byte("ok"), 0o644); err != nil {
		t.Fatalf("SafeWrite valid path: %v", err)
	}
	if got := mustReadTestFile(t, filepath.Join(root, "nested", "ok.txt")); got != "ok" {
		t.Fatalf("SafeWrite content = %q", got)
	}
}

func TestTransactionRejectsSymlinkTargets(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	mustWriteTestFile(t, filepath.Join(outside, "victim.txt"), "victim")
	linkDir := filepath.Join(root, "linkdir")
	linkFile := filepath.Join(root, "linkfile")
	if err := os.Symlink(outside, linkDir); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "victim.txt"), linkFile); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	for _, target := range []string{"linkdir/victim.txt", "linkdir/new.txt", "linkfile"} {
		if _, err := BeginTransaction(root, []string{target}); err == nil {
			t.Fatalf("BeginTransaction accepted symlink path %q", target)
		}
	}
	if _, _, err := safeParent(root, "linkdir/victim.txt"); err == nil {
		t.Fatal("safeParent accepted symlink parent")
	}
	if err := SafeWrite(root, "linkfile", []byte("changed"), 0o644); err == nil {
		t.Fatal("SafeWrite accepted symlink target")
	}
	if got := mustReadTestFile(t, filepath.Join(outside, "victim.txt")); got != "victim" {
		t.Fatalf("victim file modified through symlink: %q", got)
	}
}

func TestSafeWriteRejectsSymlinkParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	linkDir := filepath.Join(root, "linkdir")
	if err := os.Symlink(outside, linkDir); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if err := SafeWrite(root, "linkdir/file.txt", []byte("x"), 0o644); err == nil {
		t.Fatal("SafeWrite accepted symlink parent")
	}
	if _, err := os.Stat(filepath.Join(outside, "file.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outside file should not exist, stat err = %v", err)
	}
}
