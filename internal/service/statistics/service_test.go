package statistics

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"testing"
	"time"
)

func TestStatisticsAggregations(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	loc := time.FixedZone("CST", 8*3600)
	day1 := time.Date(2026, 1, 10, 12, 0, 0, 0, loc)
	day2 := time.Date(2026, 1, 11, 12, 0, 0, 0, loc)
	for _, log := range []model.PlayerLog{
		{Name: "Wilson", Role: "wilson", Action: "[JoinAnnouncement]", CreatedAt: day1},
		{Name: "Wilson", Role: "wilson", Action: "[DeathAnnouncement]", CreatedAt: day1.Add(time.Hour)},
		{Name: "Willow", Role: "willow", Action: "[JoinAnnouncement]", CreatedAt: day2},
		{Name: "Wilson", Role: "wilson", Action: "[JoinAnnouncement]", CreatedAt: day2},
	} {
		if err := db.Create(&log).Error; err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(db)
	axis, err := svc.CountActiveUser("day", day1.Add(-time.Hour), day2.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(axis.X) != 2 || axis.Y1[0] != 1 || axis.Y1[1] != 2 {
		t.Fatalf("unexpected active axis: %+v", axis)
	}
	if axis.Y2[0] != 1 || axis.Y2[1] != 2 {
		t.Fatalf("unexpected join axis: %+v", axis)
	}
	if _, err := svc.CountActiveUser("YEAR", day1, day2); err == nil {
		t.Fatal("invalid unit should fail")
	}
	top, err := svc.TopDeaths(day1.Add(-time.Hour), day2.Add(time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(top) != 1 || top[0].Name != "Wilson" || top[0].Count != 1 {
		t.Fatalf("unexpected top deaths: %+v", top)
	}
	roles, err := svc.CountRoleRate(day1.Add(-time.Hour), day2.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 2 {
		t.Fatalf("unexpected role rates: %+v", roles)
	}
}
