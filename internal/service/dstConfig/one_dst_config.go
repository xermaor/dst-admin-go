package dstConfig

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/validate"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"gorm.io/gorm"
)

const DstConfigPath = "dst_config"

type OneDstConfig struct {
	db            *gorm.DB
	dstConfigPath string

	fileMu sync.Mutex
	saveMu sync.Mutex

	listenersMu    sync.RWMutex
	listeners      []saveListenerEntry
	nextListenerID uint64
}

func NewOneDstConfig(cfg *config.Config, db *gorm.DB) *OneDstConfig {
	dataDir := config.DefaultDataDir
	if cfg != nil && cfg.DataDir != "" {
		dataDir = cfg.DataDir
	}
	path := filepath.Join(dataDir, DstConfigPath)
	return &OneDstConfig{
		db:            db,
		dstConfigPath: path,
	}
}

func (o *OneDstConfig) kleiBasePath(config DstConfig) string {

	home, _ := os.UserHomeDir()

	persistentStorageRoot := config.Persistent_storage_root
	confDir := config.Conf_dir
	if persistentStorageRoot != "" {
		if confDir == "" {
			confDir = "DoNotStarveTogether"
		}
		kleiDstPath := filepath.Join(persistentStorageRoot, confDir)
		return kleiDstPath
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(
			home,
			"Documents",
			"klei",
			"DoNotStarveTogether",
		)
	}

	return filepath.Join(
		home,
		".klei",
		"DoNotStarveTogether",
	)
}

func (o *OneDstConfig) GetDstConfig(clusterName string) (DstConfig, error) {
	o.fileMu.Lock()
	defer o.fileMu.Unlock()
	dstConfig := DstConfig{}

	if dstConfigPath := filepath.Dir(o.dstConfigPath); dstConfigPath != "" {
		if err := os.MkdirAll(dstConfigPath, 0755); err != nil {
			return dstConfig, err
		}
	}
	//判断是否存在，不存在创建一个
	if !fileUtils.Exists(o.dstConfigPath) {
		if err := fileUtils.CreateFile(o.dstConfigPath); err != nil {
			return dstConfig, err
		}
	}
	data, err := fileUtils.ReadLnFile(o.dstConfigPath)
	if err != nil {
		return dstConfig, err
	}
	legacyBin := 0
	hasArch := false
	hasFlPatch := false
	parsedArch := 0
	parsedFlPatch := false
	for _, value := range data {
		line := strings.TrimSpace(value)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.ReplaceAll(strings.TrimSpace(val), "\\n", "")
		switch key {
		case "steamcmd":
			dstConfig.Steamcmd = val
		case "force_install_dir":
			dstConfig.Force_install_dir = val
		case "donot_starve_server_directory":
			dstConfig.DoNotStarveServerDirectory = val
		case "persistent_storage_root":
			dstConfig.Persistent_storage_root = val
		case "cluster":
			dstConfig.Cluster = val
		case "backup":
			dstConfig.Backup = val
		case "mod_download_path":
			dstConfig.Mod_download_path = val
		case "arch":
			arch, err := strconv.Atoi(val)
			if err == nil && (arch == Arch32 || arch == Arch64) {
				parsedArch = arch
				hasArch = true
			}
		case "fl_patch_enabled":
			enabled, err := strconv.ParseBool(val)
			if err == nil {
				parsedFlPatch = enabled
				hasFlPatch = true
			}
		case "bin":
			bin, _ := strconv.ParseInt(val, 10, 64)
			dstConfig.Bin = int(bin)
			legacyBin = int(bin)
		case "beta":
			beta, _ := strconv.ParseInt(val, 10, 64)
			dstConfig.Beta = int(beta)
		case "ugc_directory":
			dstConfig.Ugc_directory = val
		case "conf_dir":
			dstConfig.Conf_dir = val
		}
	}
	// 设置默认值，与饥荒本体 -cluster 参数的默认值 "Cluster_1" 保持一致，
	// 方便直接迁移使用原版默认目录名的已有存档
	if dstConfig.Cluster == "" {
		dstConfig.Cluster = "Cluster_1"
	}
	if dstConfig.Backup == "" {
		defaultPath := filepath.Join(o.kleiBasePath(dstConfig), "backup")
		fileUtils.CreateDirIfNotExists(defaultPath)
		dstConfig.Backup = defaultPath
	}
	if dstConfig.Mod_download_path == "" {
		defaultPath := filepath.Join(o.kleiBasePath(dstConfig), "mod_config_download")
		fileUtils.CreateDirIfNotExists(defaultPath)
		dstConfig.Mod_download_path = defaultPath
	}
	if dstConfig.Bin == 0 {
		dstConfig.Bin = 32
		legacyBin = 32
	}
	if hasArch {
		dstConfig.Arch = parsedArch
		if hasFlPatch {
			dstConfig.FlPatchEnabled = parsedFlPatch
		} else {
			dstConfig.FlPatchEnabled = PerformancePatchEnabled(legacyBin)
		}
		if dstConfig.Arch == Arch32 {
			dstConfig.FlPatchEnabled = false
		}
		dstConfig.Bin = LegacyBin(dstConfig.Arch, dstConfig.FlPatchEnabled)
	} else {
		// Legacy file: derive the structured fields while keeping the original
		// bin value so launch fallback behavior stays intact until migration.
		dstConfig.LegacyConfig = true
		dstConfig.Arch = ArchFromBin(legacyBin)
		dstConfig.FlPatchEnabled = dstConfig.Arch == Arch64 && PerformancePatchEnabled(legacyBin)
		if LegacyRuntimeModeFromBin(legacyBin) == legacyRuntimeModeLuaJIT {
			dstConfig.LegacyDefaultRuntimeMode = legacyRuntimeModeLuaJIT
		}
	}
	dstConfig.ContainerMode = os.Getenv("DST_ADMIN_CONTAINER_MODE") == "true"
	dstConfig.FlPatchSupported = runtime.GOOS == "linux" && runtime.GOARCH == "amd64"
	return dstConfig, nil
}

