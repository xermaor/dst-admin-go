package playerlog

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"testing"
	"time"
)

func TestQueryPageFilterAndDelete(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, log := range []model.PlayerLog{
		{Name: "Wilson", Role: "wilson", SteamId: "111", Action: "join", CreatedAt: now.Add(-2 * time.Hour)},
		{Name: "Willow", Role: "willow", SteamId: "222", Action: "death", CreatedAt: now.Add(-time.Hour)},
		{Name: "Wilson", Role: "wilson", SteamId: "111", Action: "death", CreatedAt: now},
	} {
		if err := db.Create(&log).Error; err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(db)
	page, err := svc.QueryPage(Filter{Name: "Wils", Action: "death"}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Data) != 1 || page.Data[0].SteamId != "111" || page.TotalPages != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	page, err = svc.QueryPage(Filter{}, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 3 || len(page.Data) != 1 || page.TotalPages != 2 || page.Page != 2 || page.Size != 2 {
		t.Fatalf("unexpected second page: %+v", page)
	}
	if err := svc.DeleteIDs([]int64{int64(page.Data[0].ID)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteIDs(nil); err == nil {
		t.Fatal("empty ids should fail")
	}
	if err := svc.DeleteAll(); err != nil {
		t.Fatal(err)
	}
	page, err = svc.QueryPage(Filter{}, 1, 10)
	if err != nil || page.Total != 0 {
		t.Fatalf("expected empty logs, got %+v err=%v", page, err)
	}
}
