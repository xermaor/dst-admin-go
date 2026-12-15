package mod

import (
	"bytes"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
)

type testDstConfig struct {
	cfg dstConfig.DstConfig
	err error
}

func (c testDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return c.cfg, c.err
}
func (c testDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCheckModUpdatesMarksCandidates(t *testing.T) {
	db, err := database.InitDB(&config.Config{DataDir: t.TempDir(), Db: "test.db"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []model.ModInfo{
		{Modid: "111", Name: "Outdated", LastTime: 100, Update: true},
		{Modid: "222", Name: "Current", LastTime: 300},
		{Modid: "local-mod", Name: "Local"},
	} {
		if err := db.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
	}

	oldClient := steamHTTPClient
	steamHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		payload, _ := json.Marshal(map[string]interface{}{
			"response": map[string]interface{}{
				"publishedfiledetails": []map[string]interface{}{
					{"publishedfileid": "111", "result": 1, "time_updated": 200, "title": "Outdated Remote"},
					{"publishedfileid": "222", "result": 1, "time_updated": 300, "title": "Current"},
				},
			},
		})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(payload)),
			Request:    req,
		}, nil
	})}
	defer func() { steamHTTPClient = oldClient }()

	svc := NewModService(db, testDstConfig{}, nil)
	check, err := svc.CheckModUpdates("", "zh")
	if err != nil {
		t.Fatal(err)
	}
	if check.Checked != 2 || len(check.Updates) != 1 {
		t.Fatalf("unexpected check: %+v", check)
	}
	update := check.Updates[0]
	if update.ModID != "111" || update.Name != "Outdated Remote" || update.LocalUpdatedAt != 100 || update.RemoteUpdatedAt != 200 {
		t.Fatalf("unexpected candidate: %+v", update)
	}
	var outdated, current model.ModInfo
	db.Where("modid = ?", "111").First(&outdated)
	db.Where("modid = ?", "222").First(&current)
	if !outdated.Update || current.Update {
		t.Fatalf("flags outdated=%v current=%v", outdated.Update, current.Update)
	}

	// A stale flag is cleared when the remote metadata is not newer anymore.
	current.Update = true
	db.Save(&current)
	steamHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		payload := []byte(`{"response":{"publishedfiledetails":[{"publishedfileid":"111","result":1,"time_updated":100,"title":"Outdated"},{"publishedfileid":"222","result":1,"time_updated":300,"title":"Current"}]}}`)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(payload)), Request: req}, nil
	})}
	check, err = svc.CheckModUpdates("", "zh")
	if err != nil {
		t.Fatal(err)
	}
	if len(check.Updates) != 0 {
		t.Fatalf("expected no updates, got %+v", check.Updates)
	}
	db.Where("modid = ?", "111").First(&outdated)
	db.Where("modid = ?", "222").First(&current)
	if outdated.Update || current.Update {
		t.Fatalf("expected flags cleared, got outdated=%v current=%v", outdated.Update, current.Update)
	}

	svc = NewModService(db, testDstConfig{err: errors.New("config missing")}, nil)
	if _, err := svc.CheckModUpdates("", "zh"); err == nil {
		t.Fatal("expected config error")
	}
}
