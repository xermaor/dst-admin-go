package playerops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/idempotency"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/playerstate"
	"dst-admin-go/internal/service/room"
	"dst-admin-go/internal/service/runtime"
	"dst-admin-go/internal/worker"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type stubDstConfig struct {
	cluster string
}

func (s stubDstConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	cluster := s.cluster
	if cluster == "" {
		cluster = "Cluster_1"
	}
	return dstConfig.DstConfig{Cluster: cluster}, nil
}
func (s stubDstConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

type consoleCall struct {
	world     string
	command   string
	actor     string
	requestID string
}

type fakeConsole struct {
	mu    sync.Mutex
	calls []consoleCall
	err   error
}

func (f *fakeConsole) Console(ctx context.Context, uuid, command, actor, requestID string) (runtime.ConsoleResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, consoleCall{world: uuid, command: command, actor: actor, requestID: requestID})
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return runtime.ConsoleResult{WorldUUID: uuid, Command: command, Success: false, Message: err.Error()}, err
	}
	return runtime.ConsoleResult{WorldUUID: uuid, Command: command, Success: true, Message: "success", RecordedAt: time.Now().UTC()}, nil
}

func (f *fakeConsole) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeConsole) last() consoleCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return consoleCall{}
	}
	return f.calls[len(f.calls)-1]
}

type fakeState struct {
	mu            sync.Mutex
	before        map[string]playerstate.PlayerSnapshot
	after         map[string]playerstate.PlayerSnapshot
	worldErr      error
	getPlayerHook func(kuID, world string) (playerstate.PlayerDetail, error)
	snapHook      func(world string) (playerstate.WorldSnapshot, error)
	snapCalls     int
}

func (f *fakeState) GetPlayer(ctx context.Context, kuID, world string) (playerstate.PlayerDetail, error) {
	if f.getPlayerHook != nil {
		return f.getPlayerHook(kuID, world)
	}
	f.mu.Lock()
	snap, ok := f.before[kuID]
	f.mu.Unlock()
	if !ok || (world != "" && !strings.EqualFold(snap.WorldUUID, world)) {
		return playerstate.PlayerDetail{
			Online:   false,
			Identity: playerstate.Identity{KuID: kuID, Roles: []string{}},
		}, nil
	}
	copied := snap
	return playerstate.PlayerDetail{
		Online:   true,
		Snapshot: &copied,
		Identity: playerstate.Identity{KuID: kuID, Name: snap.Name, SteamID: snap.SteamID, Roles: []string{}},
	}, nil
}

func (f *fakeState) SnapshotWorld(ctx context.Context, world string) (playerstate.WorldSnapshot, error) {
	if f.snapHook != nil {
		return f.snapHook(world)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapCalls++
	if f.worldErr != nil {
		return playerstate.WorldSnapshot{}, f.worldErr
	}
	players := make([]playerstate.PlayerSnapshot, 0, len(f.after))
	for _, snap := range f.after {
		if snap.WorldUUID == "" || strings.EqualFold(snap.WorldUUID, world) {
			players = append(players, snap)
		}
	}
	return playerstate.WorldSnapshot{WorldUUID: world, RequestedAt: time.Now().UTC(), Players: players}, nil
}

type fakeRoom struct {
	mu           sync.Mutex
	lists        map[string][]string
	updates      int
	conflictOnce bool
	updateErr    error
}

func newFakeRoom() *fakeRoom {
	return &fakeRoom{lists: map[string][]string{}}
}

func roomETag(items []string) string {
	sum := sha256.Sum256([]byte(strings.Join(items, "\n")))
	return hex.EncodeToString(sum[:])
}

func (f *fakeRoom) GetAccessList(ctx context.Context, list string) (room.AccessListDTO, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := append([]string{}, f.lists[list]...)
	etag := roomETag(items)
	return room.AccessListDTO{List: list, Items: items, ETag: etag}, etag, nil
}

func (f *fakeRoom) UpdateAccessList(ctx context.Context, list, expectedETag string, items []string, actor, requestID string) (room.AccessListDTO, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	current := f.lists[list]
	if f.conflictOnce {
		f.conflictOnce = false
		f.lists[list] = append(append([]string{}, current...), "KU_concurrent")
		err := apperrors.PreconditionFailed(apperrors.ERR_VERSION_CONFLICT, "version conflict")
		return room.AccessListDTO{}, "", err
	}
	if expectedETag != roomETag(current) {
		return room.AccessListDTO{}, "", apperrors.PreconditionFailed(apperrors.ERR_VERSION_CONFLICT, "version conflict")
	}
	if f.updateErr != nil {
		return room.AccessListDTO{}, "", f.updateErr
	}
	stored := append([]string{}, items...)
	f.lists[list] = stored
	f.updates++
	etag := roomETag(stored)
	return room.AccessListDTO{List: list, Items: stored, ETag: etag}, etag, nil
}

func (f *fakeRoom) items(list string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.lists[list]...)
}

type testEnv struct {
	svc    *Service
	db     *gorm.DB
	jobs   *jobs.Service
	runner *worker.Runner
	audits *audit.Service
}

func newTestEnv(t *testing.T, state StateProvider, rt ConsoleExecutor, rm AccessListService) *testEnv {
	t.Helper()
	dir, err := os.MkdirTemp("", "playerops-test-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	cfg := &config.Config{DataDir: dir, Db: "test.db"}
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "test.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("open db: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("db handle: %v", err)
	}
	if err := db.AutoMigrate(&model.OperationJob{}, &model.IdempotencyRecord{}, &model.PlayerOperation{}, &model.AuditLog{}); err != nil {
		_ = sqlDB.Close()
		_ = os.RemoveAll(dir)
		t.Fatalf("migrate: %v", err)
	}
	jobSvc := jobs.NewService(db, nil)
	runner := worker.NewRunner(jobSvc, 2)
	runnerCtx, cancel := context.WithCancel(context.Background())
	runner.Start(runnerCtx)
	audits := audit.NewService(db)
	svc := NewService(cfg, db, stubDstConfig{}, state, rt, rm, jobSvc, runner, audits)
	t.Cleanup(func() {
		cancel()
		runner.Stop()
		_ = sqlDB.Close()
		_ = os.RemoveAll(dir)
	})
	return &testEnv{svc: svc, db: db, jobs: jobSvc, runner: runner, audits: audits}
}

func testSnapshot(kuID string, healthRatio float64) playerstate.PlayerSnapshot {
	const max = 150.0
	return playerstate.PlayerSnapshot{
		KuID:        kuID,
		SteamID:     "76561198000000000",
		Name:        "Name-" + kuID,
		Prefab:      "wilson",
		WorldUUID:   "Master",
		Day:         1,
		Health:      playerstate.Vital{Current: new(max * healthRatio), Max: new(max), Percent: new(healthRatio * 100)},
		Hunger:      playerstate.Vital{Current: new(float64(150)), Max: new(float64(150)), Percent: new(float64(100))},
		Sanity:      playerstate.Vital{Current: new(float64(200)), Max: new(float64(200)), Percent: new(float64(100))},
		Temperature: new(float64(25)),
		Moisture:    new(float64(0)),
		Position:    playerstate.Position{X: 0, Z: 0},
		Roles:       []string{},
	}
}

