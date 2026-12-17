package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/platform/events"
	"dst-admin-go/internal/platform/sse"
	"dst-admin-go/internal/service/playerstate"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTestClock() *testClock {
	return &testClock{t: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestService() *Service {
	return NewService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
}

func recvHubEvent(t *testing.T, ch <-chan sse.Event) sse.Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("hub subscription closed")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for hub event")
		return sse.Event{}
	}
}

func TestPublishCollectEventAndDeathAlert(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()

	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"event", "alerts"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	svc.PublishCollectEvent(collect.Event{
		Type: "join", Time: "2026-12-16 09:00:00", WorldUUID: "Master",
		Name: "Alice", KuID: "KU_alice", Role: "wilson",
	})
	ev := recvHubEvent(t, sub.C)
	if ev.Topic != "event" {
		t.Fatalf("topic = %q", ev.Topic)
	}
	var dto EventDTO
	if err := json.Unmarshal(ev.Payload, &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Type != "join" || dto.Name != "Alice" || dto.KuID != "KU_alice" || dto.WorldUUID != "Master" {
		t.Fatalf("event dto = %+v", dto)
	}

	svc.PublishCollectEvent(collect.Event{
		Type: "death", Time: "2026-12-16 09:00:01", WorldUUID: "Master",
		Name: "Bob", KuID: "KU_bob", Detail: "died from starvation",
	})
	if got := recvHubEvent(t, sub.C); got.Topic != "event" {
		t.Fatalf("second event topic = %q", got.Topic)
	}
	alertEv := recvHubEvent(t, sub.C)
	if alertEv.Topic != "alerts" {
		t.Fatalf("alert topic = %q", alertEv.Topic)
	}
	var alert Alert
	if err := json.Unmarshal(alertEv.Payload, &alert); err != nil {
		t.Fatal(err)
	}
	if alert.Rule != "player_death" || alert.Target.KuID != "KU_bob" || alert.Target.WorldUUID != "Master" {
		t.Fatalf("death alert = %+v", alert)
	}
	if alert.ID == "" || alert.Severity == "" {
		t.Fatalf("alert id/severity = %+v", alert)
	}

	snap := svc.Snapshot(context.Background())
	if len(snap.Events) != 2 {
		t.Fatalf("snapshot events = %d, want 2", len(snap.Events))
	}
	if len(snap.Alerts) != 1 || snap.Alerts[0].Rule != "player_death" {
		t.Fatalf("snapshot alerts = %+v", snap.Alerts)
	}
	if snap.Epoch != svc.Hub().Epoch() || snap.Seq != svc.Hub().Watermark(svc.Scope()) {
		t.Fatalf("snapshot epoch/seq = %q/%d hub=%q/%d", snap.Epoch, snap.Seq, svc.Hub().Epoch(), svc.Hub().Watermark(svc.Scope()))
	}
}

func TestAlertCooldownDedupeAndCap(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()
	svc.SetAlertCooldown(60 * time.Second)

	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"alerts"}, "bad")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	alert := Alert{Rule: "low_health", Severity: "warning", Target: AlertTarget{KuID: "KU_a", WorldUUID: "Master"}, Message: "low"}
	svc.PublishAlert(alert)
	if got := recvHubEvent(t, sub.C); got.Topic != "alerts" {
		t.Fatalf("topic = %q", got.Topic)
	}
	svc.PublishAlert(alert)
	select {
	case got := <-sub.C:
		t.Fatalf("duplicate alert published within cooldown: %+v", got)
	case <-time.After(30 * time.Millisecond):
	}
	if got := len(svc.Alerts(context.Background())); got != 1 {
		t.Fatalf("alerts len = %d, want 1", got)
	}

	clock.Advance(61 * time.Second)
	svc.PublishAlert(alert)
	if got := recvHubEvent(t, sub.C); got.Topic != "alerts" {
		t.Fatalf("topic after cooldown = %q", got.Topic)
	}
	if got := len(svc.Alerts(context.Background())); got != 2 {
		t.Fatalf("alerts len after cooldown = %d, want 2", got)
	}

	// Cap at maxAlerts with cooldown disabled and unique targets.
	svc.SetAlertCooldown(0)
	for i := 0; i < maxAlerts+5; i++ {
		svc.PublishAlert(Alert{
			Rule:   "cap_rule",
			Target: AlertTarget{KuID: fmt.Sprintf("KU_%d", i)},
		})
	}
	alerts := svc.Alerts(context.Background())
	if len(alerts) != maxAlerts {
		t.Fatalf("alerts len = %d, want %d", len(alerts), maxAlerts)
	}
	if alerts[0].Target.KuID != "KU_5" {
		t.Fatalf("oldest alert = %+v, want KU_5", alerts[0].Target)
	}
}

func TestRecentEventsRingAndSnapshotEventsLimit(t *testing.T) {
	svc := newTestService()
	defer svc.Hub().Close()
	for i := 0; i < maxRecentEvents+10; i++ {
		svc.PublishCollectEvent(collect.Event{
			Type:      "chat",
			Time:      "t",
			WorldUUID: "Master",
			Name:      fmt.Sprintf("p%d", i),
			Detail:    "hi",
		})
	}
	svc.mu.RLock()
	stored := len(svc.recentEvents)
	svc.mu.RUnlock()
	if stored != maxRecentEvents {
		t.Fatalf("stored events = %d, want %d", stored, maxRecentEvents)
	}
	snap := svc.Snapshot(context.Background())
	if len(snap.Events) != snapshotEventLimit {
		t.Fatalf("snapshot events = %d, want %d", len(snap.Events), snapshotEventLimit)
	}
	if snap.Events[0].Name != "p410" {
		t.Fatalf("first snapshot event = %+v, want p410", snap.Events[0])
	}
}

