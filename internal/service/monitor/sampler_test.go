package monitor

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/playerstate"
)

type fakeProcess struct {
	mu        sync.Mutex
	running   map[string]bool
	ps        map[string]game.DstPsAux
	statusErr error
}

func newFakeProcess() *fakeProcess {
	return &fakeProcess{running: map[string]bool{}, ps: map[string]game.DstPsAux{}}
}

func (f *fakeProcess) SessionName(cluster, level string) string { return cluster + "_" + level }
func (f *fakeProcess) Start(cluster, level string) error        { return nil }
func (f *fakeProcess) Stop(cluster, level string) error         { return nil }
func (f *fakeProcess) StartAll(cluster string) error            { return nil }
func (f *fakeProcess) StopAll(cluster string) error             { return nil }
func (f *fakeProcess) Command(cluster, level, command string) error {
	return nil
}
func (f *fakeProcess) Status(cluster, level string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusErr != nil {
		return false, f.statusErr
	}
	return f.running[level], nil
}
func (f *fakeProcess) PsAuxSpecified(cluster, level string) game.DstPsAux {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ps[level]
}

func TestParsePercentAndMemory(t *testing.T) {
	percentCases := map[string]float64{
		"12.5": 12.5,
		"1.2%": 1.2,
		" 0 ":  0,
		"":     0,
		"-3":   0,
		"abc":  0,
	}
	for raw, want := range percentCases {
		if got := parsePercent(raw); got != want {
			t.Fatalf("parsePercent(%q) = %v, want %v", raw, got, want)
		}
	}
	memoryCases := map[string]int64{
		"2048":    2048 * 1024,
		"2048K":   2048 * 1024,
		"500M":    500 * 1024 * 1024,
		"1.5G":    int64(1.5 * 1024 * 1024 * 1024),
		"2GB":     2 * 1024 * 1024 * 1024,
		"4096B":   4096,
		"0":       0,
		"":        0,
		"-1M":     0,
		"garbage": 0,
		"1 MiB":   1024 * 1024,
	}
	for raw, want := range memoryCases {
		if got := parseMemory(raw); got != want {
			t.Fatalf("parseMemory(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestApplyPlayerSnapshotThresholdsAndCooldown(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()
	svc.SetAlertCooldown(60 * time.Second)

	low := playerstate.PlayerSnapshot{
		KuID:   "KU_a",
		Name:   "Alice",
		Health: playerstate.Vital{Current: new(float64(24)), Max: new(float64(100)), Percent: new(float64(24))},
		Hunger: playerstate.Vital{Current: new(float64(14)), Max: new(float64(100)), Percent: new(float64(14))},
		Sanity: playerstate.Vital{Current: new(float64(14)), Max: new(float64(100)), Percent: new(float64(14))},
	}
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players:   []playerstate.PlayerSnapshot{low},
	}}, clock.Now())

	alerts := svc.Alerts(context.Background())
	rules := map[string]int{}
	for _, a := range alerts {
		rules[a.Rule]++
		if a.Target.KuID != "KU_a" || a.Target.WorldUUID != "Master" {
			t.Fatalf("alert target = %+v", a.Target)
		}
		if a.Severity != "warning" {
			t.Fatalf("alert severity = %q", a.Severity)
		}
	}
	if rules["low_health"] != 1 || rules["low_hunger"] != 1 || rules["low_sanity"] != 1 {
		t.Fatalf("rules = %+v", rules)
	}

	// Repeated low snapshot within cooldown is deduped.
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players:   []playerstate.PlayerSnapshot{low},
	}}, clock.Now())
	if got := len(svc.Alerts(context.Background())); got != 3 {
		t.Fatalf("alerts after dedupe = %d, want 3", got)
	}

	// After cooldown expires, alerts are accepted again.
	clock.Advance(61 * time.Second)
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players:   []playerstate.PlayerSnapshot{low},
	}}, clock.Now())
	if got := len(svc.Alerts(context.Background())); got != 6 {
		t.Fatalf("alerts after cooldown = %d, want 6", got)
	}

	// Boundary values are not alerts; ghosts are skipped.
	svc2 := newTestService()
	svc2.now = clock.Now
	defer svc2.Hub().Close()
	svc2.SetAlertCooldown(0)
	svc2.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players: []playerstate.PlayerSnapshot{
			{
				KuID:   "KU_b",
				Name:   "Boundary",
				Health: playerstate.Vital{Current: new(float64(25)), Max: new(float64(100)), Percent: new(float64(25))},
				Hunger: playerstate.Vital{Current: new(float64(15)), Max: new(float64(100)), Percent: new(float64(15))},
				Sanity: playerstate.Vital{Current: new(float64(15)), Max: new(float64(100)), Percent: new(float64(15))},
			},
			{
				KuID: "KU_ghost", Name: "Ghost", IsGhost: true,
				Health: playerstate.Vital{Current: new(float64(0)), Max: new(float64(100)), Percent: new(float64(0))},
				Hunger: playerstate.Vital{Current: new(float64(0)), Max: new(float64(100)), Percent: new(float64(0))},
				Sanity: playerstate.Vital{Current: new(float64(0)), Max: new(float64(100)), Percent: new(float64(0))},
			},
		},
	}}, clock.Now())
	if got := len(svc2.Alerts(context.Background())); got != 0 {
		t.Fatalf("boundary alerts = %+v", svc2.Alerts(context.Background()))
	}

	// Missing vitals max (zero-value snapshot) should not warn.
	svc2.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players:   []playerstate.PlayerSnapshot{{KuID: "KU_zero", Name: "Zero"}},
	}}, clock.Now())
	if got := len(svc2.Alerts(context.Background())); got != 0 {
		t.Fatalf("zero vital alerts = %d, want 0", got)
	}
}

