package database

import (
	"dst-admin-go/internal/config"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func initDBTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dst-admin-db-test-*")
	if err != nil {
		t.Fatal(err)
	}
	// SQLite WAL handles on Windows can stay alive until process exit, so a
	// failing RemoveAll is deliberately ignored; CI/Linux cleans it normally.
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestInitDBFreshAppliesVersionedMigration(t *testing.T) {
	cfg := &config.Config{DataDir: initDBTempDir(t), Db: "fresh.db"}
	db, err := InitDB(cfg)
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })

	var version int
	if err := db.Raw("SELECT MAX(version) FROM schema_migrations").Scan(&version).Error; err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if version != schemaVersion {
		t.Fatalf("schema version = %d, want %d", version, schemaVersion)
	}
	// Re-opening the same database must be a no-op.
	db2, err := InitDB(cfg)
	if err != nil {
		t.Fatalf("second InitDB: %v", err)
	}
	sqlDB2, _ := db2.DB()
	_ = sqlDB2.Close()
}

func TestInitDBBacksUpLegacyDatabaseBeforeMigrating(t *testing.T) {
	dir := initDBTempDir(t)
	cfg := &config.Config{DataDir: dir, Db: "legacy.db"}
	path := filepath.Join(dir, "legacy.db")

	// Build a legacy database with an old table and no schema_migrations.
	legacy, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := legacy.Exec("CREATE TABLE legacy_items (id INTEGER PRIMARY KEY, name TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	if err := legacy.Exec("INSERT INTO legacy_items (name) VALUES ('keep-me')").Error; err != nil {
		t.Fatal(err)
	}
	legacySQL, _ := legacy.DB()
	if err := legacySQL.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := InitDB(cfg)
	if err != nil {
		t.Fatalf("InitDB legacy: %v", err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })

	matches, err := filepath.Glob(filepath.Join(dir, "legacy.db.pre-migration-*.bak"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("expected one pre-migration backup, got %v", matches)
	}
	backup, err := gorm.Open(sqlite.Open(matches[0]), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	backupSQL, _ := backup.DB()
	defer backupSQL.Close()
	var name string
	if err := backup.Raw("SELECT name FROM legacy_items").Scan(&name).Error; err != nil || name != "keep-me" {
		t.Fatalf("backup content mismatch: name=%q err=%v", name, err)
	}
	// Legacy data survives the migration.
	var count int64
	if err := db.Table("legacy_items").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("legacy data lost: count=%d err=%v", count, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file missing: %v", err)
	}
}
