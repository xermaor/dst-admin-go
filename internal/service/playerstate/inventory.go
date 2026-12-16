package playerstate

import (
	"context"
	"strings"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/levelConfig"
)

// Inventory returns the read-only save-backed inventory snapshot for a player,
// using the Master/first world when no world is supplied.
func (s *Service) Inventory(ctx context.Context, kuID string) (any, error) {
	return s.InventoryWithWorld(ctx, kuID, "", "")
}

// InventoryWithWorld returns the read-only save-backed inventory snapshot for
// a player in the given world and optional save session.
func (s *Service) InventoryWithWorld(ctx context.Context, kuID, world, session string) (any, error) {
	_ = ctx
	ku := strings.TrimSpace(kuID)
	if !validate.KuID(ku) {
		return nil, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "无效的玩家 KuId")
	}
	if s.invSvc == nil {
		return nil, apperrors.Internal("玩家背包服务未初始化", nil)
	}
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	var lv levelConfig.LevelInfo
	world = strings.TrimSpace(world)
	if world != "" && !strings.EqualFold(world, "all") {
		resolved, err := s.resolveWorld(cluster, world)
		if err != nil {
			return nil, err
		}
		lv = resolved
	} else {
		if s.levelSvc == nil {
			return nil, apperrors.Internal("世界服务未初始化", nil)
		}
		levels := s.levelSvc.GetLevelList(cluster)
		if len(levels) > 0 {
			lv = levels[0]
			for _, candidate := range levels {
				if candidate.IsMaster || candidate.Uuid == "Master" {
					lv = candidate
					break
				}
			}
		}
	}
	if lv.Uuid == "" {
		return nil, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "没有可用的世界存档")
	}
	levelPath, err := s.invSvc.ResolveLevelPath(cluster, lv.Uuid)
	if err != nil {
		return nil, apperrors.Internal("解析世界路径失败", err)
	}
	result, err := s.invSvc.ReadSave(levelPath, lv.Uuid, ku, strings.TrimSpace(session))
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "不存在"), strings.Contains(msg, "没有可用"):
			return nil, apperrors.NotFound(apperrors.ERR_NOT_FOUND, msg)
		case strings.Contains(msg, "无效"):
			return nil, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, msg)
		default:
			return nil, apperrors.New(422, apperrors.ERR_INVALID_PARAMS, msg)
		}
	}
	out := InventorySnapshot{
		KuID:       ku,
		WorldUUID:  lv.Uuid,
		CapturedAt: result.CapturedAt,
		LevelName:  result.LevelName,
		SessionID:  result.SessionID,
		FileName:   result.FileName,
		Character:  result.Character,
		Equipment:  result.Equipment,
		Inventory:  result.Inventory,
		Warnings:   result.Warnings,
		Partial:    result.Partial,
		Source:     result.Source,
	}
	if result.ActiveItem != nil {
		out.ActiveItem = result.ActiveItem
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	return out, nil
}