func TestPlayerOfflineRequiresTwoMissingSnapshots(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()
	svc.SetAlertCooldown(0)

	player := playerstate.PlayerSnapshot{KuID: "KU_a", Name: "Alice"}
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{WorldUUID: "Master", Players: []playerstate.PlayerSnapshot{player}}}, clock.Now())
	if got := len(svc.Alerts(context.Background())); got != 0 {
		t.Fatalf("initial alerts = %d", got)
	}
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{WorldUUID: "Master"}}, clock.Now())
	if got := len(svc.Alerts(context.Background())); got != 0 {
		t.Fatalf("one missing snapshot produced alert: %+v", svc.Alerts(context.Background()))
	}
	clock.Advance(5 * time.Second)
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{WorldUUID: "Master"}}, clock.Now())
	alerts := svc.Alerts(context.Background())
	if len(alerts) != 1 || alerts[0].Rule != "player_offline" || alerts[0].Target.KuID != "KU_a" || alerts[0].Target.WorldUUID != "Master" {
		t.Fatalf("offline alerts = %+v", alerts)
	}

	// A player who moved to another world is not offline.
	svc2 := newTestService()
	svc2.now = clock.Now
	defer svc2.Hub().Close()
	svc2.SetAlertCooldown(0)
	svc2.applyPlayerSnapshots([]playerstate.WorldSnapshot{
		{WorldUUID: "Master", Players: []playerstate.PlayerSnapshot{player}},
		{WorldUUID: "Caves"},
	}, clock.Now())
	svc2.applyPlayerSnapshots([]playerstate.WorldSnapshot{
		{WorldUUID: "Master"},
		{WorldUUID: "Caves", Players: []playerstate.PlayerSnapshot{player}},
	}, clock.Now())
	svc2.applyPlayerSnapshots([]playerstate.WorldSnapshot{
		{WorldUUID: "Master"},
		{WorldUUID: "Caves", Players: []playerstate.PlayerSnapshot{player}},
	}, clock.Now())
	if got := svc2.Alerts(context.Background()); len(got) != 0 {
		t.Fatalf("moved player produced offline alert: %+v", got)
	}
}

