package level

import (
	"dst-admin-go/internal/pkg/utils/dstUtils"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/gameConfig"
	"dst-admin-go/internal/service/levelConfig"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"gopkg.in/ini.v1"
)

// LevelService 关卡服务结构体
type LevelService struct {
	gameProcess      game.Process
	dstConfig        dstConfig.Config
	resolver         *archive.PathResolver
	levelConfigUtils *levelConfig.LevelConfigUtils
}

// NewLevelService 创建关卡服务实例
func NewLevelService(gameProcess game.Process, dstConfig dstConfig.Config, resolver *archive.PathResolver, levelConfigUtils *levelConfig.LevelConfigUtils) *LevelService {
	return &LevelService{
		gameProcess:      gameProcess,
		dstConfig:        dstConfig,
		resolver:         resolver,
		levelConfigUtils: levelConfigUtils,
	}
}

// legacyRuntimeMode 返回集群旧 Bin 配置映射出的每世界默认模式。
func (l *LevelService) legacyRuntimeMode(clusterName string) string {
	if l.dstConfig == nil {
		return ""
	}
	cfg, err := l.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return ""
	}
	return levelConfig.LegacyRuntimeModeFromBin(cfg.Bin)
}

func resolveLevelRuntimeMode(runtimeMode, legacyMode string) string {
	if runtimeMode != "" {
		return runtimeMode
	}
	return legacyMode
}

// GetLevelList 获取关卡列表
func (l *LevelService) GetLevelList(clusterName string) []levelConfig.LevelInfo {
	config, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return []levelConfig.LevelInfo{}
	}
	legacyMode := l.legacyRuntimeMode(clusterName)
	var levels []levelConfig.LevelInfo
	if len(config.LevelList) == 0 {
		masterLevelPath := filepath.Join(l.resolver.ClusterPath(clusterName), "Master")
		if !fileUtils.Exists(masterLevelPath) {
			master := levelConfig.LevelInfo{
				IsMaster:          true,
				LevelName:         "Forest",
				Uuid:              "Master",
				RuntimeMode:       resolveLevelRuntimeMode("", legacyMode),
				Leveldataoverride: "return {}",
				Modoverrides:      "return {}",
				ServerIni:         levelConfig.NewMasterServerIni(),
			}
			l.initLevel(filepath.Join(l.resolver.ClusterPath(clusterName), "Master"), &master)
			levels = append([]levelConfig.LevelInfo{}, master)
			config.LevelList = append(config.LevelList, levelConfig.Item{
				Name: "Forest",
				File: "Master",
			})
			err = l.levelConfigUtils.SaveLevelConfig(clusterName, config)
			if err != nil {
				log.Println(err)
			}
			return levels
		} else {
			// 读取现有的 Master 世界配置
			master := l.GetLevel(clusterName, "Master")
			levels = append([]levelConfig.LevelInfo{}, master)
			config.LevelList = append(config.LevelList, levelConfig.Item{
				Name: "Forest",
				File: "Master",
			})
			cavesLevelPath := filepath.Join(l.resolver.ClusterPath(clusterName), "Caves")
			if fileUtils.Exists(cavesLevelPath) {
				config.LevelList = append(config.LevelList, levelConfig.Item{
					Name: "Caves",
					File: "Caves",
				})
				caves := l.GetLevel(clusterName, "Caves")
				levels = append(levels, caves)
			}
			err = l.levelConfigUtils.SaveLevelConfig(clusterName, config)
			if err != nil {
				log.Println(err)
			}
			return levels
		}
	}
	for i := range config.LevelList {
		level1 := levelConfig.LevelInfo{}
		level1.LevelName = config.LevelList[i].Name
		level1.Uuid = config.LevelList[i].File
		level1.RunVersion = config.LevelList[i].RunVersion
		level1.RuntimeMode = resolveLevelRuntimeMode(config.LevelList[i].RuntimeMode, legacyMode)
		level1.LastRuntimeMode = config.LevelList[i].LastRuntimeMode
		world := l.GetLevel(clusterName, config.LevelList[i].File)
		level1.Leveldataoverride = world.Leveldataoverride
		level1.Modoverrides = world.Modoverrides
		level1.ServerIni = world.ServerIni
		levels = append(levels, level1)
	}
	return levels
}

