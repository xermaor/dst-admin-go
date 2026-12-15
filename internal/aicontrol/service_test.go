package aicontrol

import (
	"testing"
)

func TestToolsAndUnknownTool(t *testing.T) {
	svc := NewService(nil, nil, nil, nil, nil, nil, nil)
	tools := svc.ListTools()
	if len(tools) < 4 {
		t.Fatalf("tools = %+v", tools)
	}
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"dst_status", "list_backups", "save_health", "player_inventory"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	if _, err := svc.Call("Cluster_1", "unknown", nil); err == nil {
		t.Fatal("unknown tool should error")
	}
}