func TestTickWorldMetricsUptimeAndOfflineAlert(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()
	proc := newFakeProcess()
	svc.gameProc = proc
	svc.worldsProvider = func() []levelConfig.LevelInfo {
		return []levelConfig.LevelInfo{{
			IsMaster:  true,
			LevelName: "Forest",
			Uuid:      "Master",
			ServerIni: levelConfig.ServerIni{IsMaster: true},
		}}
	}
	proc.running["Master"] = true
	proc.ps["Master"] = game.DstPsAux{CpuUage: "12.5", MemUage: "3.0", RSS: "2048", VSZ: "1.5G"}

	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"world"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	svc.tickWorld(context.Background())
	ev := recvHubEvent(t, sub.C)
	if ev.Topic != "world" {
		t.Fatalf("topic = %q", ev.Topic)
	}
	var state WorldState
	if err := json.Unmarshal(ev.Payload, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Running || state.UUID != "Master" || state.Name != "Forest" || !state.IsMaster {
		t.Fatalf("state = %+v", state)
	}
	if state.CPUPercent != 12.5 || state.RSSBytes != 2048*1024 || state.VSZBytes != int64(1.5*1024*1024*1024) {
		t.Fatalf("state metrics = %+v", state)
	}
	if state.UptimeSec != 0 {
		t.Fatalf("uptime = %d, want 0", state.UptimeSec)
	}
	clock.Advance(10 * time.Second)
	svc.tickWorld(context.Background())
	_ = recvHubEvent(t, sub.C)
	snap := svc.Snapshot(context.Background())
	if len(snap.Worlds) != 1 || snap.Worlds[0].UptimeSec != 10 {
		t.Fatalf("uptime after 10s = %+v", snap.Worlds)
	}

	// Process disappears -> offline alert after grace (30s) with 120s cooldown.
	proc.running["Master"] = false
	svc.tickWorld(context.Background())
	_ = recvHubEvent(t, sub.C)
	if got := len(svc.Alerts(context.Background())); got != 0 {
		t.Fatalf("early offline alert = %+v", svc.Alerts(context.Background()))
	}
	clock.Advance(20 * time.Second)
	svc.tickWorld(context.Background())
	_ = recvHubEvent(t, sub.C)
	if got := len(svc.Alerts(context.Background())); got != 0 {
		t.Fatalf("offline alert before grace = %+v", svc.Alerts(context.Background()))
	}
	clock.Advance(15 * time.Second)
	svc.tickWorld(context.Background())
	_ = recvHubEvent(t, sub.C)
	alerts := svc.Alerts(context.Background())
	if len(alerts) != 1 || alerts[0].Rule != "world_offline" || alerts[0].Target.WorldUUID != "Master" {
		t.Fatalf("offline alerts = %+v", alerts)
	}

	// Still stopped within cooldown -> no duplicate.
	clock.Advance(10 * time.Second)
	svc.tickWorld(context.Background())
	_ = recvHubEvent(t, sub.C)
	if got := len(svc.Alerts(context.Background())); got != 1 {
		t.Fatalf("duplicate offline alert = %+v", svc.Alerts(context.Background()))
	}

	// Status error is reported on state and does not raise offline alert.
	proc.mu.Lock()
	proc.statusErr = context.DeadlineExceeded
	proc.mu.Unlock()
	clock.Advance(5 * time.Second)
	svc.tickWorld(context.Background())
	errEv := recvHubEvent(t, sub.C)
	var errState WorldState
	if err := json.Unmarshal(errEv.Payload, &errState); err != nil {
		t.Fatal(err)
	}
	if errState.Error == "" || errState.Running {
		t.Fatalf("error state = %+v", errState)
	}
	if got := len(svc.Alerts(context.Background())); got != 1 {
		t.Fatalf("status error alert count = %d", got)
	}
}

func TestApplyPlayerSnapshotPublishesAndPreservesWorldInfo(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()
	proc := newFakeProcess()
	svc.gameProc = proc
	svc.worldsProvider = func() []levelConfig.LevelInfo {
		return []levelConfig.LevelInfo{{
			IsMaster:  true,
			LevelName: "Forest",
			Uuid:      "Master",
			ServerIni: levelConfig.ServerIni{IsMaster: true},
		}}
	}
	proc.running["Master"] = true
	svc.tickWorld(context.Background())

	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"world"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		World: playerstate.WorldInfo{
			Day:                   12,
			Time:                  0.5,
			TimeInPhase:           0.25,
			Phase:                 "dusk",
			Season:                "winter",
			ElapsedDaysInSeason:   3,
			RemainingDaysInSeason: 17,
			SeasonProgress:        0.15,
			MoonPhase:             "full",
			IsFullMoon:            true,
			Temperature:           -3.5,
			Moisture:              0.2,
			Wetness:               0.4,
			Precipitation:         "snow",
			IsSnowing:             true,
			SnowLevel:             0.6,
			IsSnowCovered:         true,
		},
	}}, clock.Now())

	ev := recvHubEvent(t, sub.C)
	if ev.Topic != "world" {
		t.Fatalf("topic = %q", ev.Topic)
	}
	var state WorldState
	if err := json.Unmarshal(ev.Payload, &state); err != nil {
		t.Fatal(err)
	}
	if state.Day != 12 || state.DayProgress != 0.5 || state.Phase != "dusk" || state.PhaseProgress != 0.25 ||
		state.Season != "winter" || state.RemainingDaysInSeason != 17 || state.MoonPhase != "full" || !state.IsFullMoon ||
		state.Temperature != -3.5 || state.Precipitation != "snow" || !state.IsSnowing || state.SnowLevel != 0.6 ||
		!state.IsSnowCovered || state.WorldInfoTs.IsZero() {
		t.Fatalf("unexpected world info state: %+v", state)
	}

	// Regular world sampling keeps the last live environment snapshot.
	clock.Advance(3 * time.Second)
	svc.tickWorld(context.Background())
	ev = recvHubEvent(t, sub.C)
	var preserved WorldState
	if err := json.Unmarshal(ev.Payload, &preserved); err != nil {
		t.Fatal(err)
	}
	if preserved.Day != 12 || preserved.Season != "winter" || preserved.Phase != "dusk" || preserved.Temperature != -3.5 {
		t.Fatalf("world info was reset by process tick: %+v", preserved)
	}

	// Stopping the world clears stale environment data.
	proc.running["Master"] = false
	svc.tickWorld(context.Background())
	ev = recvHubEvent(t, sub.C)
	var stopped WorldState
	if err := json.Unmarshal(ev.Payload, &stopped); err != nil {
		t.Fatal(err)
	}
	if stopped.Running || stopped.Day != 0 || stopped.Season != "" || stopped.Phase != "" || stopped.WorldInfoTs != (time.Time{}) {
		t.Fatalf("stopped world kept stale info: %+v", stopped)
	}
}

