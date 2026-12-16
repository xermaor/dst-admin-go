package handler

import (
	"dst-admin-go/internal/service/dstConfig"
	"net/http"
	"testing"
)

func TestV2DstConfigUpdateNotifiesClusterSwitch(t *testing.T) {
	env := newV2DstConfigTestEnv(t)
	notifier, ok := env.svc.(dstConfig.SaveNotifier)
	if !ok {
		t.Fatal("test config should implement SaveNotifier")
	}
	var changes []dstConfig.ConfigChange
	unsubscribe := notifier.OnSave(func(change dstConfig.ConfigChange) {
		changes = append(changes, change)
	})
	defer unsubscribe()

	w := v2DstConfigRequest(t, env.router, http.MethodPut, "/api/v2/dst-config",
		`{"cluster":"Cluster_Beta"}`, map[string]string{"Idempotency-Key": "cluster-switch-1"})
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(changes) != 1 {
		t.Fatalf("changes=%d, want 1", len(changes))
	}
	if changes[0].Old.Cluster != "Cluster_1" || changes[0].New.Cluster != "Cluster_Beta" {
		t.Fatalf("unexpected change: %+v", changes[0])
	}
	cfg, err := env.svc.GetDstConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Cluster != "Cluster_Beta" {
		t.Fatalf("persisted cluster = %q", cfg.Cluster)
	}
}
