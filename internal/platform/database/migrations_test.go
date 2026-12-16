package database

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sql db: %v", err)
	}
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	return db
}

func createTableMigration(version int, name, table string) Migration {
	return Migration{
		Version: version,
		Name:    name,
		Up: func(db *gorm.DB) error {
			return db.Exec("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY, value TEXT)").Error
		},
	}
}

func tableExists(t *testing.T, db *gorm.DB, table string) bool {
	t.Helper()
	var count int64
	if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&count).Error; err != nil {
		t.Fatalf("check table %s: %v", table, err)
	}
	return count > 0
}

func TestMigrateFreshDBRunsAllMigrations(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "fresh.db"))

	version, err := CurrentVersion(db)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 0 {
		t.Fatalf("fresh version = %d, want 0", version)
	}

	backupDir := filepath.Join(dir, "backups")
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	migrations := []Migration{
		createTableMigration(1, "create_alpha", "alpha"),
		createTableMigration(2, "create_beta", "beta"),
	}
	if err := Migrate(db, migrations, MigrateOptions{BackupDir: backupDir, Now: func() time.Time { return fixed }}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	version, err = CurrentVersion(db)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
	if !tableExists(t, db, "alpha") || !tableExists(t, db, "beta") {
		t.Fatalf("expected alpha and beta tables to exist")
	}

	var count int64
	if err := db.Raw("SELECT COUNT(*) FROM schema_migrations").Scan(&count).Error; err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if count != 2 {
		t.Fatalf("schema_migrations rows = %d, want 2", count)
	}

	if entries, err := os.ReadDir(backupDir); err == nil && len(entries) != 0 {
		t.Fatalf("fresh db unexpectedly created backups: %v", entries)
	}
}

func TestMigrateLegacyDBBacksUpBeforeMigrating(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")
	db := openTestDB(t, dbPath)

	if err := db.Exec("CREATE TABLE legacy (id INTEGER PRIMARY KEY, name TEXT)").Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if err := db.Exec("INSERT INTO legacy (name) VALUES ('keep')").Error; err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	backupDir := filepath.Join(dir, "backups")
	fixed := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	migrations := []Migration{createTableMigration(1, "create_alpha", "alpha")}

	if err := Migrate(db, migrations, MigrateOptions{BackupDir: backupDir, Now: func() time.Time { return fixed }}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	expected := filepath.Join(backupDir, "legacy.db.pre-migration-20260304T050607.000000000Z.bak")
	if _, err := os.Stat(expected); err != nil {
		t.Fatalf("expected backup at %s: %v", expected, err)
	}

	backupDB := openTestDB(t, expected)
	if err := IntegrityCheck(backupDB); err != nil {
		t.Fatalf("backup integrity: %v", err)
	}
	if !tableExists(t, backupDB, "legacy") {
		t.Fatalf("backup is missing legacy table")
	}
	if tableExists(t, backupDB, "alpha") {
		t.Fatalf("backup should not contain migrated table alpha")
	}
	var name string
	if err := backupDB.Raw("SELECT name FROM legacy LIMIT 1").Scan(&name).Error; err != nil {
		t.Fatalf("read legacy row from backup: %v", err)
	}
	if name != "keep" {
		t.Fatalf("legacy row in backup = %q, want keep", name)
	}

	version, err := CurrentVersion(db)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 1 {
		t.Fatalf("version = %d, want 1", version)
	}
	if !tableExists(t, db, "alpha") {
		t.Fatalf("expected alpha table after migration")
	}
}

func TestMigrateLegacyDBDefaultBackupDir(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "default.db")
	db := openTestDB(t, dbPath)

	if err := db.Exec("CREATE TABLE legacy (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}

	fixed := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	migrations := []Migration{createTableMigration(1, "create_alpha", "alpha")}
	if err := Migrate(db, migrations, MigrateOptions{Now: func() time.Time { return fixed }}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	expected := filepath.Join(dir, "default.db.pre-migration-20260506T070809.000000000Z.bak")
	if _, err := os.Stat(expected); err != nil {
		t.Fatalf("expected default backup at %s: %v", expected, err)
	}
	if err := IntegrityCheck(openTestDB(t, expected)); err != nil {
		t.Fatalf("backup integrity: %v", err)
	}
}

func TestMigrateEmptyDBCreatesNoBackup(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "empty.db"))
	backupDir := filepath.Join(dir, "backups")

	if err := Migrate(db, []Migration{createTableMigration(1, "create_alpha", "alpha")}, MigrateOptions{BackupDir: backupDir}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatalf("empty db should not create backup directory, stat err = %v", err)
	}
}