func appErrCode(t *testing.T, err error) *apperrors.AppError {
	t.Helper()
	ae, ok := apperrors.As(err)
	if !ok {
		t.Fatalf("expected AppError, got %v", err)
	}
	return ae
}

func TestCatalogMetadata(t *testing.T) {
	actions := Catalog()
	if len(actions) == 0 {
		t.Fatal("catalog empty")
	}
	seen := map[string]bool{}
	enabledGroups := map[string]bool{}
	for _, a := range actions {
		if seen[a.ID] {
			t.Fatalf("duplicate action id %q", a.ID)
		}
		seen[a.ID] = true
		if a.ID == "" || a.Group == "" || a.LabelKey == "" || a.DescriptionKey == "" {
			t.Errorf("action %q missing identity metadata: %+v", a.ID, a)
		}
		if a.Params == nil {
			t.Errorf("action %q params must be non-nil array", a.ID)
		}
		switch a.Group {
		case GroupVitals, GroupLifecycle, GroupMovement, GroupInventory, GroupCharacter, GroupModeration:
		default:
			t.Errorf("action %q has invalid group %q", a.ID, a.Group)
		}
		switch a.Risk {
		case RiskLow, RiskMedium, RiskHigh:
		default:
			t.Errorf("action %q has invalid risk %q", a.ID, a.Risk)
		}
		switch a.Verify {
		case VerifyNone, VerifySnapshot, VerifyMarker:
		default:
			t.Errorf("action %q has invalid verify %q", a.ID, a.Verify)
		}
		if a.Risk == RiskHigh {
			if !a.RequiresConfirm {
				t.Errorf("high risk action %q must require confirm", a.ID)
			}
			if !a.RequiresConfirmText || a.ConfirmText != a.ID {
				t.Errorf("high risk action %q must require confirmText=%q, got %v %q", a.ID, a.ID, a.RequiresConfirmText, a.ConfirmText)
			}
		}
		if a.Enabled {
			enabledGroups[a.Group] = true
			if a.Group != GroupModeration && !a.OnlineOnly {
				t.Errorf("online action %q must be onlineOnly", a.ID)
			}
		} else if strings.TrimSpace(a.VerificationNote) == "" {
			t.Errorf("disabled action %q must include verificationNote", a.ID)
		}
		for _, p := range a.Params {
			if p.Name == "" {
				t.Errorf("action %q has unnamed param", a.ID)
			}
			switch p.Type {
			case "number", "bool", "string", "array":
			default:
				t.Errorf("action %q param %q has invalid type %q", a.ID, p.Name, p.Type)
			}
		}
	}
	requiredEnabled := []string{
		"set_health", "set_hunger", "set_sanity", "set_temperature", "restore_vitals", "set_godmode",
		"kill", "respawn", "despawn", "kick", "teleport_to_player", "goto_poi",
		"give_item", "give_items", "drop_all", "grant_skill_xp", "reset_skill_tree", "repair_skill_sync",
		"set_wanda_age", "restore_woodie_human", "set_wurt_form", "set_player_hunger_rate",
		"give_character_supplies", "set_character_power",
		"admin_add", "admin_remove", "whitelist_add", "whitelist_remove", "ban", "unban",
	}
	for _, id := range requiredEnabled {
		meta, ok := Lookup(id)
		if !ok {
			t.Errorf("missing enabled action %q", id)
			continue
		}
		if !meta.Enabled {
			t.Errorf("action %q should be enabled", id)
		}
	}
	disabled := []string{
		"set_moisture", "teleport_to_coordinates", "remove_item", "message_player",
		"reset_player_save", "teleport_entity", "spawn_entity",
	}
	for _, id := range disabled {
		meta, ok := Lookup(id)
		if !ok {
			t.Errorf("missing disabled action %q", id)
			continue
		}
		if meta.Enabled {
			t.Errorf("action %q must be disabled", id)
		}
		if strings.TrimSpace(meta.VerificationNote) == "" {
			t.Errorf("disabled action %q missing verificationNote", id)
		}
	}
	for _, g := range []string{GroupVitals, GroupLifecycle, GroupMovement, GroupInventory, GroupCharacter, GroupModeration} {
		if !enabledGroups[g] {
			t.Errorf("no enabled actions in group %q", g)
		}
	}
	if _, ok := Lookup("does_not_exist"); ok {
		t.Fatal("unknown action lookup succeeded")
	}
	// Catalog returns a copy.
	c := Catalog()
	c[0].Enabled = false
	if !Catalog()[0].Enabled {
		t.Fatal("Catalog returned shared mutable slice")
	}
}

