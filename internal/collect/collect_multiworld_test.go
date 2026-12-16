package collect

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dst-collect-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func appendLogLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		t.Fatalf("open log %s: %v", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatalf("append log %s: %v", path, err)
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestCollectorMultiWorldEventsAndDB(t *testing.T) {
	cfg := &config.Config{DataDir: tempDir(t), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := db.DB(); err == nil {
		defer sqlDB.Close()
	}
	base := tempDir(t)
	for _, world := range []string{"Master", "Caves"} {
		dir := filepath.Join(base, world)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"server_log.txt", "server_chat_log.txt"} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}

	var (
		mu      sync.Mutex
		targets = []WorldLogTarget{
			{WorldUUID: "Master", Name: "Forest", DirPath: filepath.Join(base, "Master"), IsMaster: true},
			{WorldUUID: "Caves", Name: "Caves", DirPath: filepath.Join(base, "Caves")},
		}
		events []Event
	)
	c := NewCollect(db, base, "Cluster_1")
	c.pollInterval = 20 * time.Millisecond
	c.refreshInterval = 30 * time.Millisecond
	c.SetWorldProvider(func() []WorldLogTarget {
		mu.Lock()
		defer mu.Unlock()
		return append([]WorldLogTarget(nil), targets...)
	})
	c.SetEventPublisher(func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	c.Start(context.Background())
	defer c.Stop()
	time.Sleep(100 * time.Millisecond)

	appendLogLine(t, filepath.Join(base, "Master", "server_chat_log.txt"), "[2026-12-16 10:00:00]: [Join Announcement] Alice")
	appendLogLine(t, filepath.Join(base, "Master", "server_chat_log.txt"), "[2026-12-16 10:00:02]: [Say] (KU_alice) Alice: hello master")
	appendLogLine(t, filepath.Join(base, "Caves", "server_chat_log.txt"), "[2026-12-16 10:00:01]: [Death Announcement] Bob died from starvation")
	appendLogLine(t, filepath.Join(base, "Caves", "server_chat_log.txt"), "[2026-12-16 10:00:03]: [Say] (KU_bob) Bob: hello caves")
	appendLogLine(t, filepath.Join(base, "Master", "server_log.txt"), "[2026-12-16 09:59:00]: Spawn request: wilson from forest")
	appendLogLine(t, filepath.Join(base, "Master", "server_log.txt"), "[2026-12-16 09:59:01]: # Generating level")

	hasEvent := func(eventType, worldUUID string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, ev := range events {
			if ev.Type == eventType && ev.WorldUUID == worldUUID {
				return true
			}
		}
		return false
	}
	waitFor(t, 3*time.Second, func() bool {
		return hasEvent("join", "Master") &&
			hasEvent("chat", "Master") &&
			hasEvent("death", "Caves") &&
			hasEvent("chat", "Caves") &&
			hasEvent("spawn", "Master") &&
			hasEvent("regenerate", "Master")
	})

	mu.Lock()
	var masterChat, cavesChat, death Event
	for _, ev := range events {
		if ev.Type == "chat" && ev.WorldUUID == "Master" && masterChat.Name == "" {
			masterChat = ev
		}
		if ev.Type == "chat" && ev.WorldUUID == "Caves" && cavesChat.Name == "" {
			cavesChat = ev
		}
		if ev.Type == "death" && ev.WorldUUID == "Caves" && death.Name == "" {
			death = ev
		}
	}
	mu.Unlock()
	if masterChat.Detail != "hello master" || masterChat.KuID != "KU_alice" || masterChat.Role != "" {
		t.Fatalf("master chat event = %+v", masterChat)
	}
	if cavesChat.Detail != "hello caves" || cavesChat.KuID != "KU_bob" {
		t.Fatalf("caves chat event = %+v", cavesChat)
	}
	if death.Name != "Bob" || death.KuID != "" {
		t.Fatalf("death event = %+v", death)
	}

	var logs []model.PlayerLog
	if err := db.Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	seenNames := map[string]bool{}
	for _, row := range logs {
		seenNames[row.Name] = true
	}
	if !seenNames["Alice"] || !seenNames["Bob"] {
		t.Fatalf("player logs = %+v", logs)
	}
	var regenCount int64
	if err := db.Model(&model.Regenerate{}).Count(&regenCount).Error; err != nil {
		t.Fatal(err)
	}
	if regenCount != 1 {
		t.Fatalf("regenerate rows = %d, want 1", regenCount)
	}

	// Dynamically add a world; the periodic refresh should pick it up.
	thirdDir := filepath.Join(base, "Custom")
	if err := os.MkdirAll(thirdDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(thirdDir, "server_chat_log.txt"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	targets = append(targets, WorldLogTarget{WorldUUID: "Custom", Name: "Custom", DirPath: thirdDir})
	mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	appendLogLine(t, filepath.Join(thirdDir, "server_chat_log.txt"), "[2026-12-16 10:01:00]: [Leave Announcement] Carol")
	waitFor(t, 3*time.Second, func() bool { return hasEvent("leave", "Custom") })

	// Removing a world should stop its watcher without affecting others.
	mu.Lock()
	targets = targets[:1]
	mu.Unlock()
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	before := len(events)
	mu.Unlock()
	appendLogLine(t, filepath.Join(base, "Caves", "server_chat_log.txt"), "[2026-12-16 10:02:00]: [Say] (KU_bob) Bob: after removal")
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	after := len(events)
	mu.Unlock()
	if after != before {
		t.Fatalf("removed world still produced events: before=%d after=%d", before, after)
	}
}

func TestCollectorExactPlayerQueries(t *testing.T) {
	cfg := &config.Config{DataDir: tempDir(t), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := db.DB(); err == nil {
		defer sqlDB.Close()
	}
	if err := db.Create(&model.Spawn{Name: "Alice", Role: "alice", ClusterName: "Cluster_1"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Connect{Name: "Alice", KuId: "KU_alice", ClusterName: "Cluster_1"}).Error; err != nil {
		t.Fatal(err)
	}
	c := NewCollect(db, tempDir(t), "Cluster_1")
	if got := c.getSpawnRole("Ali", "Cluster_1"); got.Role != "" {
		t.Fatalf("wildcard matched spawn role %q", got.Role)
	}
	if got := c.getSpawnRole("Alice", "Cluster_1"); got.Role != "alice" {
		t.Fatalf("exact spawn role = %q", got.Role)
	}
	if got := c.getConnectInfo("Ali", "Cluster_1"); got.KuId != "" {
		t.Fatalf("wildcard matched connect kuId %q", got.KuId)
	}
	if got := c.getConnectInfo("Alice", "Cluster_1"); got.KuId != "KU_alice" {
		t.Fatalf("exact connect kuId = %q", got.KuId)
	}
}
