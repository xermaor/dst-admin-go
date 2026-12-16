package collect

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestCollectorSwitchClusterStopsOldWatchers(t *testing.T) {
	oldBase := tempDir(t)
	newBase := tempDir(t)
	for _, base := range []string{oldBase, newBase} {
		master := filepath.Join(base, "Master")
		if err := os.MkdirAll(master, 0755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"server_log.txt", "server_chat_log.txt"} {
			if err := os.WriteFile(filepath.Join(master, name), nil, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}

	var (
		mu     sync.Mutex
		events []Event
	)
	c := NewCollect(nil, oldBase, "Cluster_Alpha")
	c.pollInterval = 10 * time.Millisecond
	c.refreshInterval = 20 * time.Millisecond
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

	c.Start(context.Background())
	defer c.Stop()
	waitFor(t, 2*time.Second, func() bool { return c.IsRunning() })
	time.Sleep(50 * time.Millisecond)

	appendLogLine(t, filepath.Join(oldBase, "Master", "server_chat_log.txt"),
		"[2026-12-16 10:00:00]: [Say] (KU_a) Alice: old-before")
	waitFor(t, 2*time.Second, func() bool { return hasDetail("old-before") })

	c.SwitchCluster(newBase, "Cluster_Beta")
	if gotBase, gotCluster := c.currentBase(), c.currentCluster(); gotBase != newBase || gotCluster != "Cluster_Beta" {
		t.Fatalf("collector target = %q/%q, want %q/Cluster_Beta", gotBase, gotCluster, newBase)
	}
	if !c.IsRunning() {
		t.Fatal("collector should keep running after switch")
	}

	appendLogLine(t, filepath.Join(oldBase, "Master", "server_chat_log.txt"),
		"[2026-12-16 10:00:01]: [Say] (KU_b) Bob: old-after")
	appendLogLine(t, filepath.Join(newBase, "Master", "server_chat_log.txt"),
		"[2026-12-16 10:00:02]: [Say] (KU_c) Carol: new-after")
	waitFor(t, 2*time.Second, func() bool { return hasDetail("new-after") })
	time.Sleep(80 * time.Millisecond)
	if hasDetail("old-after") {
		t.Fatal("old cluster watcher still emitted events after switch")
	}

	// Same target remains a no-op and keeps running.
	c.SwitchCluster(newBase, "Cluster_Beta")
	if !c.IsRunning() {
		t.Fatal("collector should remain running after idempotent switch")
	}
}
