package aicontrol

import (
	"dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/playerinventory"
	"dst-admin-go/internal/service/savehealth"
	"errors"
	"fmt"
	"strings"
)

type Tool struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

type Service struct {
	config      dstConfig.Config
	archive     *archive.PathResolver
	backups     *backup.BackupService
	level       *level.LevelService
	gameProcess game.Process
	health      *savehealth.Service
	inventory   *playerinventory.Service
}

func NewService(
	config dstConfig.Config,
	archive *archive.PathResolver,
	backups *backup.BackupService,
	levelService *level.LevelService,
	gameProcess game.Process,
	health *savehealth.Service,
	inventory *playerinventory.Service,
) *Service {
	return &Service{
		config:      config,
		archive:     archive,
		backups:     backups,
		level:       levelService,
		gameProcess: gameProcess,
		health:      health,
		inventory:   inventory,
	}
}

func (s *Service) ListTools() []Tool {
	return []Tool{
		{
			Name:        "dst_status",
			Description: "查询当前集群各世界的运行状态。",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "list_backups",
			Description: "列出当前集群的 ZIP 备份文件。",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "save_health",
			Description: "检查当前集群存档配置与目录健康状态。",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "player_inventory",
			Description: "只读读取指定玩家最近存档快照中的背包与装备。",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"levelName": map[string]interface{}{"type": "string", "description": "世界 UUID，例如 Master"},
					"kuId":      map[string]interface{}{"type": "string", "description": "玩家 KU ID"},
					"session":   map[string]interface{}{"type": "string", "description": "可选 session ID"},
				},
				"required": []string{"levelName", "kuId"},
			},
		},
	}
}

func stringArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	if value, ok := args[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func (s *Service) Call(clusterName, name string, args map[string]interface{}) (interface{}, error) {
	switch name {
	case "dst_status":
		if s.config == nil || s.gameProcess == nil {
			return nil, errors.New("状态服务未初始化")
		}
		if _, err := s.config.GetDstConfig(clusterName); err != nil {
			return nil, err
		}
		levels := []map[string]interface{}{}
		if s.level != nil {
			for _, lv := range s.level.GetLevelList(clusterName) {
				running, err := s.gameProcess.Status(clusterName, lv.Uuid)
				item := map[string]interface{}{
					"uuid":     lv.Uuid,
					"name":     lv.LevelName,
					"isMaster": lv.IsMaster,
					"running":  running,
				}
				if err != nil {
					item["error"] = err.Error()
				}
				levels = append(levels, item)
			}
		}
		return map[string]interface{}{"clusterName": clusterName, "levels": levels}, nil
	case "list_backups":
		if s.backups == nil {
			return nil, errors.New("备份服务未初始化")
		}
		list, err := s.backups.GetBackupList(clusterName)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{"backups": list}, nil
	case "save_health":
		if s.health == nil {
			return nil, errors.New("健康检查服务未初始化")
		}
		return s.health.Check(clusterName)
	case "player_inventory":
		if s.inventory == nil || s.archive == nil {
			return nil, errors.New("玩家背包服务未初始化")
		}
		levelName := stringArg(args, "levelName")
		kuId := stringArg(args, "kuId")
		session := stringArg(args, "session")
		if !validate.SafeName(levelName) {
			return nil, errors.New("无效的 levelName")
		}
		if !validate.KuID(kuId) {
			return nil, errors.New("无效的 kuId")
		}
		levelPath := s.archive.LevelPath(clusterName, levelName)
		return s.inventory.ReadSave(levelPath, levelName, kuId, session)
	default:
		return nil, fmt.Errorf("未知工具: %s", name)
	}
}
