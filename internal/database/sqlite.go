package database

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"fmt"
	"log"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// InitDB opens the SQLite database, applies WAL/busy-timeout pragmas and runs
// schema migrations. No package-level database is retained; callers inject the
// returned *gorm.DB.
func InitDB(cfg *config.Config) (*gorm.DB, error) {
	dbPath := cfg.GetDbPath()
	if err := fileUtils.CreateFileIfNotExists(dbPath); err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=NORMAL;",
	} {
		if err := db.Exec(pragma).Error; err != nil {
			log.Printf("执行 %s 失败: %v", pragma, err)
		}
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("database handle: %w", err)
	}
	sqlDB.SetMaxOpenConns(10)
	sqlDB.SetMaxIdleConns(10)
	sqlDB.SetConnMaxLifetime(0)

	if err := db.AutoMigrate(
		&model.Spawn{},
		&model.PlayerLog{},
		&model.Connect{},
		&model.Regenerate{},
		&model.ModInfo{},
		&model.Cluster{},
		&model.JobTask{},
		&model.AutoCheck{},
		&model.Announce{},
		&model.WebLink{},
		&model.BackupSnapshot{},
		&model.LogRecord{},
		&model.KV{},
		&model.OperationJob{},
		&model.IdempotencyRecord{},
		&model.ConsoleRecord{},
		&model.FleetAgent{},
	); err != nil {
		return nil, fmt.Errorf("auto migrate: %w", err)
	}
	indexStatements := []string{
		"CREATE INDEX IF NOT EXISTS idx_player_logs_cluster_created ON player_logs(cluster_name, created_at)",
		"CREATE INDEX IF NOT EXISTS idx_player_logs_name ON player_logs(name)",
		"CREATE INDEX IF NOT EXISTS idx_player_logs_steam_id ON player_logs(steam_id)",
		"CREATE INDEX IF NOT EXISTS idx_connects_cluster_name ON connects(cluster_name, name)",
		"CREATE INDEX IF NOT EXISTS idx_spawns_cluster_name ON spawns(cluster_name, name)",
		"CREATE INDEX IF NOT EXISTS idx_mod_infos_modid ON mod_infos(modid)",
		"CREATE INDEX IF NOT EXISTS idx_kvs_key ON kvs(key)",
		"CREATE INDEX IF NOT EXISTS idx_auto_checks_cluster_type ON auto_checks(cluster_name, check_type, uuid)",
		"CREATE INDEX IF NOT EXISTS idx_job_tasks_cluster ON job_tasks(cluster_name)",
		"CREATE INDEX IF NOT EXISTS idx_operation_jobs_status ON operation_jobs(status)",
	}
	for _, stmt := range indexStatements {
		if err := db.Exec(stmt).Error; err != nil {
			log.Printf("创建索引失败 (%s): %v", stmt, err)
		}
	}
	return db, nil
}
