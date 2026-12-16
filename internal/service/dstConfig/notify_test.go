package dstConfig

import (
	"dst-admin-go/internal/config"
	"path/filepath"
	"testing"
)

func TestSaveNotifierReportsClusterSwitch(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	svc := NewOneDstConfig(cfg, nil)
	notifier, ok := any(svc).(SaveNotifier)
	if !ok {
		t.Fatal("OneDstConfig should implement SaveNotifier")
	}

	base := DstConfig{
		Cluster:                 "Cluster_Alpha",
		Persistent_storage_root: t.TempDir(),
		Conf_dir:                "DoNotStarveTogether",
		Force_install_dir:       t.TempDir(),
		Steamcmd:                t.TempDir(),
		Backup:                  t.TempDir(),
		Mod_download_path:       t.TempDir(),
		Bin:                     32,
	}
	if err := svc.SaveDstConfig("", base); err != nil {
		t.Fatal(err)
	}

	var changes []ConfigChange
	unsubscribe := notifier.OnSave(func(change ConfigChange) {
		changes = append(changes, change)
	})

	next := base
	next.Cluster = "Cluster_Beta"
	if err := svc.SaveDstConfig("", next); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %d, want 1", len(changes))
	}
	if changes[0].Old.Cluster != "Cluster_Alpha" || changes[0].New.Cluster != "Cluster_Beta" {
		t.Fatalf("unexpected change: %+v", changes[0])
	}

	// Saving identical effective values must not fire listeners.
	if err := svc.SaveDstConfig("", next); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 {
		t.Fatalf("identical save fired listener: %+v", changes)
	}

	// Path-only updates still notify so collectors can rebase.
	pathChange := next
	pathChange.Persistent_storage_root = filepath.Join(t.TempDir(), "storage")
	if err := svc.SaveDstConfig("", pathChange); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 || changes[1].Old.Persistent_storage_root != next.Persistent_storage_root {
		t.Fatalf("path change not reported: %+v", changes)
	}

	unsubscribe()
	unsubscribe()
	if err := svc.SaveDstConfig("", base); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 {
		t.Fatalf("unsubscribed listener fired: %+v", changes)
	}
}