func TestWorldHistoryCapAndSnapshotStructure(t *testing.T) {
	clock := newTestClock()
	svc := newTestService()
	svc.now = clock.Now
	defer svc.Hub().Close()

	start := clock.Now()
	for i := 0; i < worldHistoryLimit+50; i++ {
		_, _ = svc.recordWorldSample(WorldState{
			UUID:       "Master",
			Name:       "Forest",
			IsMaster:   true,
			Running:    true,
			CPUPercent: float64(i),
			RSSBytes:   int64(i) * 1024,
		}, clock.Now())
		clock.Advance(time.Second)
	}
	history := svc.WorldHistory("Master")
	if len(history) != worldHistoryLimit {
		t.Fatalf("history len = %d, want %d", len(history), worldHistoryLimit)
	}
	if !history[0].Ts.Equal(start.Add(50 * time.Second)) {
		t.Fatalf("oldest history ts = %v, want %v", history[0].Ts, start.Add(50*time.Second))
	}
	history[0].CPUPercent = -1
	if svc.WorldHistory("Master")[0].CPUPercent == -1 {
		t.Fatal("WorldHistory did not return a copy")
	}

	svc.applyPlayerSnapshots([]playerstate.WorldSnapshot{{
		WorldUUID: "Master",
		Players: []playerstate.PlayerSnapshot{{
			KuID: "KU_a", Name: "Alice",
			Health: playerstate.Vital{Current: new(float64(90)), Max: new(float64(100)), Percent: new(float64(90))},
			Hunger: playerstate.Vital{Current: new(float64(90)), Max: new(float64(100)), Percent: new(float64(90))},
			Sanity: playerstate.Vital{Current: new(float64(90)), Max: new(float64(100)), Percent: new(float64(90))},
		}},
	}}, clock.Now())

	snap := svc.Snapshot(context.Background())
	if snap.Epoch != svc.Hub().Epoch() || snap.Seq != svc.Hub().Watermark(svc.Scope()) {
		t.Fatalf("epoch/seq mismatch")
	}
	if len(snap.Worlds) != 1 || snap.Worlds[0].UUID != "Master" || snap.Worlds[0].PlayersOnline != 1 {
		t.Fatalf("worlds = %+v", snap.Worlds)
	}
	if len(snap.Worlds[0:1]) == 1 && snap.Worlds[0].RSSBytes != int64(worldHistoryLimit+49)*1024 {
		t.Fatalf("latest world rss = %d", snap.Worlds[0].RSSBytes)
	}
	if len(snap.Players) != 1 || snap.Players[0].WorldUUID != "Master" || len(snap.Players[0].Players) != 1 {
		t.Fatalf("players = %+v", snap.Players)
	}
	if len(snap.WorldsHistory["Master"]) != worldHistoryLimit {
		t.Fatalf("snapshot history len = %d", len(snap.WorldsHistory["Master"]))
	}
	if snap.Jobs == nil || len(snap.Jobs) != 0 {
		t.Fatalf("jobs = %#v, want empty slice", snap.Jobs)
	}
	if snap.Events == nil || snap.Alerts == nil {
		t.Fatalf("events/alerts should be non-nil: %#v %#v", snap.Events, snap.Alerts)
	}
	if !snap.Ts.Equal(clock.Now()) {
		t.Fatalf("snapshot ts = %v, want %v", snap.Ts, clock.Now())
	}
}

func TestBusJobFailureAndLuajitForwarding(t *testing.T) {
	bus := events.NewBus(events.Options{})
	defer bus.Close()
	svc := NewService(nil, nil, nil, nil, nil, nil, bus, nil, nil, nil, nil)
	defer svc.Hub().Close()
	sub, err := svc.Hub().Subscribe(svc.Scope(), []string{"job", "luajit", "alerts"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	svc.handleBusEvent(events.Event{Topic: "luajit", Payload: map[string]any{"installed": true}})
	ev := recvHubEvent(t, sub.C)
	if ev.Topic != "luajit" {
		t.Fatalf("topic = %q", ev.Topic)
	}

	svc.handleBusEvent(events.Event{Topic: "job", Payload: map[string]any{
		"id": 7, "kind": "world.start", "status": "failed", "targetId": "Caves",
		"message": "boom", "error": "start failed",
	}})
	jobEv := recvHubEvent(t, sub.C)
	if jobEv.Topic != "job" {
		t.Fatalf("job topic = %q", jobEv.Topic)
	}
	alertEv := recvHubEvent(t, sub.C)
	if alertEv.Topic != "alerts" {
		t.Fatalf("alert topic = %q", alertEv.Topic)
	}
	var alert Alert
	if err := json.Unmarshal(alertEv.Payload, &alert); err != nil {
		t.Fatal(err)
	}
	if alert.Rule != "world_start_error" || alert.Target.WorldUUID != "Caves" || alert.Severity != "error" {
		t.Fatalf("alert = %+v", alert)
	}
	if alert.Message != "start failed" {
		t.Fatalf("alert message = %q", alert.Message)
	}

	// Published non-failed jobs should not generate alerts.
	svc.handleBusEvent(events.Event{Topic: "job", Payload: map[string]any{"kind": "world.start", "status": "succeeded"}})
	if got := recvHubEvent(t, sub.C); got.Topic != "job" {
		t.Fatalf("succeeded job topic = %q", got.Topic)
	}
	select {
	case got := <-sub.C:
		t.Fatalf("unexpected event after succeeded job: %+v", got)
	case <-time.After(30 * time.Millisecond):
	}
}
