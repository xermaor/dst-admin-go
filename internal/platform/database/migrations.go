package database

import (
	"fmt"
	"path/filepath"
	"time"

	"gorm.io/gorm"
)

const schemaMigrationsTable = "schema_migrations"

// Migration describes a single schema migration step.
type Migration struct {
	Version int
	Name    string
	Up      func(db *gorm.DB) error
}

// MigrateOptions configures Migrate behavior.
type MigrateOptions struct {
	BackupDir  string
	SkipBackup bool
	Now        func() time.Time
}

// Migrate applies pending migrations in order. Before applying migrations to an
// existing non-empty database that has no recorded version, it creates and
// verifies a backup unless SkipBackup is set.
func Migrate(db *gorm.DB, migrations []Migration, opts MigrateOptions) error {
	if err := validateMigrations(migrations); err != nil {
		return err
	}

	if err := ensureSchemaMigrations(db); err != nil {
		return err
	}

	current, err := CurrentVersion(db)
	if err != nil {
		return err
	}

	maxVersion := 0
	if len(migrations) > 0 {
		maxVersion = migrations[len(migrations)-1].Version
	}
	if current > maxVersion {
		return fmt.Errorf("database schema version %d is newer than highest provided migration %d: downgrade refused", current, maxVersion)
	}

	var pending []Migration
	for _, m := range migrations {
		if m.Version > current {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	if current == 0 && !opts.SkipBackup {
		nonEmpty, err := hasUserTables(db)
		if err != nil {
			return err
		}
		if nonEmpty {
			dest, err := defaultBackupPath(db, opts)
			if err != nil {
				return err
			}
			if err := Backup(db, dest); err != nil {
				return fmt.Errorf("pre-migration backup failed: %w", err)
			}
		}
	}

	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}

	for _, m := range pending {
		if err := applyMigration(db, m, now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

func validateMigrations(migrations []Migration) error {
	prev := 0
	for _, m := range migrations {
		if m.Version <= 0 {
			return fmt.Errorf("migration %q has invalid version %d: version must be positive", m.Name, m.Version)
		}
		if m.Version <= prev {
			return fmt.Errorf("migration %q version %d is not strictly greater than previous version %d", m.Name, m.Version, prev)
		}
		if m.Name == "" {
			return fmt.Errorf("migration version %d has empty name", m.Version)
		}
		if m.Up == nil {
			return fmt.Errorf("migration %d (%s) has nil Up function", m.Version, m.Name)
		}
		prev = m.Version
	}
	return nil
}

func ensureSchemaMigrations(db *gorm.DB) error {
	const ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at DATETIME NOT NULL
	)`
	return db.Exec(ddl).Error
}

func applyMigration(db *gorm.DB, m Migration, appliedAt time.Time) error {
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := m.Up(tx); err != nil {
			return err
		}
		return tx.Exec(
			"INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)",
			m.Version, m.Name, appliedAt,
		).Error
	})
	if err != nil {
		return fmt.Errorf("migration %d (%s) failed: %w", m.Version, m.Name, err)
	}
	return nil
}

// CurrentVersion returns the highest applied migration version, or 0 if none
// have been applied (or the tracking table does not exist yet).
func CurrentVersion(db *gorm.DB) (int, error) {
	var exists int64
	if err := db.Raw(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?",
		schemaMigrationsTable,
	).Scan(&exists).Error; err != nil {
		return 0, fmt.Errorf("check schema_migrations table: %w", err)
	}
	if exists == 0 {
		return 0, nil
	}
	var version int
	if err := db.Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version).Error; err != nil {
		return 0, fmt.Errorf("read current schema version: %w", err)
	}
	return version, nil
}

func hasUserTables(db *gorm.DB) (bool, error) {
	var names []string
	err := db.Raw(
		"SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> ? LIMIT 1",
		schemaMigrationsTable,
	).Scan(&names).Error
	if err != nil {
		return false, fmt.Errorf("inspect database tables: %w", err)
	}
	return len(names) > 0, nil
}

func defaultBackupPath(db *gorm.DB, opts MigrateOptions) (string, error) {
	dbFile, err := databaseFilePath(db)
	if err != nil {
		return "", err
	}
	dir := opts.BackupDir
	if dir == "" {
		if dbFile == "" {
			return "", fmt.Errorf("cannot determine database file path for pre-migration backup")
		}
		dir = filepath.Dir(dbFile)
	}
	base := filepath.Base(dbFile)
	if base == "" {
		base = "database"
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	stamp := now().UTC().Format("20060102T150405.000000000Z")
	return filepath.Join(dir, base+".pre-migration-"+stamp+".bak"), nil
}