func TestStoppedWorldClearsPlayersAndPublishesEmptySnapshot(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()
	proc := newFakeProcess()
	svc.gameProc = proc
	svc.worldsProvider = func() []levelConfig.LevelInfo {
		return []levelConfig.LevelInfo{{
			IsMaster:  true,
			LevelName: "Master",
			Uuid:      "Master",
			ServerIni: levelConfig.ServerIni{IsMaster: true},
		}}
	}
	proc.running["Master"] = true
	svc.tickWorld(context.Background())

	player := playerstate.PlayerSnapshot{KuID: "KU_a", Name: "Alice"}
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players:   []playerstate.PlayerSnapshot{player},
	}}, clock.Now())
	snap := svc.Snapshot(context.Background())
	if len(snap.Players) != 1 || len(snap.Players[0].Players) != 1 || snap.Worlds[0].PlayersOnline != 1 {
		t.Fatalf("before stop players = %+v worlds = %+v", snap.Players, snap.Worlds)
	}

	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"world", "players"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	proc.mu.Lock()
	proc.running["Master"] = false
	proc.mu.Unlock()
	clock.Advance(5 * time.Second)
	svc.tickWorld(context.Background())

	var sawEmptyPlayers, sawStoppedWorld bool
	for range 2 {
		ev := recvHubEvent(t, sub.C)
		switch ev.Topic {
		case "world":
			var state WorldState
			if err := json.Unmarshal(ev.Payload, &state); err != nil {
				t.Fatal(err)
			}
			if !state.Running && state.PlayersOnline == 0 {
				sawStoppedWorld = true
			}
		case "players":
			var payload PlayersSnapshot
			if err := json.Unmarshal(ev.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.WorldUUID == "Master" && len(payload.Players) == 0 {
				sawEmptyPlayers = true
			}
		}
	}
	if !sawStoppedWorld || !sawEmptyPlayers {
		t.Fatalf("stopped world events missing: world=%v players=%v", sawStoppedWorld, sawEmptyPlayers)
	}

	snap = svc.Snapshot(context.Background())
	if len(snap.Players) != 0 {
		t.Fatalf("stopped world retained players: %+v", snap.Players)
	}
	if len(snap.Worlds) != 1 || snap.Worlds[0].PlayersOnline != 0 {
		t.Fatalf("stopped world playersOnline = %+v", snap.Worlds)
	}
	history := svc.WorldHistory("Master")
	if len(history) == 0 || history[len(history)-1].PlayersOnline != 0 {
		t.Fatalf("world history retained stale players: %+v", history)
	}

	// A stopped world must ignore samples that were captured before it stopped.
	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players:   []playerstate.PlayerSnapshot{player},
	}}, clock.Now())
	if got := len(svc.Snapshot(context.Background()).Players); got != 0 {
		t.Fatalf("stale sample restored players for stopped world: %d", got)
	}
}

func TestSamplerStartStopAndSystemTopic(t *testing.T) {
	svc := newTestService()
	defer svc.Hub().Close()
	svc.SetIntervals(20*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond)
	proc := newFakeProcess()
	svc.gameProc = proc
	svc.worldsProvider = func() []levelConfig.LevelInfo { return nil }

	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"system", "world"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	svc.Start(context.Background())
	svc.Start(context.Background()) // idempotent
	ev := recvHubEvent(t, sub.C)
	if ev.Topic != "system" {
		// The immediate world tick may publish nothing; wait for the system sample.
		for ev.Topic != "system" {
			ev = recvHubEvent(t, sub.C)
		}
	}
	var metrics SystemMetrics
	if err := json.Unmarshal(ev.Payload, &metrics); err != nil {
		t.Fatal(err)
	}
	if metrics.CheckedAt.IsZero() || metrics.GoRoutines <= 0 {
		t.Fatalf("system metrics = %+v", metrics)
	}

	svc.Stop()
	svc.Stop()
	if svc.Hub().SubscriberCount(svc.Scope()) != 1 {
		t.Fatalf("subscriber count changed while our own sub is active")
	}

	// Restart works after Stop.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)
	ev = recvHubEvent(t, sub.C)
	if ev.Topic != "system" {
		for ev.Topic != "system" {
			ev = recvHubEvent(t, sub.C)
		}
	}
	svc.Stop()
}
