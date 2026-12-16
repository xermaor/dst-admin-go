package database

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// Backup creates a consistent copy of db at destPath using VACUUM INTO and
// verifies the resulting file's integrity. destPath's parent directory is
// created if needed and destPath must not already exist.
func Backup(db *gorm.DB, destPath string) error {
	if destPath == "" {
		return fmt.Errorf("backup destination path is empty")
	}
	dir := filepath.Dir(destPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create backup directory: %w", err)
		}
	}
	if _, err := os.Stat(destPath); err == nil {
		return fmt.Errorf("backup destination already exists: %s", destPath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check backup destination: %w", err)
	}

	if err := db.Exec("VACUUM INTO ?", destPath).Error; err != nil {
		return fmt.Errorf("vacuum into backup: %w", err)
	}

	if err := verifyBackupFile(destPath); err != nil {
		return fmt.Errorf("verify backup %s: %w", destPath, err)
	}
	return nil
}

func verifyBackupFile(path string) error {
	backupDB, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	sqlDB, err := backupDB.DB()
	if err != nil {
		return fmt.Errorf("get backup connection: %w", err)
	}
	checkErr := IntegrityCheck(backupDB)
	closeErr := sqlDB.Close()
	if checkErr != nil {
		return checkErr
	}
	if closeErr != nil {
		return fmt.Errorf("close backup connection: %w", closeErr)
	}
	return nil
}

// IntegrityCheck runs PRAGMA integrity_check on db and requires a single "ok"
// result row.
func IntegrityCheck(db *gorm.DB) error {
	rows, err := db.Raw("PRAGMA integrity_check").Rows()
	if err != nil {
		return fmt.Errorf("integrity_check query: %w", err)
	}
	defer rows.Close()

	var results []string
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return fmt.Errorf("integrity_check scan: %w", err)
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("integrity_check rows: %w", err)
	}
	if len(results) != 1 || strings.TrimSpace(results[0]) != "ok" {
		return fmt.Errorf("integrity check failed: %s", strings.Join(results, "; "))
	}
	return nil
}

// databaseFilePath returns the on-disk file path of the main database
// connection, or "" for in-memory databases.
func databaseFilePath(db *gorm.DB) (string, error) {
	rows, err := db.Raw("PRAGMA database_list").Rows()
	if err != nil {
		return "", fmt.Errorf("database_list query: %w", err)
	}
	defer rows.Close()

	mainFile := ""
	for rows.Next() {
		var (
			seq  int
			name string
			file string
		)
		if err := rows.Scan(&seq, &name, &file); err != nil {
			return "", fmt.Errorf("database_list scan: %w", err)
		}
		if file == "" {
			continue
		}
		if name == "main" {
			mainFile = file
		} else if mainFile == "" {
			mainFile = file
		}
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("database_list rows: %w", err)
	}
	return mainFile, nil
}