// GetLevel 获取单个关卡配置
func (l *LevelService) GetLevel(clusterName string, levelName string) levelConfig.LevelInfo {
	levelFolderPath := filepath.Join(l.resolver.ClusterPath(clusterName), levelName)
	config, _ := l.levelConfigUtils.GetLevelConfig(clusterName)
	name := ""
	runtimeMode := ""
	lastRuntimeMode := ""
	if config != nil {
		for _, item := range config.LevelList {
			if item.File == levelName {
				name = item.Name
				runtimeMode = item.RuntimeMode
				lastRuntimeMode = item.LastRuntimeMode
				break
			}
		}
	}
	runtimeMode = resolveLevelRuntimeMode(runtimeMode, l.legacyRuntimeMode(clusterName))

	// 读取 leveldataoverride.lua
	lPath := filepath.Join(levelFolderPath, "leveldataoverride.lua")
	leveldataoverride, err := fileUtils.ReadFile(lPath)
	if err != nil {
		leveldataoverride = "return {}"
	}

	// 读取 modoverrides.lua
	mPath := filepath.Join(levelFolderPath, "modoverrides.lua")
	modoverrides, err := fileUtils.ReadFile(mPath)
	if err != nil {
		modoverrides = "return {}"
	}

	// 读取 server.ini
	sPath := filepath.Join(levelFolderPath, "server.ini")
	serverIni := l.GetServerIni(sPath, levelName == "Master")

	return levelConfig.LevelInfo{
		IsMaster:          levelName == "Master",
		LevelName:         name,
		Uuid:              levelName,
		RuntimeMode:       runtimeMode,
		LastRuntimeMode:   lastRuntimeMode,
		Leveldataoverride: leveldataoverride,
		Modoverrides:      modoverrides,
		ServerIni:         serverIni,
	}
}

func (l *LevelService) GetServerIni(filepath string, isMaster bool) levelConfig.ServerIni {
	fileUtils.CreateFileIfNotExists(filepath)
	var serverPortDefault uint = 10998
	idDefault := 10010

	if isMaster {
		serverPortDefault = 10999
		idDefault = 10000
	}

	serverIni := levelConfig.NewCavesServerIni()
	// 加载 INI 文件
	cfg, err := ini.Load(filepath)
	if err != nil {
		return serverIni
	}

	// [NETWORK]
	NETWORK := cfg.Section("NETWORK")

	serverIni.ServerPort = NETWORK.Key("server_port").MustUint(serverPortDefault)

	// [SHARD]
	SHARD := cfg.Section("SHARD")

	serverIni.IsMaster = SHARD.Key("is_master").MustBool(isMaster)
	serverIni.Name = SHARD.Key("name").String()
	serverIni.Id = SHARD.Key("id").MustUint(uint(idDefault))

	// [ACCOUNT]
	ACCOUNT := cfg.Section("ACCOUNT")
	serverIni.EncodeUserPath = ACCOUNT.Key("encode_user_path").MustBool(true)

	// [STEAM]
	STEAM := cfg.Section("STEAM")

	serverIni.AuthenticationPort = STEAM.Key("authentication_port").MustUint(8766)
	serverIni.MasterServerPort = STEAM.Key("master_server_port").MustUint(27016)

	return serverIni
}

// UpdateLevels 更新多个关卡配置
func (l *LevelService) UpdateLevels(clusterName string, levels []levelConfig.LevelInfo) error {
	for i := range levels {
		config, _ := l.dstConfig.GetDstConfig(clusterName)
		dstUtils.DedicatedServerModsSetup(config, levels[i].Modoverrides)
		err := l.UpdateLevel(clusterName, &levels[i])
		if err != nil {
			return err
		}
	}

	return nil
}

// UpdateLevel 更新单个关卡配置
func (l *LevelService) UpdateLevel(clusterName string, level *levelConfig.LevelInfo) error {
	if !validate.SafeName(level.Uuid) {
		return errors.New("无效的世界 uuid")
	}
	if level.LevelName != "" && !validate.DisplayName(level.LevelName) {
		return errors.New("无效的世界名称")
	}
	levelFolderPath := filepath.Join(l.resolver.ClusterPath(clusterName), level.Uuid)
	fileUtils.CreateDirIfNotExists(levelFolderPath)
	l.initLevel(levelFolderPath, level)

	// 记录level.json 文件
	levelConfig, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return err
	}
	found := false
	for i := range levelConfig.LevelList {
		if level.Uuid == levelConfig.LevelList[i].File {
			levelConfig.LevelList[i].Name = level.LevelName
			if level.RuntimeMode != "" {
				levelConfig.LevelList[i].RuntimeMode = level.RuntimeMode
			}
			if level.LastRuntimeMode != "" {
				levelConfig.LevelList[i].LastRuntimeMode = level.LastRuntimeMode
			}
			found = true
			break
		}
	}
	if !found {
		return errors.New("世界不存在: " + level.Uuid)
	}
	return l.levelConfigUtils.SaveLevelConfig(clusterName, levelConfig)
}