func TestValidateRequest(t *testing.T) {
	base := func() OperationRequest {
		return OperationRequest{
			WorldUUID: "Master",
			PlayerIDs: []string{"KU_1"},
			Action:    "set_health",
			Params:    map[string]any{"value": 0.5},
			Confirm:   true,
		}
	}
	t.Run("valid and defaults", func(t *testing.T) {
		meta, params, err := ValidateRequest(base())
		if err != nil {
			t.Fatalf("valid request rejected: %v", err)
		}
		if meta.ID != "set_health" || params["value"] != 0.5 {
			t.Fatalf("unexpected normalized: %+v %+v", meta, params)
		}
		req := OperationRequest{WorldUUID: "Master", PlayerIDs: []string{"KU_1"}, Action: "give_item", Params: map[string]any{"prefab": "twigs"}, Confirm: true}
		_, params, err = ValidateRequest(req)
		if err != nil {
			t.Fatalf("give_item default rejected: %v", err)
		}
		if params["amount"] != 1.0 {
			t.Fatalf("default amount = %#v, want 1.0", params["amount"])
		}
	})
	cases := []struct {
		name     string
		mutate   func(*OperationRequest)
		wantCode string
	}{
		{"unknown action", func(r *OperationRequest) { r.Action = "nope" }, apperrors.ERR_INVALID_ACTION},
		{"disabled action", func(r *OperationRequest) { r.Action = "set_moisture" }, apperrors.ERR_INVALID_ACTION},
		{"missing confirm", func(r *OperationRequest) { r.Confirm = false }, apperrors.ERR_CONFIRM_REQUIRED},
		{"world required", func(r *OperationRequest) { r.WorldUUID = "" }, apperrors.ERR_INVALID_PARAMS},
		{"bad world", func(r *OperationRequest) { r.WorldUUID = "../Master" }, apperrors.ERR_INVALID_PARAMS},
		{"value out of range high", func(r *OperationRequest) { r.Params["value"] = 1.1 }, apperrors.ERR_INVALID_PARAMS},
		{"value out of range low", func(r *OperationRequest) { r.Params["value"] = -0.1 }, apperrors.ERR_INVALID_PARAMS},
		{"value wrong type", func(r *OperationRequest) { r.Params["value"] = "0.5" }, apperrors.ERR_INVALID_PARAMS},
		{"value invalid number", func(r *OperationRequest) { r.Params["value"] = math.NaN() }, apperrors.ERR_INVALID_PARAMS},
		{"missing required param", func(r *OperationRequest) { r.Params = nil }, apperrors.ERR_INVALID_PARAMS},
		{"unknown param", func(r *OperationRequest) { r.Params["lua"] = "return 1" }, apperrors.ERR_INVALID_PARAMS},
		{"empty targets", func(r *OperationRequest) { r.PlayerIDs = nil }, apperrors.ERR_INVALID_PARAMS},
		{"bad kuId", func(r *OperationRequest) { r.PlayerIDs = []string{`KU_1"); os.execute("x`} }, apperrors.ERR_INVALID_PARAMS},
		{"duplicate targets", func(r *OperationRequest) { r.PlayerIDs = []string{"KU_1", "ku_1"} }, apperrors.ERR_INVALID_PARAMS},
		{"reason control", func(r *OperationRequest) { r.Reason = "bad\nreason" }, apperrors.ERR_INVALID_PARAMS},
		{"reason too long", func(r *OperationRequest) { r.Reason = strings.Repeat("a", 201) }, apperrors.ERR_INVALID_PARAMS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := base()
			tc.mutate(&req)
			_, _, err := ValidateRequest(req)
			if err == nil {
				t.Fatalf("expected error %s, got nil", tc.wantCode)
			}
			ae := appErrCode(t, err)
			if ae.ErrorCode != tc.wantCode {
				t.Fatalf("errorCode = %s, want %s (msg=%s)", ae.ErrorCode, tc.wantCode, ae.Message)
			}
		})
	}

	t.Run("high risk confirm text", func(t *testing.T) {
		req := OperationRequest{WorldUUID: "Master", PlayerIDs: []string{"KU_1"}, Action: "kill", Confirm: true}
		_, _, err := ValidateRequest(req)
		ae := appErrCode(t, err)
		if ae.ErrorCode != apperrors.ERR_CONFIRM_REQUIRED {
			t.Fatalf("code = %s", ae.ErrorCode)
		}
		details, ok := ae.Details.(map[string]any)
		if !ok || details["expected"] != "kill" {
			t.Fatalf("details = %#v", ae.Details)
		}
		req.ConfirmText = "wrong"
		_, _, err = ValidateRequest(req)
		if appErrCode(t, err).ErrorCode != apperrors.ERR_CONFIRM_REQUIRED {
			t.Fatalf("wrong confirmText accepted: %v", err)
		}
		req.ConfirmText = "kill"
		if _, _, err := ValidateRequest(req); err != nil {
			t.Fatalf("valid confirmText rejected: %v", err)
		}
	})

	t.Run("ban reason and confirm text", func(t *testing.T) {
		req := OperationRequest{PlayerIDs: []string{"KU_1"}, Action: "ban", Confirm: true, ConfirmText: "ban"}
		_, _, err := ValidateRequest(req)
		if appErrCode(t, err).ErrorCode != apperrors.ERR_CONFIRM_REQUIRED {
			t.Fatalf("missing reason code: %v", err)
		}
		req.Reason = "cheat"
		if _, _, err := ValidateRequest(req); err != nil {
			t.Fatalf("valid ban rejected: %v", err)
		}
	})

	t.Run("batch limits and batchable", func(t *testing.T) {
		req := base()
		req.PlayerIDs = makeIDs(100)
		if _, _, err := ValidateRequest(req); err != nil {
			t.Fatalf("100 targets rejected: %v", err)
		}
		req.PlayerIDs = makeIDs(101)
		if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatal("101 targets should be rejected")
		}
		req = base()
		req.Action = "teleport_to_player"
		req.Params = map[string]any{"targetKuId": "KU_3"}
		req.PlayerIDs = []string{"KU_1", "KU_2"}
		if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatal("non-batchable action accepted multiple targets")
		}
		req.PlayerIDs = []string{"KU_1"}
		req.Params = map[string]any{"targetKuId": "KU_1"}
		if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatal("self teleport accepted")
		}
		req.Params = map[string]any{"targetKuId": `KU_2" ); os.execute("x`}
		if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatal("injected target accepted")
		}
	})

	t.Run("param injection rejected", func(t *testing.T) {
		req := OperationRequest{WorldUUID: "Master", PlayerIDs: []string{"KU_1"}, Action: "give_item", Confirm: true}
		for _, prefab := range []string{`twigs"); os.execute("x`, "Twigs", "twigs-1", ""} {
			req.Params = map[string]any{"prefab": prefab}
			_, _, err := ValidateRequest(req)
			if err == nil || appErrCode(t, err).ErrorCode != apperrors.ERR_INVALID_PARAMS {
				t.Fatalf("prefab %q should be rejected: %v", prefab, err)
			}
		}
		req.Action = "goto_poi"
		req.Params = map[string]any{"poi": `pigking"); os.execute("x`}
		if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatal("injected poi accepted")
		}
		req.Params = map[string]any{"poi": "pigking"}
		if _, _, err := ValidateRequest(req); err != nil {
			t.Fatalf("valid poi rejected: %v", err)
		}
	})

	t.Run("give_item amount validation", func(t *testing.T) {
		req := OperationRequest{WorldUUID: "Master", PlayerIDs: []string{"KU_1"}, Action: "give_item", Confirm: true, Params: map[string]any{"prefab": "twigs"}}
		for _, amount := range []any{0, 0.0, 101.0, 1.5, "3", true} {
			req.Params = map[string]any{"prefab": "twigs", "amount": amount}
			if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
				t.Fatalf("amount %#v should be rejected", amount)
			}
		}
		req.Params = map[string]any{"prefab": "twigs", "amount": 100}
		if _, params, err := ValidateRequest(req); err != nil || params["amount"] != 100.0 {
			t.Fatalf("amount 100 rejected: %v %#v", err, params)
		}
	})

	t.Run("give_items expansion and limits", func(t *testing.T) {
		req := OperationRequest{
			WorldUUID: "Master", PlayerIDs: []string{"KU_1"}, Action: "give_items", Confirm: true,
			Params: map[string]any{"items": []any{
				map[string]any{"prefab": "twigs"},
				map[string]any{"prefab": "log", "amount": float64(3)},
			}},
		}
		_, params, err := ValidateRequest(req)
		if err != nil {
			t.Fatalf("valid give_items rejected: %v", err)
		}
		items, ok := params["items"].([]GiveItem)
		if !ok || len(items) != 2 || items[0] != (GiveItem{Prefab: "twigs", Amount: 1}) || items[1] != (GiveItem{Prefab: "log", Amount: 3}) {
			t.Fatalf("normalized items = %#v", params["items"])
		}
		tooMany := make([]any, 11)
		for i := range tooMany {
			tooMany[i] = map[string]any{"prefab": "twigs"}
		}
		req.Params = map[string]any{"items": tooMany}
		if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
			t.Fatal("11 items accepted")
		}
		badCases := []any{
			[]any{map[string]any{"prefab": "Twigs"}},
			[]any{map[string]any{"prefab": "twigs", "amount": 0}},
			[]any{map[string]any{"prefab": "twigs", "extra": 1}},
			"twigs",
			[]any{},
		}
		for _, raw := range badCases {
			req.Params = map[string]any{"items": raw}
			if appErrCode(t, mustValidateErr(t, req)).ErrorCode != apperrors.ERR_INVALID_PARAMS {
				t.Fatalf("bad items %#v accepted", raw)
			}
		}
	})

	t.Run("moderation world optional", func(t *testing.T) {
		req := OperationRequest{PlayerIDs: []string{"KU_1"}, Action: "admin_add", Confirm: true}
		if _, _, err := ValidateRequest(req); err != nil {
			t.Fatalf("admin_add without world rejected: %v", err)
		}
		req.Action = "whitelist_remove"
		if _, _, err := ValidateRequest(req); err != nil {
			t.Fatalf("whitelist_remove rejected: %v", err)
		}
	})
}

