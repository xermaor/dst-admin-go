package autoCheck

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"testing"
)

func TestLuaQuoteAndLifecycle(t *testing.T) {
	if got := luaQuote("x\"y"); got != `x\"y` {
		t.Fatalf("luaQuote = %q", got)
	}
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, nil)
	svc.Start(context.Background())
	svc.RunOnce(context.Background())
	svc.Stop()
	svc.Stop()
}
