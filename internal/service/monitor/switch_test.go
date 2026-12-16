package monitor

import (
	"context"
	"sync"
	"testing"
	"time"

	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/service/dstConfig"
)

type switchConfig struct {
	mu  sync.RWMutex
	cfg dstConfig.DstConfig
}

func (s *switchConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, nil
}

func (s *switchConfig) SaveDstConfig(string, dstConfig.DstConfig) error { return nil }

func (s *switchConfig) setCluster(name string) {
	s.mu.Lock()
	s.cfg.Cluster = name
	s.mu.Unlock()
}

func TestMonitorFollowsClusterSwitchAndResetsState(t *testing.T) {
	clock := newTestClock()
	cfg := &switchConfig{cfg: dstConfig.DstConfig{Cluster: "Cluster_Alpha"}}
	svc := NewService(nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.now = clock.Now
	defer svc.Hub().Close()

	if got := svc.Scope(); got != "Cluster_Alpha" {
		t.Fatalf("initial scope = %q", got)
	}
	oldScope, err := svc.Hub().Subscribe(svc.Scope(), []string{"world", "alerts", "event"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer oldScope.Cancel()

	_, _ = svc.recordWorldSample(WorldState{UUID: "Master", Name: "Forest", IsMaster: true, Running: true}, clock.Now())
	svc.PublishAlert(Alert{Rule: "low_health", Severity: "warning", Target: AlertTarget{KuID: "KU_a", WorldUUID: "Master"}, Message: "low"})
	svc.PublishCollectEvent(collect.Event{Type: "join", Time: "t", WorldUUID: "Master", Name: "Alice"})
	if got := svc.Hub().Watermark("Cluster_Alpha"); got == 0 {
		t.Fatal("expected old scope events")
	}

	cfg.setCluster("Cluster_Beta")
	if got := svc.Scope(); got != "Cluster_Beta" {
		t.Fatalf("switched scope = %q", got)
	}
	closed := false
	timeout := time.After(time.Second)
drain:
	for {
		select {
		case _, ok := <-oldScope.C:
			if !ok {
				closed = true
				break drain
			}
		case <-timeout:
			break drain
		}
	}
	if !closed {
		t.Fatal("old SSE subscription was not closed on cluster switch")
	}
	if got := svc.Hub().Watermark("Cluster_Alpha"); got != 0 {
		t.Fatalf("old scope watermark = %d, want cleared", got)
	}

	snap := svc.Snapshot(context.Background())
	if snap.ClusterName != "Cluster_Beta" {
		t.Fatalf("snapshot cluster = %q", snap.ClusterName)
	}
	if len(snap.Worlds) != 0 || len(snap.Players) != 0 || len(snap.Events) != 0 || len(snap.Alerts) != 0 {
		t.Fatalf("cluster-bound state not reset: %+v", snap)
	}

	newSub, err := svc.Hub().Subscribe(svc.Scope(), []string{"event"}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer newSub.Cancel()
	svc.PublishCollectEvent(collect.Event{Type: "join", Time: "t2", WorldUUID: "Master", Name: "Bob"})
	ev := recvHubEvent(t, newSub.C)
	if ev.Topic != "event" {
		t.Fatalf("new scope event topic = %q", ev.Topic)
	}
}
