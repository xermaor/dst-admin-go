package fleet

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/operation"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestFleetAgentOperations(t *testing.T) {
	cfg := &config.Config{DataDir: t.TempDir(), Db: "test.db"}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	commands := 0
	action := ""
	agentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Agent-Token") != "secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 401, "msg": "invalid token"})
			return
		}
		switch r.URL.Path {
		case "/api/agent/status":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 200,
				"msg":  "success",
				"data": map[string]interface{}{"clusterName": "RemoteCluster", "levels": []interface{}{}},
			})
		case "/api/agent/game/start":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			action = "start:" + body["levelName"]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "msg": "success", "data": nil})
		case "/api/agent/console":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if strings.TrimSpace(body["command"]) == "" {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 500, "msg": "empty command"})
				return
			}
			mu.Lock()
			commands++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "msg": "success", "data": map[string]interface{}{"success": true}})
		case "/api/agent/backups":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "msg": "success", "data": []interface{}{map[string]string{"fileName": "a.zip"}}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "msg": "success", "data": nil})
		case "/api/agent/backups/restore":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200, "msg": "success", "data": nil})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer agentServer.Close()

	leases := operation.NewLeaseManager()
	jobs := operation.NewJobService(db)
	svc := NewService(db, leases, jobs)

	if _, err := svc.Create(Input{Name: "bad", BaseURL: "ftp://example.com", Token: "x", Enabled: true}); err == nil {
		t.Fatal("invalid URL should be rejected")
	}
	if _, err := svc.Create(Input{Name: "bad", BaseURL: "http://user:pass@example.com", Token: "x", Enabled: true}); err == nil {
		t.Fatal("URL with userinfo should be rejected")
	}
	view, err := svc.Create(Input{Name: "remote-1", BaseURL: agentServer.URL, Token: "secret-token", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.ID == 0 || !view.HasToken {
		t.Fatalf("unexpected view: %+v", view)
	}
	list, err := svc.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	encoded, _ := json.Marshal(list)
	if strings.Contains(string(encoded), "secret-token") {
		t.Fatal("agent token leaked in list response")
	}

	ctx := context.Background()
	if _, err := svc.Check(ctx, view.ID); err != nil {
		t.Fatalf("check failed: %v", err)
	}
	loaded, err := svc.load(view.ID)
	if err != nil || loaded.LastStatus != "online" || loaded.LastSeen == nil {
		t.Fatalf("agent status not updated: %+v err=%v", loaded, err)
	}

	// Updating without token preserves the stored token.
	updated, err := svc.Update(view.ID, Input{Name: "remote-1b", BaseURL: agentServer.URL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "remote-1b" || !updated.HasToken {
		t.Fatalf("unexpected updated view: %+v", updated)
	}
	if _, err := svc.Check(ctx, view.ID); err != nil {
		t.Fatalf("check after update failed (token lost?): %v", err)
	}

	if _, err := svc.GameAction(ctx, view.ID, "start", "Master", "admin"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotAction := action
	mu.Unlock()
	if gotAction != "start:Master" {
		t.Fatalf("action = %q", gotAction)
	}

	if _, err := svc.Console(ctx, view.ID, "Master", "c_save()", "admin"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotCommands := commands
	mu.Unlock()
	if gotCommands != 1 {
		t.Fatalf("commands = %d", gotCommands)
	}
	var record model.ConsoleRecord
	if err := db.Where("cluster_name = ? AND command = ?", "remote-1b", "c_save()").First(&record).Error; err != nil {
		t.Fatalf("audit record missing: %v", err)
	}
	if record.Operator != "admin" || !record.Success {
		t.Fatalf("unexpected audit record: %+v", record)
	}

	if _, err := svc.ListBackups(ctx, view.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RestoreBackup(ctx, view.ID, "../evil.zip"); err == nil {
		t.Fatal("restore traversal should be rejected")
	}
	if _, err := svc.CreateBackup(ctx, view.ID, "backup-1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(view.ID); err != nil {
		t.Fatal(err)
	}
}
