package mod

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBuiltinCatalogAndInstalledFlags(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ModInfo{Modid: "378160973", Name: "Global Positions", Update: true}).Error; err != nil {
		t.Fatal(err)
	}
	svc := NewModService(db, testDstConfig{}, nil)
	result, err := svc.ListCatalog(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) < 6 {
		t.Fatalf("expected builtin entries, got %d", len(result.Entries))
	}
	foundInstalled := false
	for _, entry := range result.Entries {
		if entry.ModID == "378160973" {
			foundInstalled = entry.Installed && entry.UpdateAvailable && entry.Source == "builtin"
		}
		if entry.Source != "builtin" {
			t.Fatalf("unexpected source: %+v", entry)
		}
	}
	if !foundInstalled {
		t.Fatalf("installed/update flags missing: %+v", result.Entries)
	}
}

func TestRemoteCatalogCacheAndValidation(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/catalog.json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"version": 1,
			"mods": []map[string]interface{}{{
				"modId":       "workshop-2071037011",
				"name":        "Remote Catalog Mod",
				"category":    "building",
				"description": "Snap to grid",
				"tags":        []string{"building"},
			}},
		})
	}))
	defer server.Close()
	svc := NewModService(db, testDstConfig{cfg: dstConfig.DstConfig{Force_install_dir: t.TempDir()}}, nil)
	svc.SetCatalogClient(server.Client())
	svc.SetCatalogURL(server.URL + "/catalog.json")

	ctx := context.Background()
	first, err := svc.ListCatalog(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 || len(first.Entries) != 7 || len(first.Warnings) != 0 {
		t.Fatalf("hits=%d entries=%d warnings=%v", hits.Load(), len(first.Entries), first.Warnings)
	}
	second, err := svc.ListCatalog(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 || len(second.Entries) != 7 {
		t.Fatalf("cache not reused: hits=%d entries=%d", hits.Load(), len(second.Entries))
	}
	if _, err := svc.ListCatalog(ctx, true); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatalf("refresh did not fetch: hits=%d", hits.Load())
	}

	svc.SetCatalogURL("http://insecure.example/catalog.json")
	if _, err := svc.ListCatalog(ctx, true); err == nil {
		t.Fatal("http catalog URL should be rejected")
	}

	bad := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":1,"mods":[{"modId":"../bad","name":"bad"}]}`))
	}))
	defer bad.Close()
	svc.SetCatalogClient(bad.Client())
	svc.SetCatalogURL(bad.URL)
	if _, err := svc.ListCatalog(ctx, true); err == nil {
		t.Fatal("invalid mod id should fail refresh")
	}
}

func TestInstallCatalogModRejectsUnknownAndInstallsLocal(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	installDir := t.TempDir()
	svc := NewModService(db, testDstConfig{cfg: dstConfig.DstConfig{Force_install_dir: installDir}}, nil)
	ctx := context.Background()
	if _, err := svc.InstallCatalogMod(ctx, "", "zh", "999999999"); err == nil {
		t.Fatal("unknown catalog mod should fail")
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":1,"mods":[{"modId":"local-catalog-mod","name":"Local Catalog Mod"}]}`))
	}))
	defer server.Close()
	svc.SetCatalogClient(server.Client())
	svc.SetCatalogURL(server.URL)
	result, err := svc.InstallCatalogMod(ctx, "", "zh", "local-catalog-mod")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Installed || result.ModID != "local-catalog-mod" || !strings.Contains(result.Name, "Local") {
		t.Fatalf("unexpected install result: %+v", result)
	}
	var count int64
	db.Model(&model.ModInfo{}).Where("modid = ?", "local-catalog-mod").Count(&count)
	if count != 1 {
		t.Fatalf("installed mod not persisted: count=%d", count)
	}
}
