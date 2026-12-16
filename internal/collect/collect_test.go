package collect

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCollectorLifecycle(t *testing.T) {
	cfg := &config.Config{DataDir: tempDir(t), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := db.DB(); err == nil {
		defer sqlDB.Close()
	}
	base := tempDir(t)
	if err := os.MkdirAll(filepath.Join(base, "Master"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "Master", "server_log.txt"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "Master", "server_chat_log.txt"), []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	c := NewCollect(db, base, "Cluster_1")
	c.Start(context.Background())
	if !c.IsRunning() {
		t.Fatal("collector should be running")
	}
	time.Sleep(50 * time.Millisecond)
	c.ReCollect(base, "Cluster_2")
	c.Stop()
	if c.IsRunning() {
		t.Fatal("collector should stop")
	}
	c.Stop()
}
