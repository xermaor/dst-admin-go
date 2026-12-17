package playerinventory

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadSaveInventory(t *testing.T) {
	levelPath := t.TempDir()
	fileDir := filepath.Join(levelPath, "save", "session", "0123456789ABCDEF", "KU_test_")
	if err := os.MkdirAll(fileDir, 0755); err != nil {
		t.Fatal(err)
	}
	script := `return {
		prefab = "wilson",
		data = {
			inventory = {
				equip = {},
				items = {
					[1] = { prefab = "log", data = { stackable = { stack = 3 } } },
					[2] = { prefab = "backpack", data = {
						named = { name = "My Pack" },
						container = {
							[1] = { prefab = "flint", data = { stackable = { stack = 2 } } }
						}
					} }
				},
				activeitem = { prefab = "torch", data = { fueled = { fuel = 10 } } }
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(fileDir, "0000000001"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	svc := NewService(nil)
	result, err := svc.ReadSave(levelPath, "Master", "KU_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Character != "wilson" {
		t.Fatalf("character = %q", result.Character)
	}
	if result.SessionID != "0123456789ABCDEF" {
		t.Fatalf("session = %q", result.SessionID)
	}
	if len(result.Inventory) != 2 {
		t.Fatalf("inventory len = %d: %+v", len(result.Inventory), result.Inventory)
	}
	var logItem, pack *Item
	for i := range result.Inventory {
		switch result.Inventory[i].Prefab {
		case "log":
			logItem = &result.Inventory[i]
		case "backpack":
			pack = &result.Inventory[i]
		}
	}
	if logItem == nil || logItem.Count == nil || *logItem.Count != 3 {
		t.Fatalf("log item = %+v", logItem)
	}
	if pack == nil || pack.Name != "My Pack" || pack.ContainerKind != "container" ||
		len(pack.Contents) != 1 || pack.Contents[0].Prefab != "flint" ||
		pack.Contents[0].NodeID != "inventory/2/container/1" {
		t.Fatalf("pack item = %+v", pack)
	}
	if result.ActiveItem == nil || result.ActiveItem.Prefab != "torch" {
		t.Fatalf("active item = %+v", result.ActiveItem)
	}
	if metric, ok := result.ActiveItem.Metrics["fuel"]; !ok || metric.Value == nil || *metric.Value != float64(10) || metric.Availability != AvailabilityValueOnly {
		t.Fatalf("metrics = %+v", result.ActiveItem.Metrics)
	}
}

func TestReadSaveAmbiguousSourceSelection(t *testing.T) {
	levelPath := t.TempDir()
	sessionDir := filepath.Join(levelPath, "save", "session", "0123456789ABCDEF")
	script := `return {prefab="wilson",data={inventory={equip={},items={}}}}`
	for _, dir := range []string{"KU_12345678_", "KU_12345678"} {
		full := filepath.Join(sessionDir, dir)
		if err := os.MkdirAll(full, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(full, "0000000001"), []byte(script), 0644); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(nil)
	_, err := svc.ReadSave(levelPath, "Master", "KU_12345678", "")
	ambiguous, ok := err.(*AmbiguousSourceError)
	if !ok || len(ambiguous.Candidates) != 2 {
		t.Fatalf("err = %v, candidates = %+v", err, ambiguous)
	}
	result, err := svc.ReadSaveWithOptions(levelPath, "Master", "KU_12345678", SaveOptions{SourceID: ambiguous.Candidates[0].SourceID})
	if err != nil || result.SourceID != ambiguous.Candidates[0].SourceID || !result.Empty {
		t.Fatalf("selected result = %+v, err = %v", result, err)
	}
	if _, err := svc.ReadSaveWithOptions(levelPath, "Master", "KU_12345678", SaveOptions{SourceID: "missing"}); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("missing source err = %v", err)
	}
}

func TestReadSaveRejectsInvalidKU(t *testing.T) {
	svc := NewService(nil)
	if _, err := svc.ReadSave(t.TempDir(), "Master", "../bad", ""); err == nil {
		t.Fatal("invalid kuId should be rejected")
	}
}