func TestVersionedUpgradeRequiresVerifiedBackup(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "upgrade.db"))
	steps := []Migration{createTableMigration(1, "one", "alpha"), createTableMigration(2, "two", "beta")}
	if err := Migrate(db, steps[:1], MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db, steps, MigrateOptions{BackupDir: filepath.Join(dir, "upgrade.db")}); err == nil || tableExists(t, db, "beta") {
		t.Fatal("migration must not run when backup creation fails")
	}
	opts := MigrateOptions{BackupDir: filepath.Join(dir, "backups")}
	if err := Migrate(db, steps, opts); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db, steps, opts); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(opts.BackupDir)
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one backup for one upgrade: %v, %v", files, err)
	}
	pre := openTestDB(t, filepath.Join(opts.BackupDir, files[0].Name()))
	version, err := CurrentVersion(pre)
	if err != nil || version != 1 || !tableExists(t, pre, "alpha") || tableExists(t, pre, "beta") || !tableExists(t, db, "beta") {
		t.Fatalf("expected pre-upgrade snapshot at v1, got v%d: %v", version, err)
	}
}

func TestMigrateRepeatIsNoOp(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "repeat.db"))

	calls := 0
	migrations := []Migration{{
		Version: 1,
		Name:    "create_alpha",
		Up: func(db *gorm.DB) error {
			calls++
			return db.Exec("CREATE TABLE alpha (id INTEGER PRIMARY KEY)").Error
		},
	}}
	if err := Migrate(db, migrations, MigrateOptions{}); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if err := Migrate(db, migrations, MigrateOptions{}); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if calls != 1 {
		t.Fatalf("Up called %d times, want 1", calls)
	}
	version, err := CurrentVersion(db)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 1 {
		t.Fatalf("version = %d, want 1", version)
	}
}

func TestMigrateRefusesDowngrade(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "downgrade.db"))

	migrations := []Migration{
		createTableMigration(1, "one", "t1"),
		createTableMigration(2, "two", "t2"),
	}
	if err := Migrate(db, migrations, MigrateOptions{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	err := Migrate(db, migrations[:1], MigrateOptions{})
	if err == nil {
		t.Fatalf("expected downgrade error")
	}
	if !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("unexpected error: %v", err)
	}
	version, err := CurrentVersion(db)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
}

func TestMigrateValidationRejectsBadOrder(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "bad.db"))

	cases := [][]Migration{
		{createTableMigration(2, "two", "t2"), createTableMigration(1, "one", "t1")},
		{createTableMigration(1, "one", "t1"), createTableMigration(1, "dup", "t2")},
		{createTableMigration(0, "zero", "t0")},
	}
	for i, migrations := range cases {
		if err := Migrate(db, migrations, MigrateOptions{}); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
	if tableExists(t, db, "t1") || tableExists(t, db, "t2") || tableExists(t, db, "t0") {
		t.Fatalf("validation failure should not apply migrations")
	}
}

func TestMigrateFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "fail.db"))

	boom := errors.New("boom")
	migrations := []Migration{
		createTableMigration(1, "one", "t1"),
		{
			Version: 2,
			Name:    "two",
			Up: func(db *gorm.DB) error {
				if err := db.Exec("CREATE TABLE t2 (id INTEGER PRIMARY KEY)").Error; err != nil {
					return err
				}
				return boom
			},
		},
	}
	err := Migrate(db, migrations, MigrateOptions{})
	if err == nil {
		t.Fatalf("expected migration error")
	}
	if !errors.Is(err, boom) {
		t.Fatalf("error %v does not wrap boom", err)
	}

	version, err := CurrentVersion(db)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if version != 1 {
		t.Fatalf("version = %d, want 1", version)
	}
	if !tableExists(t, db, "t1") {
		t.Fatalf("t1 should exist")
	}
	if tableExists(t, db, "t2") {
		t.Fatalf("t2 should have been rolled back")
	}
}

func TestBackupCreatesValidCopyAndRejectsExisting(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "source.db"))
	if err := db.Exec("CREATE TABLE data (id INTEGER PRIMARY KEY, value TEXT)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := db.Exec("INSERT INTO data (value) VALUES ('x')").Error; err != nil {
		t.Fatalf("insert: %v", err)
	}

	dest := filepath.Join(dir, "nested", "copy.db")
	if err := Backup(db, dest); err != nil {
		t.Fatalf("backup: %v", err)
	}
	backupDB := openTestDB(t, dest)
	if err := IntegrityCheck(backupDB); err != nil {
		t.Fatalf("backup integrity: %v", err)
	}
	if !tableExists(t, backupDB, "data") {
		t.Fatalf("backup missing data table")
	}

	if err := Backup(db, dest); err == nil {
		t.Fatalf("expected error when destination exists")
	}
}

func TestIntegrityCheckOK(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, "integrity.db"))
	if err := db.Exec("CREATE TABLE data (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := IntegrityCheck(db); err != nil {
		t.Fatalf("integrity check: %v", err)
	}
}