func mustValidateErr(t *testing.T, req OperationRequest) error {
	t.Helper()
	_, _, err := ValidateRequest(req)
	if err == nil {
		t.Fatalf("expected validation error for %+v", req)
	}
	return err
}

func makeIDs(n int) []string {
	out := make([]string, n)
	for i := range n {
		out[i] = fmt.Sprintf("KU_%d", i+1)
	}
	return out
}

func TestTemplatesEscapingAndSemantics(t *testing.T) {
	t.Run("escapeLuaString", func(t *testing.T) {
		got, err := escapeLuaString(`a"b\c`)
		if err != nil {
			t.Fatalf("escape: %v", err)
		}
		if got != `"a\"b\\c"` {
			t.Fatalf("escaped = %q", got)
		}
		for _, bad := range []string{"line\nbreak", "tab\there", "del\x7f", "nul\x00", "\x01", string([]byte{0xff})} {
			if _, err := escapeLuaString(bad); err == nil {
				t.Fatalf("expected %q to be rejected", bad)
			}
		}
	})

	t.Run("marker and target lookup", func(t *testing.T) {
		cmd, err := BuildCommand("set_health", "KU_1", map[string]any{"value": 0.5}, "abc123")
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if !strings.Contains(cmd, `__v.userid=="KU_1"`) {
			t.Fatalf("missing target lookup: %s", cmd)
		}
		if !strings.Contains(cmd, `c_sethealth(0.5)`) {
			t.Fatalf("missing c_sethealth: %s", cmd)
		}
		if !strings.Contains(cmd, `print("@@DSTADMIN_OP@@abc123@@notfound@@")`) {
			t.Fatalf("missing notfound marker: %s", cmd)
		}
		if !strings.Contains(cmd, `print("@@DSTADMIN_OP@@abc123@@done@@")`) {
			t.Fatalf("missing done marker: %s", cmd)
		}
		if strings.ContainsAny(cmd, "\r\n") {
			t.Fatalf("command contains newline: %q", cmd)
		}
		safe, err := BuildCommand("set_health", "KU_1", map[string]any{"value": 0.5}, `req"inject`)
		if err != nil {
			t.Fatalf("build with unsafe request id: %v", err)
		}
		if strings.Contains(safe, `req"inject`) {
			t.Fatalf("raw request id leaked into lua: %s", safe)
		}
		re := regexp.MustCompile(`@@DSTADMIN_OP@@([0-9a-f]+)@@done@@`)
		m := re.FindStringSubmatch(safe)
		if len(m) != 2 {
			t.Fatalf("marker not hex: %s", safe)
		}
	})

	t.Run("set_godmode idempotent conditional", func(t *testing.T) {
		on, err := BuildCommand("set_godmode", "KU_1", map[string]any{"enabled": true}, "abc123")
		if err != nil {
			t.Fatalf("build on: %v", err)
		}
		if !strings.Contains(on, "health.invincible ~= true") || !strings.Contains(on, "SetInvincible(true)") {
			t.Fatalf("missing idempotent on check: %s", on)
		}
		if strings.Contains(on, "c_godmode") {
			t.Fatalf("godmode template must not be a toggle: %s", on)
		}
		off, err := BuildCommand("set_godmode", "KU_1", map[string]any{"enabled": false}, "abc123")
		if err != nil {
			t.Fatalf("build off: %v", err)
		}
		if !strings.Contains(off, "health.invincible ~= false") || !strings.Contains(off, "SetInvincible(false)") {
			t.Fatalf("missing idempotent off check: %s", off)
		}
	})

	t.Run("action templates", func(t *testing.T) {
		cases := []struct {
			action string
			params map[string]any
			want   []string
		}{
			{"set_health", map[string]any{"value": 0.5}, []string{"c_sethealth(0.5)"}},
			{"set_hunger", map[string]any{"value": 0.25}, []string{"c_sethunger(0.25)"}},
			{"set_sanity", map[string]any{"value": 0.75}, []string{"c_setsanity(0.75)"}},
			{"set_temperature", map[string]any{"value": 37.5}, []string{"c_settemperature(37.5)"}},
			{"restore_vitals", nil, []string{"c_sethealth(1)", "c_sethunger(1)", "c_setsanity(1)", "c_settemperature(25)", "c_setmoisture(0)"}},
			{"kill", nil, []string{`PushEvent("death")`}},
			{"respawn", nil, []string{`PushEvent("respawnfromghost")`}},
			{"despawn", nil, []string{`c_despawn("KU_1")`}},
			{"kick", nil, []string{`TheNet:Kick("KU_1")`}},
			{"teleport_to_player", map[string]any{"targetKuId": "KU_2"}, []string{`c_goto("KU_2")`}},
			{"goto_poi", map[string]any{"poi": "pigking"}, []string{`c_gonext("pigking")`}},
			{"give_item", map[string]any{"prefab": "twigs", "amount": 3}, []string{`c_give("twigs", 3)`}},
			{"give_items", map[string]any{"items": []GiveItem{{Prefab: "twigs", Amount: 2}, {Prefab: "log", Amount: 5}}}, []string{`c_give("twigs", 2)`, `c_give("log", 5)`}},
			{"drop_all", nil, []string{"DropEverything()"}},
			{"grant_skill_xp", nil, []string{"AddSkillXP(9999999)", `require("prefabs/skilltree_defs")`}},
			{"reset_skill_tree", nil, []string{"skilltreeupdater", "DeactivateSkill", "IsActivated"}},
			{"repair_skill_sync", nil, []string{"SendFromSkillTreeBlob"}},
			{"set_wanda_age", map[string]any{"age": "old"}, []string{"StopDamageOverTime", "WANDA_OLDAGER", "SetPercent(target,false"}},
			{"restore_woodie_human", nil, []string{"wereness", "SetPercent(0)"}},
			{"set_wurt_form", map[string]any{"form": "royal"}, []string{"WURT_HEALTH_KINGBONUS", "SetSkinMode"}},
			{"set_player_hunger_rate", map[string]any{"mode": "set", "multiplier": 0.5}, []string{"SetModifier(src,val", "RemoveModifier(src"}},
			{"give_character_supplies", map[string]any{"character": "wilson", "prefab": "beardhair", "count": 2}, []string{`p.prefab=="wilson"`, `c_give("beardhair",2)`}},
			{"set_character_power", map[string]any{"action": "abigail_bond_3"}, []string{`p.prefab=="wendy"`, "SetBondLevel(3)"}},
			{"set_character_power", map[string]any{"action": "merm_king_crown"}, []string{"ruinshat", "onmermkingcrownadded"}},
			{"set_character_power", map[string]any{"action": "beard_long"}, []string{`p.prefab=="wilson" or p.prefab=="webber"`, "UpdateBeardInventory"}},
		}
		for _, tc := range cases {
			cmd, err := BuildCommand(tc.action, "KU_1", tc.params, "req123")
			if err != nil {
				t.Errorf("%s build failed: %v", tc.action, err)
				continue
			}
			for _, want := range tc.want {
				if !strings.Contains(cmd, want) {
					t.Errorf("%s command missing %q: %s", tc.action, want, cmd)
				}
			}
			if strings.ContainsAny(cmd, "\r\n") {
				t.Errorf("%s command contains newline", tc.action)
			}
		}
	})

	t.Run("rejections", func(t *testing.T) {
		bad := []struct {
			action string
			kuID   string
			params map[string]any
		}{
			{"set_health", `KU_1"); os.execute("x`, map[string]any{"value": 0.5}},
			{"set_health", "KU_1", map[string]any{"value": 1.5}},
			{"set_health", "KU_1", map[string]any{"value": math.Inf(1)}},
			{"give_item", "KU_1", map[string]any{"prefab": `twigs"); os.execute("x`}},
			{"give_item", "KU_1", map[string]any{"prefab": "twigs", "amount": 101}},
			{"give_character_supplies", "KU_1", map[string]any{"character": "wilson", "prefab": "beardhair", "count": 1.5}},
			{"give_character_supplies", "KU_1", map[string]any{"character": "wilson", "prefab": "merm"}},
			{"set_character_power", "KU_1", map[string]any{"action": "not_allowed"}},
			{"set_player_hunger_rate", "KU_1", map[string]any{"mode": "set", "multiplier": 9}},
			{"goto_poi", "KU_1", map[string]any{"poi": `pigking"); os.execute("x`}},
			{"teleport_to_player", "KU_1", map[string]any{"targetKuId": `KU_2"); os.execute("x`}},
			{"teleport_to_player", "KU_1", map[string]any{"targetKuId": "KU_1"}},
			{"set_moisture", "KU_1", map[string]any{"value": 0.5}},
			{"ban", "KU_1", nil},
			{"unknown", "KU_1", nil},
		}
		for _, tc := range bad {
			if _, err := BuildCommand(tc.action, tc.kuID, tc.params, "req123"); err == nil {
				t.Errorf("expected BuildCommand(%q, %q, %#v) to fail", tc.action, tc.kuID, tc.params)
			}
		}
	})

	t.Run("give_items max length", func(t *testing.T) {
		items := make([]GiveItem, 10)
		for i := range items {
			items[i] = GiveItem{Prefab: fmt.Sprintf("prefab_with_long_name_%d", i), Amount: 100}
		}
		cmd, err := BuildCommand("give_items", "KU_1", map[string]any{"items": items}, "abc123")
		if err != nil {
			t.Fatalf("10 items rejected: %v", err)
		}
		if len([]rune(cmd)) > 1024 {
			t.Fatalf("command length = %d", len([]rune(cmd)))
		}
	})
}

