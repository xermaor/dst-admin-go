package playerstate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"

	lua "github.com/yuin/gopher-lua"
	"gorm.io/gorm"
)

type stubDstConfig struct {
	cfg dstConfig.DstConfig
}

func (s *stubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) { return s.cfg, nil }
func (s *stubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error  { return nil }

type fakeProcess struct {
	mu         sync.Mutex
	running    map[string]bool
	commands   []string
	hook       func(cluster, level, command string) error
	commandErr error
}

func (f *fakeProcess) SessionName(cluster, level string) string { return cluster + "_" + level }
func (f *fakeProcess) Start(cluster, level string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[cluster+":"+level] = true
	return nil
}
func (f *fakeProcess) Stop(cluster, level string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[cluster+":"+level] = false
	return nil
}
func (f *fakeProcess) StartAll(string) error { return nil }
func (f *fakeProcess) StopAll(string) error  { return nil }
func (f *fakeProcess) Status(cluster, level string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[cluster+":"+level], nil
}
func (f *fakeProcess) Command(cluster, level, command string) error {
	f.mu.Lock()
	f.commands = append(f.commands, command)
	hook := f.hook
	commandErr := f.commandErr
	f.mu.Unlock()
	if hook != nil {
		if err := hook(cluster, level, command); err != nil {
			return err
		}
	}
	return commandErr
}
func (f *fakeProcess) PsAuxSpecified(string, string) game.DstPsAux { return game.DstPsAux{} }

func (f *fakeProcess) commandCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.commands)
}

func (f *fakeProcess) setRunning(cluster, level string, running bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running[cluster+":"+level] = running
}

var ridPattern = regexp.MustCompile(`rid="([0-9a-fA-F]+)"`)

func requestIDFromCommand(t *testing.T, command string) string {
	t.Helper()
	m := ridPattern.FindStringSubmatch(command)
	if len(m) != 2 {
		t.Fatalf("request id not found in command: %q", command)
	}
	return m[1]
}

