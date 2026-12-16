package world

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	ziputil "dst-admin-go/internal/pkg/utils/zip"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/fsutil"
	"dst-admin-go/internal/service/levelConfig"

	"gopkg.in/ini.v1"
)

const preinstallTemplatesDir = "static/preinstall"

type resolvedWorldTemplate struct {
	Name              string
	Dir               string
	LevelDataOverride string
	ModOverrides      string
	HasLevelData      bool
	HasModOverrides   bool
	ServerIni         *levelConfig.ServerIni
}

// resolveTemplatePath validates a template name and returns its directory.
func resolveTemplatePath(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !pkgvalidate.SafeName(name) {
		return "", apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "无效的模板名称")
	}
	path, err := pkgvalidate.SafeJoin(preinstallTemplatesDir, name)
	if err != nil {
		return "", apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "无效的模板名称")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "模板不存在: "+name)
		}
		return "", apperrors.Internal("读取模板失败", err)
	}
	if !info.IsDir() {
		return "", apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板路径不是目录: "+name)
	}
	return path, nil
}

func templateFileExists(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && !info.IsDir()
}

func templateConfigDir(dir string, isMaster bool) (string, error) {
	configFiles := []string{"leveldataoverride.lua", "modoverrides.lua", "server.ini"}
	for _, name := range configFiles {
		if templateFileExists(filepath.Join(dir, name)) {
			return dir, nil
		}
	}

	nestedName := "Caves"
	if isMaster {
		nestedName = "Master"
	}
	nested := filepath.Join(dir, nestedName)
	if info, err := os.Lstat(nested); err == nil && info.IsDir() {
		for _, name := range configFiles {
			if templateFileExists(filepath.Join(nested, name)) {
				return nested, nil
			}
		}
	}
	return "", apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板缺少匹配的世界配置文件: "+filepath.Base(dir))
}

func readTemplateConfig(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, apperrors.Internal("读取模板文件失败", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", false, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板文件不能是符号链接: "+filepath.Base(path))
	}
	if !info.Mode().IsRegular() {
		return "", false, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板文件不是普通文件: "+filepath.Base(path))
	}
	if info.Size() > maxConfigSize {
		return "", false, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, filepath.Base(path)+" 超过 1MiB 大小限制")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false, apperrors.Internal("读取模板文件失败", err)
	}
	return string(b), true, nil
}

func validateTemplateLua(content string) error {
	if strings.TrimSpace(content) == "" {
		return errors.New("文件为空")
	}
	return validateLuaContent(content)
}

// Only a cluster template can replace an entire save. A loose world template
// with server.ini or Lua at its root belongs to the create-world flow.
func validateClusterTemplate(dir string) error {
	content, found, err := readTemplateConfig(filepath.Join(dir, "cluster.ini"))
	if err != nil {
		return err
	}
	if !found || strings.TrimSpace(content) == "" || validateIniContent(content) != nil {
		return apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "集群模板缺少有效的 cluster.ini")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return apperrors.Internal("读取集群模板失败", err)
	}
	for _, entry := range entries {
		if entry.IsDir() && templateFileExists(filepath.Join(dir, entry.Name(), "server.ini")) {
			return nil
		}
	}
	return apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "集群模板缺少世界目录和 server.ini")
}

func parseTemplateServerIni(content string, base levelConfig.ServerIni) (levelConfig.ServerIni, error) {
	cfg, err := ini.Load([]byte(content))
	if err != nil {
		return base, err
	}
	for _, field := range []struct {
		section, key string
		dest         *uint
	}{
		{"NETWORK", "server_port", &base.ServerPort}, {"SHARD", "id", &base.Id},
		{"STEAM", "authentication_port", &base.AuthenticationPort}, {"STEAM", "master_server_port", &base.MasterServerPort},
	} {
		key, err := cfg.Section(field.section).GetKey(field.key)
		if err != nil {
			continue
		}
		value, err := key.Uint()
		if err != nil || (field.key != "id" && (value == 0 || value > 65535)) {
			return base, errors.New("无效的 " + field.key)
		}
		*field.dest = value
	}
	if key, err := cfg.Section("ACCOUNT").GetKey("encode_user_path"); err == nil {
		base.EncodeUserPath, err = key.Bool()
		if err != nil {
			return base, err
		}
	}
	return base, nil
}

