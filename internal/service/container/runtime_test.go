package container

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fakeRunner struct {
	mu      sync.Mutex
	calls   [][]string
	psOut   string
	version string
	failOn  string
}

func (f *fakeRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{}, args...))
	f.mu.Unlock()
	if len(args) == 0 {
		return nil, errors.New("empty args")
	}
	if f.failOn != "" && args[0] == f.failOn {
		return []byte("boom"), errors.New("exit 1")
	}
	switch args[0] {
	case "version":
		return []byte(f.version), nil
	case "ps":
		return []byte(f.psOut), nil
	case "logs":
		return []byte("line1\nline2"), nil
	default:
		return nil, nil
	}
}

func TestRuntimeStatusFindAndActions(t *testing.T) {
	runner := &fakeRunner{
		version: "27.0.1",
		psOut: "dst-cluster1-master|dst:latest|running|Up 1 hour|dst-admin.cluster=Cluster_1,dst-admin.level=Master\n" +
			"dst-cluster1-caves|dst:latest|exited|Exited (0)|dst-admin.cluster=Cluster_1,dst-admin.level=Caves\n" +
			"other|nginx|running|Up|app=other\n",
	}
	rt := NewRuntime()
	rt.SetRunner(runner)
	status := rt.Status(context.Background(), "Cluster_1")
	if !status.Available || status.EngineVersion != "27.0.1" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if len(status.Containers) != 2 {
		t.Fatalf("containers = %+v", status.Containers)
	}
	if status.Containers[0].Level != "Master" || status.Containers[1].State != "exited" {
		t.Fatalf("unexpected containers: %+v", status.Containers)
	}
	if err := rt.Start(context.Background(), "Cluster_1", "Master"); err != nil {
		t.Fatal(err)
	}
	if err := rt.Stop(context.Background(), "Cluster_1", "Caves"); err != nil {
		t.Fatal(err)
	}
	if err := rt.Restart(context.Background(), "Cluster_1", "Master"); err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background(), "Cluster_1", "Missing"); err == nil {
		t.Fatal("missing container should error")
	}
	if err := rt.Start(context.Background(), "../", "Master"); err == nil {
		t.Fatal("invalid cluster should error")
	}
	logs, err := rt.Logs(context.Background(), "Cluster_1", "Master", 5000)
	if err != nil || !strings.Contains(logs, "line2") {
		t.Fatalf("logs=%q err=%v", logs, err)
	}
	foundTail := false
	for _, call := range runner.calls {
		if len(call) >= 4 && call[0] == "logs" && call[1] == "--tail" && call[2] == "1000" {
			foundTail = true
		}
	}
	if !foundTail {
		t.Fatal("log tail should be capped at 1000")
	}
}

func TestRuntimeUnavailable(t *testing.T) {
	runner := &fakeRunner{failOn: "version"}
	rt := NewRuntime()
	rt.SetRunner(runner)
	status := rt.Status(context.Background(), "Cluster_1")
	if status.Available || status.Reason == "" {
		t.Fatalf("expected unavailable status, got %+v", status)
	}
}
