package schedule

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"testing"
	"time"
)

func TestTaskCronAndLuaQuote(t *testing.T) {
	if got := TaskCron("TZ=Asia/Shanghai */5 * * * *"); got != "*/5 * * * *" {
		t.Fatalf("TaskCron = %q", got)
	}
	if got := luaQuote("a\"b\\c\nd"); got != `a\"b\\c\nd` {
		t.Fatalf("luaQuote = %q", got)
	}
}

func TestScheduleLifecycle(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewScheduleService(db, nil, nil, nil, nil)
	if svc.IsRunning() {
		t.Fatal("scheduler should not start before Start")
	}
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	if !svc.IsRunning() {
		t.Fatal("scheduler should be running")
	}
	task := &model.JobTask{
		ClusterName: "Cluster_1",
		Uuid:        "Master",
		Cron:        "0 0 * * *",
		Category:    "backup",
		Comment:     "daily",
	}
	if err := svc.CreateJobTask(task); err != nil {
		t.Fatal(err)
	}
	jobs := svc.GetJobs()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %+v", jobs)
	}
	svc.Stop()
	if svc.IsRunning() {
		t.Fatal("scheduler should stop")
	}
	_ = time.Second
}