// CreateLevel 创建新关卡
func (l *LevelService) CreateLevel(clusterName string, level *levelConfig.LevelInfo) error {
	if level.LevelName != "" && !validate.DisplayName(level.LevelName) {
		return errors.New("无效的世界名称")
	}
	uuid := ""
	if level.Uuid == "" {
		uuid = l.generateUUID()
	} else {
		if !validate.SafeName(level.Uuid) {
			return errors.New("无效的世界 uuid")
		}
		uuid = level.Uuid
	}
	levelFolderPath := filepath.Join(l.resolver.ClusterPath(clusterName), uuid)
	if err := os.MkdirAll(levelFolderPath, 0755); err != nil {
		return err
	}
	l.initLevel(levelFolderPath, level)

	// 记录level.json 文件
	config, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		_ = fileUtils.DeleteDir(levelFolderPath)
		return err
	}
	config.LevelList = append(config.LevelList, levelConfig.Item{Name: level.LevelName, File: uuid})
	if err := l.levelConfigUtils.SaveLevelConfig(clusterName, config); err != nil {
		_ = fileUtils.DeleteDir(levelFolderPath)
		return err
	}
	level.Uuid = uuid
	return nil
}

// CleanLevel 清理世界的存档会话文件（save/session），保留世界配置与端口设置。
func (l *LevelService) CleanLevel(clusterName, levelName string) error {
	if !validate.SafeName(levelName) {
		return errors.New("无效的世界名称")
	}
	exists := false
	for _, item := range l.GetLevelList(clusterName) {
		if item.Uuid == levelName {
			exists = true
			break
		}
	}
	if !exists {
		return errors.New("世界不存在: " + levelName)
	}

	status, err := l.gameProcess.Status(clusterName, levelName)
	if err != nil {
		return err
	}
	if status {
		return errors.New("请先停止该世界再清理存档")
	}

	sessionPath := filepath.Join(l.resolver.LevelPath(clusterName, levelName), "save", "session")
	if !fileUtils.Exists(sessionPath) {
		return nil
	}
	return fileUtils.DeleteDir(sessionPath)
}

// DeleteLevel 删除关卡
func (l *LevelService) DeleteLevel(clusterName string, levelName string) error {
	if !validate.SafeName(levelName) {
		return errors.New("无效的世界名称")
	}
	exists := false
	for _, item := range l.GetLevelList(clusterName) {
		if item.Uuid == levelName {
			exists = true
			break
		}
	}
	if !exists {
		return errors.New("世界不存在: " + levelName)
	}
	// 停止关卡服务
	if err := l.gameProcess.Stop(clusterName, levelName); err != nil {
		return err
	}

	// 删除关卡目录
	levelPath := filepath.Join(l.resolver.ClusterPath(clusterName), levelName)
	if levelPath == filepath.Clean(l.resolver.ClusterPath(clusterName)) {
		return errors.New("拒绝删除集群根目录")
	}
	if err := fileUtils.DeleteDir(levelPath); err != nil {
		return err
	}

	// 删除 json 文件中的记录
	config, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return err
	}
	newLevelsConfig := levelConfig.LevelConfig{}
	for i := range config.LevelList {
		if config.LevelList[i].File != levelName {
			newLevelsConfig.LevelList = append(newLevelsConfig.LevelList, config.LevelList[i])
		}
	}
	err = l.levelConfigUtils.SaveLevelConfig(clusterName, &newLevelsConfig)

	// TODO 同时删除定时任务和自动维护

	return err
}

// initLevel 初始化关卡文件
func (l *LevelService) initLevel(levelFolderPath string, level *levelConfig.LevelInfo) {

	lPath := filepath.Join(levelFolderPath, "leveldataoverride.lua")
	mPath := filepath.Join(levelFolderPath, "modoverrides.lua")
	sPath := filepath.Join(levelFolderPath, "server.ini")

	fileUtils.CreateFileIfNotExists(lPath)
	fileUtils.CreateFileIfNotExists(mPath)
	fileUtils.CreateFileIfNotExists(sPath)

	fileUtils.WriterTXT(lPath, level.Leveldataoverride)
	fileUtils.WriterTXT(mPath, level.Modoverrides)
	serverBuf, err := l.ParseTemplate(level.ServerIni)
	if err != nil {
		log.Println("解析 server.ini 模板失败:", err)
		return
	}
	fileUtils.WriterTXT(sPath, serverBuf)
}

// ParseTemplate 解析服务器配置模板
func (l *LevelService) ParseTemplate(serverIni levelConfig.ServerIni) (string, error) {
	return dstUtils.ParseTemplate(gameConfig.ServerIniTemplate, serverIni)
}

// generateUUID 生成 UUID
func (l *LevelService) generateUUID() string {
	// 简化实现，实际应该使用标准的 UUID 生成库
	return "level_" + strconv.FormatInt(time.Now().UnixNano(), 10)
}
