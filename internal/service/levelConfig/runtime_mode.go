package levelConfig

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"dst-admin-go/internal/platform/fsutil"
)

const (
	RuntimeModeGame    = "game"
	RuntimeModeLuaJIT  = "luajit"
	RuntimeModeArenaGC = "arena-gc"
)

// LegacyRuntimeModeFromBin maps legacy cluster-level Bin values to a per-world
// runtimeMode. Unknown values return "" and must not be rewritten.
func LegacyRuntimeModeFromBin(bin int) string {
	switch bin {
	case 32, 64, 164:
		return RuntimeModeGame
	case 100, 200:
		return RuntimeModeLuaJIT
	default:
		return ""
	}
}

// ResolveLaunchRuntimeMode chooses the mode used to launch a world: the saved
// per-world mode first, then the legacy cluster Bin mapping, then the last
// successful mode, and finally the vanilla game mode for new worlds.
func ResolveLaunchRuntimeMode(runtimeMode, lastRuntimeMode string, bin int) string {
	if mode := strings.TrimSpace(runtimeMode); mode != "" {
		return mode
	}
	if mode := LegacyRuntimeModeFromBin(bin); mode != "" {
		return mode
	}
	if mode := strings.TrimSpace(lastRuntimeMode); mode != "" {
		return mode
	}
	return RuntimeModeGame
}

// RuntimeModeFromVMType maps a DST -lua_vm_type value to a runtimeMode.
func RuntimeModeFromVMType(vmType string) string {
	switch strings.ToLower(strings.TrimSpace(vmType)) {
	case "game":
		return RuntimeModeGame
	case "jit":
		return RuntimeModeLuaJIT
	case "jit_gen", "jit-gen":
		return RuntimeModeArenaGC
	default:
		return ""
	}
}

// VMTypeFromRuntimeMode maps a runtimeMode to the DST -lua_vm_type value.
func VMTypeFromRuntimeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case RuntimeModeGame:
		return "game"
	case RuntimeModeLuaJIT:
		return "jit"
	case RuntimeModeArenaGC:
		return "jit_gen"
	default:
		return ""
	}
}

// ReadLevelRuntimeMode returns the persisted runtimeMode and lastRuntimeMode
// for worldUUID from a cluster's level.json file. Missing files or entries
// yield empty strings.
func ReadLevelRuntimeMode(levelJSONPath, worldUUID string) (runtimeMode, lastRuntimeMode string) {
	data, err := os.ReadFile(levelJSONPath)
	if err != nil {
		return "", ""
	}
	var cfg LevelConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return "", ""
	}
	for _, item := range cfg.LevelList {
		if item.File == worldUUID {
			return item.RuntimeMode, item.LastRuntimeMode
		}
	}
	return "", ""
}

// UpdateLevelRuntimeMode atomically updates runtimeMode and/or
// lastRuntimeMode for the world identified by worldUUID in level.json. Empty
// values leave the existing field unchanged.
func UpdateLevelRuntimeMode(levelJSONPath, worldUUID, runtimeMode, lastRuntimeMode string) error {
	data, err := os.ReadFile(levelJSONPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errors.New("level.json 不存在")
		}
		return err
	}
	var cfg LevelConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}
	found := false
	for i := range cfg.LevelList {
		if cfg.LevelList[i].File != worldUUID {
			continue
		}
		if runtimeMode != "" {
			cfg.LevelList[i].RuntimeMode = runtimeMode
		}
		if lastRuntimeMode != "" {
			cfg.LevelList[i].LastRuntimeMode = lastRuntimeMode
		}
		found = true
		break
	}
	if !found {
		return errors.New("世界不存在: " + worldUUID)
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(levelJSONPath, encoded, 0o644)
}
