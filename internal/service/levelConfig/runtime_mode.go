package levelConfig

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"dst-admin-go/internal/platform/fsutil"
)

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
