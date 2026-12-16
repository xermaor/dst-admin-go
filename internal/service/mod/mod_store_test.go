package mod

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"testing"
)

func TestSaveModInfoUpdatesExistingRecordByModID(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()

	svc := NewModService(db, testDstConfig{}, nil)
	first := &model.ModInfo{Modid: "123456", Name: "Before"}
	if err := svc.SaveModInfo(first); err != nil {
		t.Fatal(err)
	}
	second := &model.ModInfo{Modid: "123456", Name: "After", V: "2.0.0"}
	if err := svc.SaveModInfo(second); err != nil {
		t.Fatal(err)
	}

	var count int64
	if err := db.Model(&model.ModInfo{}).Where("modid = ?", "123456").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected 1 row for modid, got %d", count)
	}
	got, err := svc.GetModByModId("123456")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != first.ID || got.Name != "After" || got.V != "2.0.0" {
		t.Fatalf("metadata was not updated in place: %+v", got)
	}
}