func TestExecuteSyncSuccessAndPersistence(t *testing.T) {
	before := testSnapshot("KU_1", 1)
	before.IsInvincible = false
	after := before
	after.IsInvincible = true
	state := &fakeState{
		before: map[string]playerstate.PlayerSnapshot{"KU_1": before},
		after:  map[string]playerstate.PlayerSnapshot{"KU_1": after},
	}
	console := &fakeConsole{}
	env := newTestEnv(t, state, console, newFakeRoom())
	req := OperationRequest{
		WorldUUID: "Master",
		PlayerIDs: []string{"KU_1"},
		Action:    "set_godmode",
		Params:    map[string]any{"enabled": true},
		Confirm:   true,
	}
	resp, status, err := env.svc.Execute(context.Background(), req, "alice", "req-sync-1", "sync-key-1")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if status != 200 || resp.JobID != nil || len(resp.Results) != 1 {
		t.Fatalf("unexpected response: status=%d resp=%+v", status, resp)
	}
	res := resp.Results[0]
	if res.KuID != "KU_1" || res.Status != StatusConfirmed || !res.OK || res.ErrorCode != "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	beforeSnap, ok := res.Before.(playerstate.PlayerSnapshot)
	if !ok || beforeSnap.IsInvincible {
		t.Fatalf("before = %#v", res.Before)
	}
	afterSnap, ok := res.After.(playerstate.PlayerSnapshot)
	if !ok || !afterSnap.IsInvincible {
		t.Fatalf("after = %#v", res.After)
	}
	if console.callCount() != 1 {
		t.Fatalf("console calls = %d", console.callCount())
	}
	call := console.last()
	if call.world != "Master" || call.actor != "alice" || call.requestID != "req-sync-1" {
		t.Fatalf("console call = %+v", call)
	}
	if !strings.Contains(call.command, "health.invincible ~= true") || !strings.Contains(call.command, "SetInvincible(true)") {
		t.Fatalf("command = %s", call.command)
	}

	var ops []model.PlayerOperation
	if err := env.db.Find(&ops).Error; err != nil {
		t.Fatalf("query operations: %v", err)
	}
	if len(ops) != 1 {
		t.Fatalf("operations count = %d", len(ops))
	}
	op := ops[0]
	if op.Operator != "alice" || op.ClusterName != "Cluster_1" || op.WorldUUID != "Master" || op.KuID != "KU_1" ||
		op.Action != "set_godmode" || op.Status != StatusConfirmed || op.RequestID != "req-sync-1" ||
		op.SteamID != after.SteamID || op.Name != after.Name || op.Before == "" || op.After == "" ||
		!op.Confirm || op.CompletedAt == nil {
		t.Fatalf("operation row = %+v", op)
	}
	if !strings.Contains(op.Params, `"enabled":true`) {
		t.Fatalf("params json = %s", op.Params)
	}
	var audits []model.AuditLog
	if err := env.db.Where("action = ?", "player.op.set_godmode").Find(&audits).Error; err != nil {
		t.Fatalf("query audits: %v", err)
	}
	if len(audits) != 1 || audits[0].Actor != "alice" || audits[0].Target != "KU_1" || audits[0].Result != StatusConfirmed || audits[0].RequestID != "req-sync-1" {
		t.Fatalf("audit rows = %+v", audits)
	}
}

func TestExecuteVerifyTimeoutSubmitted(t *testing.T) {
	before := testSnapshot("KU_1", 0.8)
	after := before // state never reaches the requested 0.5
	state := &fakeState{
		before: map[string]playerstate.PlayerSnapshot{"KU_1": before},
		after:  map[string]playerstate.PlayerSnapshot{"KU_1": after},
	}
	console := &fakeConsole{}
	env := newTestEnv(t, state, console, newFakeRoom())
	env.svc.verifyTimeout = 12 * time.Millisecond
	env.svc.verifyPoll = 2 * time.Millisecond
	req := OperationRequest{
		WorldUUID: "Master",
		PlayerIDs: []string{"KU_1"},
		Action:    "set_health",
		Params:    map[string]any{"value": 0.5},
		Confirm:   true,
	}
	resp, status, err := env.svc.Execute(context.Background(), req, "alice", "req-timeout", "timeout-key")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if status != 200 || len(resp.Results) != 1 {
		t.Fatalf("unexpected: %d %+v", status, resp)
	}
	res := resp.Results[0]
	if res.Status != StatusSubmitted || !res.OK || res.ErrorCode != "" || res.Message != "已发送，结果待核实" {
		t.Fatalf("result = %+v", res)
	}
	if console.callCount() != 1 {
		t.Fatalf("console calls = %d", console.callCount())
	}
	var op model.PlayerOperation
	if err := env.db.First(&op).Error; err != nil || op.Status != StatusSubmitted {
		t.Fatalf("operation = %+v err=%v", op, err)
	}
}

