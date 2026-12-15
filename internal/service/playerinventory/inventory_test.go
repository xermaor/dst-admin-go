package playerinventory

import (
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
	if logItem == nil || logItem.Count != 3 {
		t.Fatalf("log item = %+v", logItem)
	}
	if pack == nil || pack.Name != "My Pack" || len(pack.Contents) != 1 || pack.Contents[0].Prefab != "flint" {
		t.Fatalf("pack item = %+v", pack)
	}
	if result.ActiveItem == nil || result.ActiveItem.Prefab != "torch" {
		t.Fatalf("active item = %+v", result.ActiveItem)
	}
	if result.ActiveItem.Metrics["fuel"] != float64(10) {
		t.Fatalf("metrics = %+v", result.ActiveItem.Metrics)
	}
}

func TestReadSaveRejectsInvalidKU(t *testing.T) {
	svc := NewService(nil)
	if _, err := svc.ReadSave(t.TempDir(), "Master", "../bad", ""); err == nil {
		t.Fatal("invalid kuId should be rejected")
	}
}
