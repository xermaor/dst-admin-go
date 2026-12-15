package world

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"testing"
)

func TestConsoleAuditAndOverview(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, nil, nil)
	if err := svc.RecordConsole("Cluster_1", "Master", "c_save()", "admin", true, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordConsole("Cluster_1", "Caves", "c_shutdown()", "admin", false, "failed"); err != nil {
		t.Fatal(err)
	}
	all, err := svc.ListConsole("Cluster_1", "", 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %+v err=%v", all, err)
	}
	master, err := svc.ListConsole("Cluster_1", "Master", 10)
	if err != nil || len(master) != 1 || master[0].Command != "c_save()" {
		t.Fatalf("master = %+v err=%v", master, err)
	}
	overview := svc.GetOverview("Cluster_1")
	if len(overview.RecentConsole) != 2 || overview.Levels == nil {
		t.Fatalf("overview = %+v", overview)
	}
}