func TestExecuteOfflineAndWorldErrors(t *testing.T) {
	t.Run("player offline", func(t *testing.T) {
		state := &fakeState{
			before: map[string]playerstate.PlayerSnapshot{},
			after:  map[string]playerstate.PlayerSnapshot{},
		}
		console := &fakeConsole{}
		env := newTestEnv(t, state, console, newFakeRoom())
		req := OperationRequest{WorldUUID: "Master", PlayerIDs: []string{"KU_missing"}, Action: "set_health", Params: map[string]any{"value": 0.5}, Confirm: true}
		resp, status, err := env.svc.Execute(context.Background(), req, "alice", "req-off", "off-key")
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		if status != 200 || len(resp.Results) != 1 {
			t.Fatalf("unexpected response: %d %+v", status, resp)
		}
		res := resp.Results[0]
		if res.Status != StatusFailed || res.OK || res.ErrorCode != apperrors.ERR_PLAYER_OFFLINE {
			t.Fatalf("result = %+v", res)
		}
		if console.callCount() != 0 {
			t.Fatalf("console should not be called for offline player")
		}
	})

	t.Run("world not running", func(t *testing.T) {
		state := &fakeState{worldErr: apperrors.Conflict(apperrors.ERR_WORLD_NOT_RUNNING, "world stopped")}
		env := newTestEnv(t, state, &fakeConsole{}, newFakeRoom())
		req := OperationRequest{WorldUUID: "Master", PlayerIDs: []string{"KU_1"}, Action: "set_health", Params: map[string]any{"value": 0.5}, Confirm: true}
		_, _, err := env.svc.Execute(context.Background(), req, "alice", "req-world", "world-key")
		ae := appErrCode(t, err)
		if ae.HTTPStatus != 409 || ae.ErrorCode != apperrors.ERR_WORLD_NOT_RUNNING {
			t.Fatalf("error = %+v", ae)
		}
		var count int64
		env.db.Model(&model.IdempotencyRecord{}).Count(&count)
		if count != 0 {
			t.Fatalf("idempotency record should not be created on world error")
		}
	})

	t.Run("world not found", func(t *testing.T) {
		state := &fakeState{worldErr: apperrors.NotFound(apperrors.ERR_NOT_FOUND, "world missing")}
		env := newTestEnv(t, state, &fakeConsole{}, newFakeRoom())
		req := OperationRequest{WorldUUID: "NoSuch", PlayerIDs: []string{"KU_1"}, Action: "set_health", Params: map[string]any{"value": 0.5}, Confirm: true}
		_, _, err := env.svc.Execute(context.Background(), req, "alice", "req-world2", "world-key2")
		ae := appErrCode(t, err)
		if ae.HTTPStatus != 404 || ae.ErrorCode != apperrors.ERR_NOT_FOUND {
			t.Fatalf("error = %+v", ae)
		}
	})

	t.Run("teleport target offline", func(t *testing.T) {
		before := testSnapshot("KU_1", 1)
		state := &fakeState{
			before: map[string]playerstate.PlayerSnapshot{"KU_1": before},
			after:  map[string]playerstate.PlayerSnapshot{"KU_1": before},
		}
		console := &fakeConsole{}
		env := newTestEnv(t, state, console, newFakeRoom())
		req := OperationRequest{
			WorldUUID: "Master",
			PlayerIDs: []string{"KU_1"},
			Action:    "teleport_to_player",
			Params:    map[string]any{"targetKuId": "KU_2"},
			Confirm:   true,
		}
		resp, status, err := env.svc.Execute(context.Background(), req, "alice", "req-tp", "tp-key")
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		if status != 200 || resp.Results[0].Status != StatusFailed || resp.Results[0].ErrorCode != apperrors.ERR_PLAYER_OFFLINE {
			t.Fatalf("unexpected: %d %+v", status, resp.Results)
		}
		if console.callCount() != 0 {
			t.Fatalf("console should not be called when target offline")
		}
	})
}

func TestExecuteBatchAsyncAndReplay(t *testing.T) {
	before1 := testSnapshot("KU_1", 1)
	before2 := testSnapshot("KU_2", 1)
	after1 := testSnapshot("KU_1", 0.5)
	after2 := testSnapshot("KU_2", 0.5)
	state := &fakeState{
		before: map[string]playerstate.PlayerSnapshot{"KU_1": before1, "KU_2": before2},
		after:  map[string]playerstate.PlayerSnapshot{"KU_1": after1, "KU_2": after2},
	}
	console := &fakeConsole{}
	env := newTestEnv(t, state, console, newFakeRoom())
	req := OperationRequest{
		WorldUUID: "Master",
		PlayerIDs: []string{"KU_1", "KU_2", "KU_3"},
		Action:    "set_health",
		Params:    map[string]any{"value": 0.5},
		Confirm:   true,
	}
	resp, status, err := env.svc.Execute(context.Background(), req, "alice", "req-batch", "batch-key")
	if err != nil {
		t.Fatalf("execute batch: %v", err)
	}
	if status != 202 || resp.JobID == nil || len(resp.Results) != 0 {
		t.Fatalf("unexpected batch response: status=%d resp=%+v", status, resp)
	}
	jobID := *resp.JobID
	job := waitJob(t, env.jobs, jobID)
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("job status = %s error=%s", job.Status, job.Error)
	}
	var result struct {
		Results   []OperationResult `json:"results"`
		Confirmed int               `json:"confirmed"`
		Failed    int               `json:"failed"`
		Submitted int               `json:"submitted"`
	}
	if err := json.Unmarshal([]byte(job.Result), &result); err != nil {
		t.Fatalf("unmarshal job result %q: %v", job.Result, err)
	}
	if result.Confirmed != 2 || result.Failed != 1 || result.Submitted != 0 || len(result.Results) != 3 {
		t.Fatalf("batch result = %+v", result)
	}
	if result.Results[0].Status != StatusConfirmed || result.Results[1].Status != StatusConfirmed {
		t.Fatalf("online targets not confirmed: %+v", result.Results)
	}
	if result.Results[2].KuID != "KU_3" || result.Results[2].Status != StatusFailed || result.Results[2].ErrorCode != apperrors.ERR_PLAYER_OFFLINE {
		t.Fatalf("offline target result = %+v", result.Results[2])
	}
	if console.callCount() != 2 {
		t.Fatalf("console calls = %d, want 2", console.callCount())
	}
	var ops []model.PlayerOperation
	if err := env.db.Find(&ops).Error; err != nil {
		t.Fatalf("query ops: %v", err)
	}
	if len(ops) != 3 {
		t.Fatalf("operations = %d, want 3", len(ops))
	}
	for _, op := range ops {
		if op.JobID != jobID {
			t.Fatalf("operation jobId = %d, want %d", op.JobID, jobID)
		}
	}

	// Replay same key + same request returns the same job id.
	resp2, status2, err := env.svc.Execute(context.Background(), req, "alice", "req-batch-2", "batch-key")
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if status2 != 202 || resp2.JobID == nil || *resp2.JobID != jobID {
		t.Fatalf("replay response = %d %+v", status2, resp2)
	}
	if console.callCount() != 2 {
		t.Fatalf("replay re-executed commands: %d", console.callCount())
	}
	var jobCount int64
	env.db.Model(&model.OperationJob{}).Count(&jobCount)
	if jobCount != 1 {
		t.Fatalf("job count = %d, want 1", jobCount)
	}

	// Same key with different payload conflicts.
	changed := req
	changed.Params = map[string]any{"value": 0.6}
	_, _, err = env.svc.Execute(context.Background(), changed, "alice", "req-batch-3", "batch-key")
	ae := appErrCode(t, err)
	if ae.HTTPStatus != 409 || ae.ErrorCode != apperrors.ERR_IDEMPOTENCY_CONFLICT {
		t.Fatalf("conflict error = %+v", ae)
	}
}