func writeMarker(logPath, requestID, payload string) error {
	line := "[09:00:00]: " + snapshotMarkerPrefix + requestID + "@@" + payload + snapshotMarkerSuffix + "\n"
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

func setupService(t *testing.T, worlds ...string) (*Service, *fakeProcess, *archive.PathResolver, *gorm.DB, string) {
	t.Helper()
	if len(worlds) == 0 {
		worlds = []string{"Master"}
	}
	dir, err := os.MkdirTemp("", "playerstate-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	cfg := &config.Config{DataDir: dir, Db: "test.db"}
	stub := &stubDstConfig{cfg: dstConfig.DstConfig{
		Cluster:                 "Cluster_1",
		Force_install_dir:       filepath.Join(dir, "dst"),
		Persistent_storage_root: dir,
		Conf_dir:                "DoNotStarveTogether",
	}}
	resolver, err := archive.NewPathResolver(cfg, stub)
	if err != nil {
		t.Fatalf("resolver: %v", err)
	}
	clusterDir := resolver.ClusterPath("Cluster_1")
	if err := os.MkdirAll(clusterDir, 0o755); err != nil {
		t.Fatalf("mkdir cluster: %v", err)
	}
	items := make([]string, 0, len(worlds))
	for _, w := range worlds {
		name := w
		if w == "Master" {
			name = "Forest"
		}
		items = append(items, fmt.Sprintf(`{"name":%q,"file":%q}`, name, w))
		levelDir := resolver.LevelPath("Cluster_1", w)
		if err := os.MkdirAll(levelDir, 0o755); err != nil {
			t.Fatalf("mkdir level: %v", err)
		}
		for _, f := range []string{"leveldataoverride.lua", "modoverrides.lua", "server.ini"} {
			if err := os.WriteFile(filepath.Join(levelDir, f), nil, 0o644); err != nil {
				t.Fatalf("write %s: %v", f, err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(clusterDir, "level.json"), []byte(`{"levelList":[`+strings.Join(items, ",")+`]}`), 0o644); err != nil {
		t.Fatalf("write level.json: %v", err)
	}
	db, err := database.InitDB(cfg)
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	proc := &fakeProcess{running: map[string]bool{}}
	for _, w := range worlds {
		proc.running["Cluster_1:"+w] = true
	}
	lcu := levelConfig.NewLevelConfigUtils(resolver)
	levelSvc := level.NewLevelService(proc, stub, resolver, lcu)
	gameCfg := gameConfig.NewGameConfig(resolver, lcu)
	svc := NewService(cfg, db, stub, levelSvc, proc, resolver, gameCfg, nil)
	svc.pollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		_ = os.RemoveAll(dir)
	})
	return svc, proc, resolver, db, dir
}

func snapshotJSON(t *testing.T, players ...PlayerSnapshot) string {
	t.Helper()
	data, err := json.Marshal(snapshotPayload{SchemaVersion: 1, Players: players})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	return string(data)
}

func TestParseSnapshotPayloadEscaping(t *testing.T) {
	raw := []byte(`{"schemaVersion":1,"players":[{"kuId":"KU_a","name":"line1\nline2 \"q\" \\ \u0001","health":{"current":150,"max":150,"percent":100}}]}`)
	payload, err := parseSnapshotPayload(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(payload.Players) != 1 {
		t.Fatalf("players = %d", len(payload.Players))
	}
	want := "line1\nline2 \"q\" \\ \x01"
	if payload.Players[0].Name != want {
		t.Fatalf("name = %q, want %q", payload.Players[0].Name, want)
	}
	if _, err := parseSnapshotPayload([]byte(`{"schemaVersion":1,"error":"boom"}`)); err == nil {
		t.Fatal("expected script error to fail parse")
	}
	if _, err := parseSnapshotPayload([]byte(`{"schemaVersion":2,"players":[]}`)); err == nil {
		t.Fatal("expected schema mismatch to fail parse")
	}
	if _, err := parseSnapshotPayload([]byte(`{bad`)); err == nil {
		t.Fatal("expected malformed json to fail parse")
	}
}

func TestParseSnapshotPayloadWorldInfo(t *testing.T) {
	raw := []byte(`{"schemaVersion":1,"world":{"day":12,"time":0.5,"timeInPhase":0.25,"phase":"dusk","isCave":false,"season":"winter","elapsedDaysInSeason":3,"remainingDaysInSeason":17,"seasonProgress":0.15,"moonPhase":"full","isWaxingMoon":false,"isFullMoon":true,"isNewMoon":false,"temperature":-3.5,"moisture":0.2,"wetness":0.4,"precipitation":"snow","isRaining":false,"isSnowing":true,"isLunarHailing":false,"isAcidRaining":false,"snowLevel":0.6,"isSnowCovered":true,"isAlterAwake":false,"nightmarePhase":"none"},"players":[]}`)
	payload, err := parseSnapshotPayload(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	world := payload.World
	if !world.HasData() || world.Day != 12 || world.Time != 0.5 || world.TimeInPhase != 0.25 || world.Phase != "dusk" ||
		world.Season != "winter" || world.RemainingDaysInSeason != 17 || world.MoonPhase != "full" || !world.IsFullMoon ||
		world.Temperature != -3.5 || world.Precipitation != "snow" || !world.IsSnowing || world.SnowLevel != 0.6 || !world.IsSnowCovered {
		t.Fatalf("unexpected world info: %+v", world)
	}
	cmd := buildSnapshotCommand("rid")
	for _, field := range []string{"pair('world'", "timeInPhase", "remainingDaysInSeason", "moonPhase", "precipitation", "snowLevel"} {
		if !strings.Contains(cmd, field) {
			t.Fatalf("snapshot command missing %q", field)
		}
	}
}

func TestReadMarkerChunkedMultiline(t *testing.T) {
	dir, err := os.MkdirTemp("", "playerstate-marker-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(dir)
	logPath := filepath.Join(dir, "server_log.txt")
	if err := os.WriteFile(logPath, []byte("old log line\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	offset := int64(len("old log line\n"))
	rid := "abcdef0123456789"
	payload := "{\"schemaVersion\":1,\n\"players\":[{\"name\":\"a\\\"b\\n\\t\\u0001\"}]}"
	line := "prefix @@DSTADMIN@@" + rid + "@@" + payload + "@@END@@ suffix\n"
	go func() {
		time.Sleep(15 * time.Millisecond)
		f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		defer f.Close()
		for _, chunk := range []string{line[:20], line[20:55], line[55:]} {
			_, _ = f.WriteString(chunk)
			time.Sleep(5 * time.Millisecond)
		}
	}()
	got, err := readMarker(context.Background(), logPath, rid, offset, time.Second, 3*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("readMarker: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("payload = %q, want %q", got, payload)
	}
}

func TestReadMarkerRotation(t *testing.T) {
	dir, err := os.MkdirTemp("", "playerstate-rotate-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	defer os.RemoveAll(dir)
	logPath := filepath.Join(dir, "server_log.txt")
	initial := strings.Repeat("x", 400) + "\n"
	if err := os.WriteFile(logPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	offset := int64(len(initial))
	rid := "1111222233334444"
	payload := `{"schemaVersion":1,"players":[]}`
	line := "@@DSTADMIN@@" + rid + "@@" + payload + "@@END@@\n"
	go func() {
		time.Sleep(15 * time.Millisecond)
		_ = os.WriteFile(logPath, []byte(line), 0o644)
	}()
	got, err := readMarker(context.Background(), logPath, rid, offset, time.Second, 3*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("readMarker: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("payload = %q, want %q", got, payload)
	}
}

func TestSnapshotWorldSuccessCacheAndRoles(t *testing.T) {
	svc, proc, resolver, _, _ := setupService(t, "Master")
	if err := os.WriteFile(resolver.AdminlistPath("Cluster_1"), []byte("KU_alice\n"), 0o644); err != nil {
		t.Fatalf("adminlist: %v", err)
	}
	logPath := resolver.ServerLogPath("Cluster_1", "Master")
	payload := snapshotJSON(t, PlayerSnapshot{
		KuID:    "KU_alice",
		SteamID: "7656",
		Name:    "Alice",
		Prefab:  "wilson",
		Health:  Vital{Current: new(float64(150)), Max: new(float64(150)), Percent: new(float64(100))},
	})
	proc.hook = func(cluster, level, command string) error {
		rid := requestIDFromCommand(t, command)
		go func() {
			time.Sleep(15 * time.Millisecond)
			_ = writeMarker(logPath, rid, payload)
		}()
		return nil
	}

	snap, err := svc.SnapshotWorld(context.Background(), "Master")
	if err != nil {
		t.Fatalf("SnapshotWorld: %v", err)
	}
	if snap.WorldUUID != "Master" || len(snap.Players) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	p := snap.Players[0]
	if p.WorldUUID != "Master" || p.Name != "Alice" || len(p.Roles) != 1 || p.Roles[0] != "admin" {
		t.Fatalf("player = %+v", p)
	}
	if proc.commandCount() != 1 {
		t.Fatalf("commands = %d", proc.commandCount())
	}
	// Cache hit should not send another command.
	cached, err := svc.SnapshotWorld(context.Background(), "Master")
	if err != nil {
		t.Fatalf("cached SnapshotWorld: %v", err)
	}
	if proc.commandCount() != 1 {
		t.Fatalf("commands after cache = %d", proc.commandCount())
	}
	if !cached.RequestedAt.Equal(snap.RequestedAt) {
		t.Fatalf("cached requestedAt changed: %v vs %v", cached.RequestedAt, snap.RequestedAt)
	}
}

func TestSnapshotDoesNotCrossClusters(t *testing.T) {
	svc, proc, resolver, _, _ := setupService(t, "Master")
	svc.cacheTTL = time.Minute
	if err := os.CopyFS(resolver.ClusterPath("Forest"), os.DirFS(resolver.ClusterPath("Cluster_1"))); err != nil {
		t.Fatal(err)
	}
	proc.setRunning("Forest", "Master", true)
	proc.hook = func(cluster, level, command string) error {
		return writeMarker(resolver.ServerLogPath(cluster, level), requestIDFromCommand(t, command), snapshotJSON(t, PlayerSnapshot{KuID: "KU_" + cluster}))
	}
	for _, cluster := range []string{"Cluster_1", "Forest", "Cluster_1"} {
		snap, err := svc.SnapshotWorld(dstConfig.WithCluster(context.Background(), cluster), "Master")
		if err != nil || len(snap.Players) != 1 || snap.Players[0].KuID != "KU_"+cluster {
			t.Fatalf("snapshot for %s: %+v, %v", cluster, snap, err)
		}
	}
	if proc.commandCount() != 2 {
		t.Fatalf("expected a separate cache entry per cluster, got %d commands", proc.commandCount())
	}
}

func TestSnapshotWorldSingleflight(t *testing.T) {
	svc, proc, resolver, _, _ := setupService(t, "Master")
	// Cache avoids a late-starting goroutine issuing a second command after the
	// first flight completes under heavy parallel test load.
	svc.SetCacheTTL(time.Second)
	logPath := resolver.ServerLogPath("Cluster_1", "Master")
	payload := snapshotJSON(t, PlayerSnapshot{KuID: "KU_alice", Name: "Alice"})
	proc.hook = func(cluster, level, command string) error {
		rid := requestIDFromCommand(t, command)
		go func() {
			time.Sleep(40 * time.Millisecond)
			_ = writeMarker(logPath, rid, payload)
		}()
		return nil
	}
	const callers = 5
	results := make([]WorldSnapshot, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = svc.SnapshotWorld(context.Background(), "Master")
		}(i)
	}
	wg.Wait()
	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("caller %d err: %v", i, errs[i])
		}
		if !results[i].RequestedAt.Equal(results[0].RequestedAt) || len(results[i].Players) != 1 {
			t.Fatalf("caller %d result = %+v", i, results[i])
		}
	}
	if proc.commandCount() != 1 {
		t.Fatalf("commands = %d, want 1", proc.commandCount())
	}
}

func TestSnapshotWorldTimeoutAndStopped(t *testing.T) {
	svc, proc, _, _, _ := setupService(t, "Master")
	svc.SetCommandTimeout(60 * time.Millisecond)
	// No hook: marker never arrives.
	_, err := svc.SnapshotWorld(context.Background(), "Master")
	appErr, ok := apperrors.As(err)
	if !ok || appErr.HTTPStatus != 504 || appErr.ErrorCode != apperrors.ERR_SNAPSHOT_TIMEOUT {
		t.Fatalf("timeout error = %v", err)
	}

	proc.setRunning("Cluster_1", "Master", false)
	_, err = svc.SnapshotWorld(context.Background(), "Master")
	appErr, ok = apperrors.As(err)
	if !ok || appErr.HTTPStatus != 409 || appErr.ErrorCode != apperrors.ERR_WORLD_NOT_RUNNING {
		t.Fatalf("stopped error = %v", err)
	}
	_, err = svc.SnapshotWorld(context.Background(), "Missing")
	appErr, ok = apperrors.As(err)
	if !ok || appErr.HTTPStatus != 404 {
		t.Fatalf("missing world error = %v", err)
	}
}

func TestOnlineAggregatePreservesSuccessfulWorlds(t *testing.T) {
	svc, proc, resolver, _, _ := setupService(t, "Master", "Caves")
	svc.SetCommandTimeout(80 * time.Millisecond)
	masterLog := resolver.ServerLogPath("Cluster_1", "Master")
	payload := snapshotJSON(t, PlayerSnapshot{KuID: "KU_alice", Name: "Alice"})
	proc.hook = func(cluster, world, command string) error {
		if world != "Master" {
			return nil // Caves never responds -> timeout.
		}
		rid := requestIDFromCommand(t, command)
		go func() {
			_ = writeMarker(masterLog, rid, payload)
		}()
		return nil
	}
	result, err := svc.Online(context.Background(), "")
	if err != nil {
		t.Fatalf("Online: %v", err)
	}
	if len(result.Worlds) != 1 || result.Worlds[0].WorldUUID != "Master" || len(result.Worlds[0].Players) != 1 {
		t.Fatalf("worlds = %+v", result.Worlds)
	}
	if len(result.Errors) != 1 || result.Errors[0].WorldUUID != "Caves" || result.Errors[0].ErrorCode != apperrors.ERR_SNAPSHOT_TIMEOUT {
		t.Fatalf("errors = %+v", result.Errors)
	}
}

func TestListPlayersFilters(t *testing.T) {
	svc, proc, resolver, db, _ := setupService(t, "Master")
	// Persisted-list assertions run without live worlds to avoid snapshot waits.
	proc.setRunning("Cluster_1", "Master", false)
	now := time.Now()
	rows := []any{
		&model.Connect{KuId: "KU_1", Name: "Alice", SteamId: "111", Ip: "10.0.0.1", ClusterName: "Cluster_1"},
		&model.Connect{KuId: "KU_2", Name: "Bob", SteamId: "222", Ip: "10.0.0.2", ClusterName: "Cluster_1", Model: gorm.Model{CreatedAt: now.Add(time.Minute)}},
		&model.Connect{Name: "Legacy", SteamId: "333", ClusterName: "Cluster_1"},
		&model.PlayerLog{KuId: "KU_1", Name: "Alice", Role: "wilson", Action: "[JoinAnnouncement]", ClusterName: "Cluster_1"},
		&model.PlayerLog{KuId: "KU_2", Name: "Bob", Role: "willow", Action: "[JoinAnnouncement]", ClusterName: "Cluster_1"},
	}
	for _, row := range rows {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := os.WriteFile(resolver.AdminlistPath("Cluster_1"), []byte("KU_1\n"), 0o644); err != nil {
		t.Fatalf("adminlist: %v", err)
	}
	if err := os.WriteFile(resolver.BlacklistPath("Cluster_1"), []byte("222\n"), 0o644); err != nil {
		t.Fatalf("blacklist: %v", err)
	}

	items, total, err := svc.ListPlayers(context.Background(), PlayerFilter{Query: "ali"})
	if err != nil || total != 1 || len(items) != 1 || items[0].KuID != "KU_1" {
		t.Fatalf("query filter items=%+v total=%d err=%v", items, total, err)
	}
	if !hasRole(items[0].Roles, "admin") || items[0].Prefab != "wilson" || items[0].IP != "10.0.0.1" {
		t.Fatalf("K1 identity = %+v", items[0])
	}
	items, total, err = svc.ListPlayers(context.Background(), PlayerFilter{Status: "banned"})
	if err != nil || total != 1 || items[0].KuID != "KU_2" || !hasRole(items[0].Roles, "banned") {
		t.Fatalf("banned filter items=%+v total=%d err=%v", items, total, err)
	}
	items, total, err = svc.ListPlayers(context.Background(), PlayerFilter{Role: "willow"})
	if err != nil || total != 1 || items[0].KuID != "KU_2" {
		t.Fatalf("role filter items=%+v total=%d err=%v", items, total, err)
	}
	// Pagination.
	items, total, err = svc.ListPlayers(context.Background(), PlayerFilter{Page: 1, PageSize: 2})
	if err != nil || total != 3 || len(items) != 2 {
		t.Fatalf("page1 items=%+v total=%d err=%v", items, total, err)
	}
	items, total, err = svc.ListPlayers(context.Background(), PlayerFilter{Page: 2, PageSize: 2})
	if err != nil || total != 3 || len(items) != 1 {
		t.Fatalf("page2 items=%+v total=%d err=%v", items, total, err)
	}
	if _, _, err = svc.ListPlayers(context.Background(), PlayerFilter{Status: "bogus"}); err == nil {
		t.Fatal("expected invalid status error")
	}

	// Online/offline filter queries running worlds and merges snapshots.
	proc.setRunning("Cluster_1", "Master", true)
	logPath := resolver.ServerLogPath("Cluster_1", "Master")
	payload := snapshotJSON(t, PlayerSnapshot{KuID: "KU_1", Name: "Alice", Prefab: "wilson"})
	proc.hook = func(cluster, world, command string) error {
		rid := requestIDFromCommand(t, command)
		go func() { _ = writeMarker(logPath, rid, payload) }()
		return nil
	}
	items, total, err = svc.ListPlayers(context.Background(), PlayerFilter{Status: "online"})
	if err != nil || total != 1 || items[0].KuID != "KU_1" || !items[0].Online {
		t.Fatalf("online filter items=%+v total=%d err=%v", items, total, err)
	}
	items, total, err = svc.ListPlayers(context.Background(), PlayerFilter{Status: "offline"})
	if err != nil || total != 2 {
		t.Fatalf("offline filter total=%d items=%+v err=%v", total, items, err)
	}
	for _, item := range items {
		if item.KuID == "KU_1" {
			t.Fatalf("online player matched offline filter: %+v", item)
		}
	}
}

func TestListPlayersMergesSnapshotsBeforeFilterAndSort(t *testing.T) {
	svc, proc, resolver, db, _ := setupService(t, "Master", "Caves")
	rows := []any{
		&model.Connect{KuId: "KU_offline", Name: "Offline", SteamId: "111", ClusterName: "Cluster_1"},
		&model.PlayerOperation{KuID: "KU_offline", Name: "Offline", Action: "set_godmode", WorldUUID: "Master", ClusterName: "Cluster_1", Status: "confirmed"},
		&model.Connect{KuId: "KU_caves", Name: "CavesDweller", SteamId: "222", ClusterName: "Cluster_1"},
		&model.PlayerOperation{KuID: "KU_caves", Name: "CavesDweller", Action: "set_godmode", WorldUUID: "Master", ClusterName: "Cluster_1", Status: "confirmed"},
	}
	for _, row := range rows {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := os.WriteFile(resolver.AdminlistPath("Cluster_1"), []byte("KU_admin\n"), 0o644); err != nil {
		t.Fatalf("adminlist: %v", err)
	}

	payloads := map[string]string{
		"Master": snapshotJSON(t,
			PlayerSnapshot{KuID: "KU_online", Name: "Online", Prefab: "wilson"},
			PlayerSnapshot{KuID: "KU_admin", Name: "OnlineAdmin", Prefab: "wx78"},
		),
		"Caves": snapshotJSON(t,
			PlayerSnapshot{KuID: "KU_caves", Name: "CavesDweller", Prefab: "willow"},
		),
	}
	proc.hook = func(cluster, world, command string) error {
		ridMatch := ridPattern.FindStringSubmatch(command)
		if len(ridMatch) != 2 {
			return fmt.Errorf("request id not found in command")
		}
		logPath := resolver.ServerLogPath(cluster, world)
		payload := payloads[world]
		go func() {
			_ = writeMarker(logPath, ridMatch[1], payload)
		}()
		return nil
	}

	items, total, err := svc.ListPlayers(context.Background(), PlayerFilter{})
	if err != nil {
		t.Fatalf("default list: %v", err)
	}
	if total != 4 || len(items) != 4 {
		t.Fatalf("default list total=%d items=%+v", total, items)
	}
	byKuID := make(map[string]Identity, len(items))
	for _, item := range items {
		byKuID[item.KuID] = item
	}
	if !byKuID["KU_online"].Online || byKuID["KU_online"].WorldUUID != "Master" {
		t.Fatalf("KU_online = %+v", byKuID["KU_online"])
	}
	if !byKuID["KU_admin"].Online || byKuID["KU_admin"].WorldUUID != "Master" || !hasRole(byKuID["KU_admin"].Roles, "admin") {
		t.Fatalf("KU_admin = %+v", byKuID["KU_admin"])
	}
	if !byKuID["KU_caves"].Online || byKuID["KU_caves"].WorldUUID != "Caves" || byKuID["KU_caves"].LastWorld != "Master" {
		t.Fatalf("KU_caves = %+v", byKuID["KU_caves"])
	}
	if byKuID["KU_offline"].Online || byKuID["KU_offline"].WorldUUID != "" || byKuID["KU_offline"].LastWorld != "Master" {
		t.Fatalf("KU_offline = %+v", byKuID["KU_offline"])
	}
	for i := range 3 {
		if !items[i].Online {
			t.Fatalf("expected online players first, got %+v", items)
		}
	}
	if items[3].KuID != "KU_offline" || items[3].Online {
		t.Fatalf("expected offline player last, got %+v", items)
	}
	if commands := proc.commandCount(); commands != 2 {
		t.Fatalf("snapshot commands = %d, want 2", commands)
	}
	// Repeated default list calls reuse the existing snapshot cache.
	if _, _, err := svc.ListPlayers(context.Background(), PlayerFilter{}); err != nil {
		t.Fatalf("cached list: %v", err)
	}
	if commands := proc.commandCount(); commands != 2 {
		t.Fatalf("snapshot commands after cached list = %d, want 2", commands)
	}

	adminItems, total, err := svc.ListPlayers(context.Background(), PlayerFilter{Status: "admin"})
	if err != nil || total != 1 || len(adminItems) != 1 || adminItems[0].KuID != "KU_admin" || !adminItems[0].Online {
		t.Fatalf("admin filter items=%+v total=%d err=%v", adminItems, total, err)
	}
	onlineItems, total, err := svc.ListPlayers(context.Background(), PlayerFilter{Status: "online"})
	if err != nil || total != 3 || len(onlineItems) != 3 {
		t.Fatalf("online filter items=%+v total=%d err=%v", onlineItems, total, err)
	}
	offlineItems, total, err := svc.ListPlayers(context.Background(), PlayerFilter{Status: "offline"})
	if err != nil || total != 1 || len(offlineItems) != 1 || offlineItems[0].KuID != "KU_offline" {
		t.Fatalf("offline filter items=%+v total=%d err=%v", offlineItems, total, err)
	}
	masterItems, total, err := svc.ListPlayers(context.Background(), PlayerFilter{World: "Master"})
	if err != nil || total != 3 || len(masterItems) != 3 {
		t.Fatalf("master world items=%+v total=%d err=%v", masterItems, total, err)
	}
	for _, item := range masterItems {
		if item.KuID == "KU_caves" {
			t.Fatalf("online caves player matched master world filter: %+v", item)
		}
	}
	cavesItems, total, err := svc.ListPlayers(context.Background(), PlayerFilter{World: "Caves"})
	if err != nil || total != 1 || len(cavesItems) != 1 || cavesItems[0].KuID != "KU_caves" {
		t.Fatalf("caves world items=%+v total=%d err=%v", cavesItems, total, err)
	}
	masterOnline, total, err := svc.ListPlayers(context.Background(), PlayerFilter{Status: "online", World: "Master"})
	if err != nil || total != 2 || len(masterOnline) != 2 {
		t.Fatalf("master online items=%+v total=%d err=%v", masterOnline, total, err)
	}
	masterOffline, total, err := svc.ListPlayers(context.Background(), PlayerFilter{Status: "offline", World: "Master"})
	if err != nil || total != 1 || len(masterOffline) != 1 || masterOffline[0].KuID != "KU_offline" {
		t.Fatalf("master offline items=%+v total=%d err=%v", masterOffline, total, err)
	}
}

func TestHistoryMergeFilterAndPagination(t *testing.T) {
	svc, _, _, db, _ := setupService(t, "Master")
	base := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	logRow := model.PlayerLog{KuId: "KU_hist", Name: "Hist", Role: "wilson", Action: "[DeathAnnouncement]", ActionDesc: "died", ClusterName: "Cluster_1"}
	logRow.CreatedAt = base.Add(2 * time.Minute)
	connRow := model.Connect{KuId: "KU_hist", Name: "Hist", SteamId: "999", ClusterName: "Cluster_1"}
	connRow.CreatedAt = base.Add(1 * time.Minute)
	spawnRow := model.Spawn{Name: "Hist", Role: "wilson", ClusterName: "Cluster_1"}
	spawnRow.CreatedAt = base.Add(3 * time.Minute)
	opRow := model.PlayerOperation{KuID: "KU_hist", Name: "Hist", Action: "set_godmode", WorldUUID: "Master", ClusterName: "Cluster_1", Status: "confirmed"}
	opRow.CreatedAt = base.Add(4 * time.Minute)
	regenRow := model.Regenerate{ClusterName: "Cluster_1"}
	regenRow.CreatedAt = base.Add(5 * time.Minute)
	for _, row := range []any{&logRow, &connRow, &spawnRow, &opRow, &regenRow} {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	events, total, err := svc.History(context.Background(), "KU_hist", HistoryFilter{})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if total != 5 || len(events) != 5 {
		t.Fatalf("events=%+v total=%d", events, total)
	}
	// Newest first: regenerate, operation, spawn, log, connect.
	wantTypes := []string{"regenerate", "operation", "spawn", "log", "connect"}
	for i, want := range wantTypes {
		if events[i].Type != want {
			t.Fatalf("event[%d].Type = %q, want %q (events=%+v)", i, events[i].Type, want, events)
		}
		if _, err := time.Parse(time.RFC3339, events[i].Time); err != nil {
			t.Fatalf("event[%d].Time = %q: %v", i, events[i].Time, err)
		}
	}
	if events[1].WorldUUID != "Master" || !strings.Contains(events[1].Detail, "set_godmode") {
		t.Fatalf("operation event = %+v", events[1])
	}

	ops, total, err := svc.History(context.Background(), "KU_hist", HistoryFilter{Types: []string{"operation"}})
	if err != nil || total != 1 || len(ops) != 1 || ops[0].Type != "operation" {
		t.Fatalf("types filter events=%+v total=%d err=%v", ops, total, err)
	}
	page, total, err := svc.History(context.Background(), "KU_hist", HistoryFilter{Page: 2, PageSize: 2})
	if err != nil || total != 5 || len(page) != 2 || page[0].Type != "spawn" {
		t.Fatalf("pagination events=%+v total=%d err=%v", page, total, err)
	}
	from := base.Add(3 * time.Minute)
	to := base.Add(4 * time.Minute)
	ranged, total, err := svc.History(context.Background(), "KU_hist", HistoryFilter{From: &from, To: &to})
	if err != nil || total != 2 {
		t.Fatalf("range events=%+v total=%d err=%v", ranged, total, err)
	}
	if _, _, err := svc.History(context.Background(), "bad", HistoryFilter{}); err == nil {
		t.Fatal("expected invalid kuId error")
	}
}

func TestGetPlayerOnlineOfflineAndNotFound(t *testing.T) {
	svc, proc, resolver, db, _ := setupService(t, "Master")
	if err := db.Create(&model.Connect{KuId: "KU_1", Name: "Alice", SteamId: "111", ClusterName: "Cluster_1"}).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := db.Create(&model.Connect{KuId: "KU_2", Name: "Bob", SteamId: "222", ClusterName: "Cluster_1"}).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	logPath := resolver.ServerLogPath("Cluster_1", "Master")
	payload := snapshotJSON(t, PlayerSnapshot{KuID: "KU_1", Name: "Alice", Prefab: "wilson"})
	proc.hook = func(cluster, world, command string) error {
		rid := requestIDFromCommand(t, command)
		go func() { _ = writeMarker(logPath, rid, payload) }()
		return nil
	}
	detail, err := svc.GetPlayer(context.Background(), "KU_1", "Master")
	if err != nil {
		t.Fatalf("GetPlayer online: %v", err)
	}
	if !detail.Online || detail.Snapshot == nil || detail.Identity.Name != "Alice" || detail.Identity.SteamID != "111" {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.RecentEvents == nil {
		t.Fatal("recent events should be non-nil")
	}

	detail, err = svc.GetPlayer(context.Background(), "KU_2", "Master")
	if err != nil {
		t.Fatalf("GetPlayer offline: %v", err)
	}
	if detail.Online || detail.Snapshot != nil || detail.Identity.Name != "Bob" {
		t.Fatalf("offline detail = %+v", detail)
	}

	_, err = svc.GetPlayer(context.Background(), "KU_missing", "Master")
	appErr, ok := apperrors.As(err)
	if !ok || appErr.HTTPStatus != 404 || appErr.ErrorCode != apperrors.ERR_PLAYER_NOT_FOUND {
		t.Fatalf("missing player err = %v", err)
	}
	_, err = svc.GetPlayer(context.Background(), "bad", "Master")
	appErr, ok = apperrors.As(err)
	if !ok || appErr.HTTPStatus != 400 || appErr.ErrorCode != apperrors.ERR_INVALID_PARAMS {
		t.Fatalf("invalid kuId err = %v", err)
	}
	if _, err := svc.Inventory(context.Background(), "KU_1"); err == nil {
		t.Fatal("expected inventory unavailable error without service")
	}
}

func TestSnapshotCommandSingleLineAndMarker(t *testing.T) {
	cmd := buildSnapshotCommand("deadbeef")
	if strings.Contains(cmd, "\n") || strings.Contains(cmd, "\r") {
		t.Fatal("snapshot command must be single line")
	}
	if strings.Contains(cmd, snapshotRequestSlot) {
		t.Fatal("request id placeholder not replaced")
	}
	if !strings.Contains(cmd, "@@DSTADMIN@@") || !strings.Contains(cmd, "schemaVersion") || !strings.Contains(cmd, "pcall") {
		t.Fatal("snapshot script missing marker/schema/pcall")
	}
}

func TestSnapshotScriptExecutesWithGopherLua(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	player := L.NewTable()
	L.SetField(player, "userid", lua.LString("KU_esc"))
	L.SetField(player, "name", lua.LString("A \"quoted\"\nname\t\x01"))
	L.SetField(player, "prefab", lua.LString("wilson"))
	components := L.NewTable()
	health := L.NewTable()
	L.SetField(health, "currenthealth", lua.LNumber(75))
	L.SetField(health, "maxhealth", lua.LNumber(100))
	L.SetField(components, "health", health)
	L.SetField(player, "components", components)
	all := L.NewTable()
	L.RawSetInt(all, 1, player)
	L.SetGlobal("AllPlayers", all)

	var output string
	L.SetGlobal("print", L.NewFunction(func(state *lua.LState) int {
		if state.GetTop() > 0 {
			output = state.Get(1).String()
		}
		return 0
	}))
	if err := L.DoString(buildSnapshotCommand("aabbccdd")); err != nil {
		t.Fatalf("lua execution: %v", err)
	}
	prefix := "@@DSTADMIN@@aabbccdd@@"
	if !strings.HasPrefix(output, prefix) || !strings.HasSuffix(output, "@@END@@") {
		t.Fatalf("marker output = %q", output)
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(output, prefix), "@@END@@")
	payload, err := parseSnapshotPayload([]byte(raw))
	if err != nil {
		t.Fatalf("parse lua payload %q: %v", raw, err)
	}
	if len(payload.Players) != 1 {
		t.Fatalf("players = %+v", payload.Players)
	}
	if payload.Players[0].KuID != "KU_esc" || payload.Players[0].Name != "A \"quoted\"\nname\t\x01" {
		t.Fatalf("escaped player = %+v", payload.Players[0])
	}
	if payload.Players[0].GameplayState != "active" || payload.Players[0].Fields["health"].Availability != "known" {
		t.Fatalf("gameplay metadata = %+v", payload.Players[0])
	}
	if payload.Players[0].Health.Current == nil || *payload.Players[0].Health.Current != 75 ||
		payload.Players[0].Fields["hunger"].Availability != "unavailable" ||
		payload.Players[0].Fields["hunger"].Reason != "COMPONENT_NOT_FOUND" {
		t.Fatalf("field states = %+v", payload.Players[0])
	}
}

func TestInventoryScriptExecutesWithGopherLua(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	player := L.NewTable()
	L.SetField(player, "userid", lua.LString("KU_test"))
	L.SetField(player, "prefab", lua.LString("wilson"))
	components := L.NewTable()
	inventory := L.NewTable()
	L.SetField(components, "inventory", inventory)
	L.SetField(player, "components", components)
	itemSlots := L.NewTable()
	logItem := L.NewTable()
	L.SetField(logItem, "prefab", lua.LString("log"))
	logComponents := L.NewTable()
	stackable := L.NewTable()
	L.SetField(stackable, "stacksize", lua.LNumber(3))
	L.SetField(logComponents, "stackable", stackable)
	L.SetField(logItem, "components", logComponents)
	L.RawSetInt(itemSlots, 1, logItem)
	L.SetField(inventory, "itemslots", itemSlots)
	L.SetField(inventory, "equipslots", L.NewTable())
	active := L.NewTable()
	L.SetField(active, "prefab", lua.LString("torch"))
	L.SetField(inventory, "activeitem", active)
	L.SetField(inventory, "maxslots", lua.LNumber(15))
	all := L.NewTable()
	L.RawSetInt(all, 1, player)
	L.SetGlobal("AllPlayers", all)
	L.SetGlobal("STRINGS", L.NewTable())

	var output string
	L.SetGlobal("print", L.NewFunction(func(state *lua.LState) int {
		if state.GetTop() > 0 {
			output = state.Get(1).String()
		}
		return 0
	}))
	cmd := buildInventoryCommand("aabbccdd", "KU_test")
	if strings.ContainsAny(cmd, "\r\n") {
		t.Fatalf("inventory command contains newline")
	}
	if err := L.DoString(cmd); err != nil {
		t.Fatalf("lua execution: %v", err)
	}
	prefix := "@@DSTADMIN@@aabbccdd@@"
	if !strings.HasPrefix(output, prefix) || !strings.HasSuffix(output, "@@END@@") {
		t.Fatalf("marker output = %q", output)
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(output, prefix), "@@END@@")
	payload, err := parseLiveInventoryPayload([]byte(raw))
	if err != nil {
		t.Fatalf("parse lua payload %q: %v", raw, err)
	}
	if payload.SchemaVersion != 1 || payload.Status != "complete" || payload.PlayerID != "KU_test" {
		t.Fatalf("payload = %+v", payload)
	}
	if len(payload.Inventory) != 1 || payload.Inventory[0].Prefab != "log" ||
		payload.Inventory[0].Count == nil || *payload.Inventory[0].Count != 3 {
		t.Fatalf("inventory = %+v", payload.Inventory)
	}
	if payload.ActiveItem == nil || payload.ActiveItem.Prefab != "torch" {
		t.Fatalf("active item = %+v", payload.ActiveItem)
	}
	if payload.SlotCount == nil || *payload.SlotCount != 15 || payload.Empty {
		t.Fatalf("slots/empty = %+v / %v", payload.SlotCount, payload.Empty)
	}
}