func writeConfigAtomic(path string, lines []string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".dst-config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	for _, line := range lines {
		if _, err := tmp.WriteString(line + "\n"); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (o *OneDstConfig) SaveDstConfig(clusterName string, dstConfig DstConfig) error {
	o.saveMu.Lock()
	defer o.saveMu.Unlock()

	oldDstConfig, err := o.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	if dstConfig.Arch != 0 && dstConfig.Arch != Arch32 && dstConfig.Arch != Arch64 {
		return errors.New("服务器架构仅支持 32 或 64 位")
	}
	dstConfig.NormalizeLaunchConfig()
	for _, value := range []string{
		dstConfig.Steamcmd,
		dstConfig.Force_install_dir,
		dstConfig.DoNotStarveServerDirectory,
		dstConfig.Ugc_directory,
		dstConfig.Conf_dir,
		dstConfig.Persistent_storage_root,
		dstConfig.Cluster,
		dstConfig.Backup,
		dstConfig.Mod_download_path,
	} {
		if strings.ContainsAny(value, "\r\n") {
			return errors.New("配置值不能包含换行符")
		}
	}
	if dstConfig.Cluster != "" && !validate.DisplayName(dstConfig.Cluster) {
		return errors.New("集群名称无效")
	}
	if dstConfig.Steamcmd == "" {
		dstConfig.Steamcmd = oldDstConfig.Steamcmd
	}
	if dstConfig.Force_install_dir == "" {
		dstConfig.Force_install_dir = oldDstConfig.Force_install_dir
	}
	if dstConfig.Cluster == "" {
		dstConfig.Cluster = oldDstConfig.Cluster
	}
	if dstConfig.Backup == "" {
		dstConfig.Backup = oldDstConfig.Backup
	}
	if dstConfig.Mod_download_path == "" {
		dstConfig.Mod_download_path = oldDstConfig.Mod_download_path
	}

	lines := []string{
		"steamcmd=" + dstConfig.Steamcmd,
		"force_install_dir=" + dstConfig.Force_install_dir,
		"donot_starve_server_directory=" + dstConfig.DoNotStarveServerDirectory,
		"ugc_directory=" + dstConfig.Ugc_directory,
		"conf_dir=" + dstConfig.Conf_dir,
		"persistent_storage_root=" + dstConfig.Persistent_storage_root,
		"cluster=" + dstConfig.Cluster,
		"backup=" + dstConfig.Backup,
		"mod_download_path=" + dstConfig.Mod_download_path,
		"arch=" + strconv.Itoa(dstConfig.Arch),
		"fl_patch_enabled=" + strconv.FormatBool(dstConfig.FlPatchEnabled),
		"bin=" + strconv.Itoa(dstConfig.Bin),
		"beta=" + strconv.Itoa(dstConfig.Beta),
	}
	o.fileMu.Lock()
	err = writeConfigAtomic(o.dstConfigPath, lines)
	o.fileMu.Unlock()
	if err != nil {
		return err
	}
	updatedDstConfig, err := o.GetDstConfig("")
	if err != nil {
		return err
	}
	if oldDstConfig != updatedDstConfig {
		o.notifySave(ConfigChange{Old: oldDstConfig, New: updatedDstConfig})
	}
	return nil
}