func waitJob(t *testing.T, jobSvc *jobs.Service, id uint) *model.OperationJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		job, err := jobSvc.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		switch job.Status {
		case jobs.StatusSucceeded, jobs.StatusFailed, jobs.StatusCancelled, jobs.StatusInterrupted:
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d did not finish, status=%s", id, job.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestExecuteSyncIdempotencyReplayAndConflict(t *testing.T) {
	before := testSnapshot("KU_1", 1)
	after := testSnapshot("KU_1", 0.5)
	state := &fakeState{
		before: map[string]playerstate.PlayerSnapshot{"KU_1": before},
		after:  map[string]playerstate.PlayerSnapshot{"KU_1": after},
	}
	console := &fakeConsole{}
	env := newTestEnv(t, state, console, newFakeRoom())
	req := OperationRequest{
		WorldUUID: "Master",
		PlayerIDs: []string{"KU_1"},
		Action:    "set_health",
		Params:    map[string]any{"value": 0.5},
		Confirm:   true,
	}
	first, status, err := env.svc.Execute(context.Background(), req, "alice", "req-1", "idem-key")
	if err != nil || status != 200 || first.Results[0].Status != StatusConfirmed {
		t.Fatalf("first execute: status=%d resp=%+v err=%v", status, first, err)
	}
	second, status, err := env.svc.Execute(context.Background(), req, "alice", "req-2", "idem-key")
	if err != nil || status != 200 || second.Results[0].Status != StatusConfirmed || second.Results[0].Message != first.Results[0].Message {
		t.Fatalf("replay: status=%d resp=%+v err=%v", status, second, err)
	}
	if second.Results[0].KuID != "KU_1" || second.Results[0].ErrorCode != "" {
		t.Fatalf("replayed result = %+v", second.Results[0])
	}
	if console.callCount() != 1 {
		t.Fatalf("console calls after replay = %d, want 1", console.callCount())
	}

	changed := req
	changed.Params = map[string]any{"value": 0.75}
	_, _, err = env.svc.Execute(context.Background(), changed, "alice", "req-3", "idem-key")
	ae := appErrCode(t, err)
	if ae.HTTPStatus != 409 || ae.ErrorCode != apperrors.ERR_IDEMPOTENCY_CONFLICT {
		t.Fatalf("conflict = %+v", ae)
	}

	// In-flight record returns conflict.
	hash, _ := requestHash(req)
	scope, internalKey := idempotency.ScopedKey("Cluster_1", "alice", "inflight-key")
	if err := env.db.Create(&model.IdempotencyRecord{
		Key: internalKey, Method: "POST", Path: operationPath, Status: 0,
		RequestHash: hash, Scope: scope, ExpiresAt: time.Now().Add(time.Hour),
	}).Error; err != nil {
		t.Fatalf("create inflight: %v", err)
	}
	_, _, err = env.svc.Execute(context.Background(), req, "alice", "req-4", "inflight-key")
	ae = appErrCode(t, err)
	if ae.HTTPStatus != 409 || ae.ErrorCode != apperrors.ERR_IDEMPOTENCY_CONFLICT {
		t.Fatalf("inflight = %+v", ae)
	}

	// Empty key rejected.
	_, _, err = env.svc.Execute(context.Background(), req, "alice", "req-5", "   ")
	if ae := appErrCode(t, err); ae.ErrorCode != apperrors.ERR_INVALID_REQUEST {
		t.Fatalf("empty key error = %+v", ae)
	}
}