func loadWorldTemplate(name string, isMaster bool) (resolvedWorldTemplate, error) {
	name = strings.TrimSpace(name)
	dir, err := resolveTemplatePath(name)
	if err != nil {
		return resolvedWorldTemplate{}, err
	}
	configDir, err := templateConfigDir(dir, isMaster)
	if err != nil {
		return resolvedWorldTemplate{}, err
	}

	levelPath := filepath.Join(configDir, "leveldataoverride.lua")
	levelContent, hasLevel, err := readTemplateConfig(levelPath)
	if err != nil {
		return resolvedWorldTemplate{}, err
	}
	if hasLevel {
		if err := validateTemplateLua(levelContent); err != nil {
			return resolvedWorldTemplate{}, apperrors.WithDetails(
				apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板 leveldataoverride.lua 格式错误: "+err.Error()),
				map[string]any{"template": name, "file": "leveldataoverride.lua"},
			)
		}
	}

	modPath := filepath.Join(configDir, "modoverrides.lua")
	modContent, hasMod, err := readTemplateConfig(modPath)
	if err != nil {
		return resolvedWorldTemplate{}, err
	}
	if hasMod {
		if err := validateTemplateLua(modContent); err != nil {
			return resolvedWorldTemplate{}, apperrors.WithDetails(
				apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板 modoverrides.lua 格式错误: "+err.Error()),
				map[string]any{"template": name, "file": "modoverrides.lua"},
			)
		}
	}

	iniPath := filepath.Join(configDir, "server.ini")
	iniContent, hasIni, err := readTemplateConfig(iniPath)
	if err != nil {
		return resolvedWorldTemplate{}, err
	}
	if !hasLevel && !hasMod && !hasIni {
		return resolvedWorldTemplate{}, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板缺少世界配置文件: "+name)
	}

	var parsedIni *levelConfig.ServerIni
	if hasIni {
		base := levelConfig.NewCavesServerIni()
		if isMaster {
			base = levelConfig.NewMasterServerIni()
		}
		parsed, parseErr := parseTemplateServerIni(iniContent, base)
		if parseErr != nil {
			return resolvedWorldTemplate{}, apperrors.WithDetails(
				apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "模板 server.ini 格式错误: "+parseErr.Error()),
				map[string]any{"template": name, "file": "server.ini"},
			)
		}
		parsedIni = &parsed
	}

	return resolvedWorldTemplate{
		Name:              name,
		Dir:               dir,
		LevelDataOverride: levelContent,
		ModOverrides:      modContent,
		HasLevelData:      hasLevel,
		HasModOverrides:   hasMod,
		ServerIni:         parsedIni,
	}, nil
}

func (s *DomainService) backupClusterDir(cluster, clusterPath string) (string, error) {
	backupDir := ""
	if s.dstCfg != nil {
		if cfg, err := s.dstCfg.GetDstConfig(cluster); err == nil {
			backupDir = strings.TrimSpace(cfg.Backup)
		}
	}
	if backupDir == "" {
		backupDir = filepath.Join(s.dataDir(), "backups", "preinstall")
	}
	if !pkgvalidate.SafeName(cluster) {
		return "", apperrors.Internal("无效的集群名称", nil)
	}
	absBackup, err := filepath.Abs(backupDir)
	if err != nil {
		return "", err
	}
	absCluster, err := filepath.Abs(clusterPath)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(absCluster, absBackup); err == nil && filepath.IsLocal(rel) {
		return "", apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "备份目录不能位于集群存档内")
	}
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", apperrors.Internal("创建备份目录失败", err)
	}
	fileName := cluster + "-" + backupTimestamp() + ".zip"
	dst, err := pkgvalidate.SafeJoin(backupDir, fileName)
	if err != nil {
		return "", apperrors.Internal("生成备份文件名失败", err)
	}
	tmp, err := os.CreateTemp(backupDir, ".preinstall-backup-*.zip")
	if err != nil {
		return "", apperrors.Internal("创建备份临时文件失败", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	defer os.Remove(tmpPath)
	if err := ziputil.Zip(clusterPath, tmpPath); err != nil {
		return "", apperrors.Internal("备份当前存档失败", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return "", apperrors.Internal("保存当前存档备份失败", err)
	}
	return dst, nil
}

func restorePreservedClusterFiles(oldCluster, stagedCluster string) error {
	for _, name := range []string{"adminlist.txt", "blocklist.txt", "cluster_token.txt", "whitelist.txt"} {
		src := filepath.Join(oldCluster, name)
		info, err := os.Lstat(src)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := fsutil.CopyFile(src, filepath.Join(stagedCluster, name), 0); err != nil {
			return err
		}
	}
	return nil
}
