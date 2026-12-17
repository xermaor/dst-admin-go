package levelConfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyRuntimeModeFromBin(t *testing.T) {
	cases := map[int]string{
		32:  RuntimeModeGame,
		64:  RuntimeModeGame,
		164: RuntimeModeGame,
		100: RuntimeModeLuaJIT,
		200: RuntimeModeLuaJIT,
		999: "",
	}
	for bin, want := range cases {
		if got := LegacyRuntimeModeFromBin(bin); got != want {
			t.Fatalf("LegacyRuntimeModeFromBin(%d) = %q, want %q", bin, got, want)
		}
	}
}

func TestResolveLaunchRuntimeMode(t *testing.T) {
	cases := []struct {
		name     string
		runtime  string
		last     string
		bin      int
		expected string
	}{
		{name: "saved wins", runtime: RuntimeModeArenaGC, last: RuntimeModeLuaJIT, bin: 64, expected: RuntimeModeArenaGC},
		{name: "legacy bin fallback", runtime: "", last: RuntimeModeArenaGC, bin: 200, expected: RuntimeModeLuaJIT},
		{name: "last fallback for unknown bin", runtime: "", last: RuntimeModeArenaGC, bin: 999, expected: RuntimeModeArenaGC},
		{name: "new world defaults to game", runtime: "", last: "", bin: 999, expected: RuntimeModeGame},
	}
	for _, tc := range cases {
		if got := ResolveLaunchRuntimeMode(tc.runtime, tc.last, tc.bin); got != tc.expected {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.expected)
		}
	}
}

func TestRuntimeModeVMTypeRoundTrip(t *testing.T) {
	cases := map[string]string{
		RuntimeModeGame:    "game",
		RuntimeModeLuaJIT:  "jit",
		RuntimeModeArenaGC: "jit_gen",
	}
	for mode, vmType := range cases {
		if got := VMTypeFromRuntimeMode(mode); got != vmType {
			t.Fatalf("VMTypeFromRuntimeMode(%q) = %q, want %q", mode, got, vmType)
		}
		if got := RuntimeModeFromVMType(vmType); got != mode {
			t.Fatalf("RuntimeModeFromVMType(%q) = %q, want %q", vmType, got, mode)
		}
	}
	if RuntimeModeFromVMType("jit-gen") != RuntimeModeArenaGC {
		t.Fatal("jit-gen alias should map to arena-gc")
	}
	if VMTypeFromRuntimeMode("unknown") != "" || RuntimeModeFromVMType("unknown") != "" {
		t.Fatal("unknown modes must not map to a VM type")
	}
}

func TestMigrateLegacyRuntimeModesMaterializesOnlyEmptyWorlds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "level.json")
	original := `{"levelList":[{"name":"Forest","file":"Master"},{"name":"Caves","file":"Caves","runtimeMode":"arena-gc"}]}`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := MigrateLegacyRuntimeModes(path, RuntimeModeLuaJIT)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var migrated LevelConfig
	if err := json.Unmarshal(raw, &migrated); err != nil {
		t.Fatal(err)
	}
	if len(migrated.LevelList) != 2 || migrated.LevelList[0].RuntimeMode != RuntimeModeLuaJIT || migrated.LevelList[1].RuntimeMode != RuntimeModeArenaGC {
		t.Fatalf("unexpected migrated modes: %+v", migrated.LevelList)
	}
	changed, err = MigrateLegacyRuntimeModes(path, RuntimeModeLuaJIT)
	if err != nil || changed {
		t.Fatalf("second migration changed=%v err=%v", changed, err)
	}
	missing := filepath.Join(dir, "missing.json")
	changed, err = MigrateLegacyRuntimeModes(missing, RuntimeModeLuaJIT)
	if err != nil || changed {
		t.Fatalf("missing file changed=%v err=%v", changed, err)
	}
}
