package kv

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"strings"
	"testing"
)

func TestGetSetAndValidation(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(db)
	if value, err := svc.Get("missing_key"); err != nil || value != "" {
		t.Fatalf("missing key = %q err=%v", value, err)
	}
	if err := svc.Set("feature_flag", "Y"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Set("feature_flag", "N"); err != nil {
		t.Fatal(err)
	}
	if value, err := svc.Get("feature_flag"); err != nil || value != "N" {
		t.Fatalf("value = %q err=%v", value, err)
	}
	if err := svc.Set("../bad", "x"); err == nil {
		t.Fatal("unsafe key should fail")
	}
	if _, err := svc.Get(""); err == nil {
		t.Fatal("empty key should fail")
	}
	if err := svc.Set("big", strings.Repeat("x", maxValueBytes+1)); err == nil {
		t.Fatal("oversized value should fail")
	}
}