func TestModerationBanAndLists(t *testing.T) {
	online := testSnapshot("KU_online", 1)
	state := &fakeState{
		before: map[string]playerstate.PlayerSnapshot{"KU_online": online, "KU_other": testSnapshot("KU_other", 1)},
		after:  map[string]playerstate.PlayerSnapshot{"KU_online": online},
	}
	console := &fakeConsole{err: errors.New("console down")}
	roomSvc := newFakeRoom()
	env := newTestEnv(t, state, console, roomSvc)

	// Ban online player: list write succeeds, kick fails; ban must stay.
	banReq := OperationRequest{
		PlayerIDs:   []string{"KU_online"},
		Action:      "ban",
		Reason:      "cheat",
		Confirm:     true,
		ConfirmText: "ban",
	}
	resp, status, err := env.svc.Execute(context.Background(), banReq, "alice", "req-ban-1", "ban-key-1")
	if err != nil {
		t.Fatalf("ban: %v", err)
	}
	if status != 200 || len(resp.Results) != 1 {
		t.Fatalf("unexpected: %d %+v", status, resp)
	}
	res := resp.Results[0]
	if res.Status != StatusConfirmed || !res.OK || res.ListStatus != "updated" || res.KickStatus != "failed" || res.ErrorCode != "" {
		t.Fatalf("ban result = %+v", res)
	}
	if res.Message == "" || !strings.Contains(res.Message, "黑名单") {
		t.Fatalf("ban message = %q", res.Message)
	}
	if items := roomSvc.items("blacklist"); len(items) != 1 || items[0] != "KU_online" {
		t.Fatalf("blacklist = %#v", items)
	}
	if console.callCount() != 1 {
		t.Fatalf("console calls = %d, want 1", console.callCount())
	}
	if !strings.Contains(console.last().command, `TheNet:Kick("KU_online")`) {
		t.Fatalf("kick command = %s", console.last().command)
	}

	// Ban offline player: only list is written, kick skipped.
	offReq := OperationRequest{
		PlayerIDs:   []string{"KU_offline"},
		Action:      "ban",
		Reason:      "alt account",
		Confirm:     true,
		ConfirmText: "ban",
	}
	resp, status, err = env.svc.Execute(context.Background(), offReq, "alice", "req-ban-2", "ban-key-2")
	if err != nil || status != 200 {
		t.Fatalf("ban offline: status=%d err=%v", status, err)
	}
	res = resp.Results[0]
	if res.Status != StatusConfirmed || res.ListStatus != "updated" || res.KickStatus != "skipped" {
		t.Fatalf("offline ban result = %+v", res)
	}
	if items := roomSvc.items("blacklist"); len(items) != 2 {
		t.Fatalf("blacklist = %#v", items)
	}
	if console.callCount() != 1 {
		t.Fatalf("offline ban should not kick, calls=%d", console.callCount())
	}

	// Write failure must not kick and must report ERR_ACCESS_LIST_WRITE.
	roomSvc.updateErr = errors.New("disk full")
	failReq := OperationRequest{
		PlayerIDs:   []string{"KU_other"},
		Action:      "ban",
		Reason:      "test",
		Confirm:     true,
		ConfirmText: "ban",
	}
	resp, status, err = env.svc.Execute(context.Background(), failReq, "alice", "req-ban-3", "ban-key-3")
	if err != nil || status != 200 {
		t.Fatalf("ban write failure: status=%d err=%v", status, err)
	}
	res = resp.Results[0]
	if res.Status != StatusFailed || res.OK || res.ErrorCode != apperrors.ERR_ACCESS_LIST_WRITE || res.ListStatus != "failed" {
		t.Fatalf("write failure result = %+v", res)
	}
	if console.callCount() != 1 {
		t.Fatalf("kick should not run on write failure, calls=%d", console.callCount())
	}
	if items := roomSvc.items("blacklist"); len(items) != 2 {
		t.Fatalf("blacklist changed on failure: %#v", items)
	}
	roomSvc.updateErr = nil

	// Version conflict triggers a retry.
	roomSvc.conflictOnce = true
	addReq := OperationRequest{PlayerIDs: []string{"KU_online"}, Action: "admin_add", Confirm: true}
	resp, status, err = env.svc.Execute(context.Background(), addReq, "alice", "req-admin-1", "admin-key-1")
	if err != nil || status != 200 {
		t.Fatalf("admin_add retry: status=%d err=%v", status, err)
	}
	res = resp.Results[0]
	if res.Status != StatusConfirmed || res.ListStatus != "updated" {
		t.Fatalf("admin_add result = %+v", res)
	}
	if items := roomSvc.items("admins"); len(items) != 2 || items[0] != "KU_concurrent" || items[1] != "KU_online" {
		t.Fatalf("admins = %#v", items)
	}

	// Idempotent add: already present reports unchanged.
	resp, status, err = env.svc.Execute(context.Background(), addReq, "alice", "req-admin-2", "admin-key-2")
	if err != nil || status != 200 {
		t.Fatalf("admin_add unchanged: status=%d err=%v", status, err)
	}
	res = resp.Results[0]
	if res.Status != StatusConfirmed || res.ListStatus != "unchanged" || !strings.Contains(res.Message, "未变化") {
		t.Fatalf("unchanged result = %+v", res)
	}
	if items := roomSvc.items("admins"); len(items) != 2 {
		t.Fatalf("admins changed on no-op: %#v", items)
	}

	// Unban removes from blacklist.
	unbanReq := OperationRequest{PlayerIDs: []string{"KU_online"}, Action: "unban", Confirm: true}
	resp, status, err = env.svc.Execute(context.Background(), unbanReq, "alice", "req-unban-1", "unban-key-1")
	if err != nil || status != 200 {
		t.Fatalf("unban: status=%d err=%v", status, err)
	}
	res = resp.Results[0]
	if res.Status != StatusConfirmed || res.ListStatus != "updated" {
		t.Fatalf("unban result = %+v", res)
	}
	if items := roomSvc.items("blacklist"); len(items) != 1 || items[0] != "KU_offline" {
		t.Fatalf("blacklist after unban = %#v", items)
	}

	// Before/after list snapshots persisted for at least one operation.
	var op model.PlayerOperation
	if err := env.db.Where("action = ?", "ban").Order("id ASC").First(&op).Error; err != nil {
		t.Fatalf("ban operation not persisted: %v", err)
	}
	if op.ListStatus != "updated" || op.KickStatus != "failed" || op.Reason != "cheat" ||
		!strings.Contains(op.Before, `"list":"blacklist"`) || !strings.Contains(op.After, "KU_online") {
		t.Fatalf("ban operation = %+v", op)
	}
}

func TestHistoryFiltersAndPagination(t *testing.T) {
	env := newTestEnv(t, &fakeState{}, &fakeConsole{}, newFakeRoom())
	base := time.Now().UTC().Add(-time.Hour)
	rows := []model.PlayerOperation{
		{Operator: "alice", Action: "set_health", KuID: "KU_1", WorldUUID: "Master", Status: StatusConfirmed, ClusterName: "Cluster_1"},
		{Operator: "bob", Action: "kill", KuID: "KU_2", WorldUUID: "Caves", Status: StatusConfirmed, ClusterName: "Cluster_1"},
		{Operator: "alice", Action: "kill", KuID: "KU_1", WorldUUID: "Master", Status: StatusFailed, ClusterName: "Cluster_1"},
		{Operator: "alice", Action: "set_health", KuID: "KU_1", WorldUUID: "Master", Status: StatusConfirmed, ClusterName: "Other"},
	}
	rows[0].CreatedAt = base
	rows[1].CreatedAt = base.Add(10 * time.Second)
	rows[2].CreatedAt = base.Add(20 * time.Second)
	rows[3].CreatedAt = base.Add(30 * time.Second)
	for i := range rows {
		if err := env.db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("insert row: %v", err)
		}
	}
	ctx := context.Background()
	all, total, err := env.svc.History(ctx, OperationFilter{})
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("all: total=%d len=%d err=%v", total, len(all), err)
	}
	if all[0].Action != "kill" || all[0].KuID != "KU_1" || all[1].KuID != "KU_2" || all[2].Action != "set_health" {
		t.Fatalf("order = %+v", all)
	}
	byAction, total, _ := env.svc.History(ctx, OperationFilter{Action: "kill"})
	if total != 2 || len(byAction) != 2 {
		t.Fatalf("action filter total=%d len=%d", total, len(byAction))
	}
	byOperator, total, _ := env.svc.History(ctx, OperationFilter{Operator: "alice"})
	if total != 2 || len(byOperator) != 2 {
		t.Fatalf("operator filter total=%d len=%d", total, len(byOperator))
	}
	byKu, total, _ := env.svc.History(ctx, OperationFilter{KuID: "KU_2"})
	if total != 1 || len(byKu) != 1 || byKu[0].Operator != "bob" {
		t.Fatalf("kuId filter total=%d len=%d", total, len(byKu))
	}
	byWorld, total, _ := env.svc.History(ctx, OperationFilter{WorldUUID: "Caves"})
	if total != 1 || len(byWorld) != 1 {
		t.Fatalf("world filter total=%d len=%d", total, len(byWorld))
	}
	byStatus, total, _ := env.svc.History(ctx, OperationFilter{Status: StatusFailed})
	if total != 1 || len(byStatus) != 1 || byStatus[0].Operator != "alice" {
		t.Fatalf("status filter total=%d len=%d", total, len(byStatus))
	}
	from := base.Add(5 * time.Second)
	to := base.Add(25 * time.Second)
	byTime, total, _ := env.svc.History(ctx, OperationFilter{From: &from, To: &to})
	if total != 2 || len(byTime) != 2 {
		t.Fatalf("time filter total=%d len=%d", total, len(byTime))
	}
	page, total, _ := env.svc.History(ctx, OperationFilter{Page: 2, PageSize: 1})
	if total != 3 || len(page) != 1 || page[0].Operator != "bob" {
		t.Fatalf("pagination total=%d rows=%+v", total, page)
	}
}
