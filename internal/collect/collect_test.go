package collect

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestCollectorInitialEOFNewFileRotationAndTruncation(t *testing.T) {
	base := tempDir(t)
	masterDir := filepath.Join(base, "Master")
	if err := os.MkdirAll(masterDir, 0755); err != nil {
		t.Fatal(err)
	}
	chatPath := filepath.Join(masterDir, "server_chat_log.txt")
	if err := os.WriteFile(chatPath, []byte("[2026-12-16 09:00:00]: [Say] (KU_old) Old: historical line\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var (
		mu     sync.Mutex
		events []Event
	)
	c := NewCollect(nil, base, "Cluster_1")
	c.pollInterval = 10 * time.Millisecond
	c.refreshInterval = 20 * time.Millisecond
	c.SetWorlds([]WorldLogTarget{{WorldUUID: "Master", Name: "Master", DirPath: masterDir, IsMaster: true}})
	c.SetEventPublisher(func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	hasDetail := func(detail string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Detail == detail {
				return true
			}
		}
		return false
	}
	countEvents := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(events)
	}

	c.Start(context.Background())
	defer c.Stop()
	time.Sleep(80 * time.Millisecond)
	if got := countEvents(); got != 0 {
		t.Fatalf("existing log was replayed: %d events: %+v", got, events)
	}

	appendLogLine(t, chatPath, "[2026-12-16 09:00:01]: [Say] (KU_a) Alice: live line")
	waitFor(t, 2*time.Second, func() bool { return hasDetail("live line") })

	// Rotation: the replacement file must be read from its beginning.
	rotated := chatPath + ".old"
	if err := os.Rename(chatPath, rotated); err != nil {
		t.Fatalf("rename log: %v", err)
	}
	if err := os.WriteFile(chatPath, []byte("[2026-12-16 09:00:02]: [Say] (KU_b) Bob: rotated line\n"), 0644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return hasDetail("rotated line") })

	// In-place truncation (smaller file) must restart at offset zero.
	if err := os.WriteFile(chatPath, []byte("[2026-12-16 09:00:03]: [Say] (KU_c) Carol: trunc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return hasDetail("trunc") })

	// A file created after the watcher started is read from the beginning.
	newDir := filepath.Join(base, "Caves")
	if err := os.MkdirAll(newDir, 0755); err != nil {
		t.Fatal(err)
	}
	c.SetWorlds([]WorldLogTarget{
		{WorldUUID: "Master", Name: "Master", DirPath: masterDir, IsMaster: true},
		{WorldUUID: "Caves", Name: "Caves", DirPath: newDir},
	})
	time.Sleep(80 * time.Millisecond)
	cavesChat := filepath.Join(newDir, "server_chat_log.txt")
	if err := os.WriteFile(cavesChat, []byte("[2026-12-16 09:00:04]: [Say] (KU_d) Dave: new file\n"), 0644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return hasDetail("new file") })
}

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
