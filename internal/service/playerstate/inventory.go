package playerstate

import (
	"context"
	"errors"
	"strings"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/playerinventory"
)

const errSourceAmbiguousCode = "ERR_SOURCE_AMBIGUOUS"

// InventoryQuery returns the unified live/save-backed inventory snapshot.
// source accepts auto (default), live, or save. When auto finds the player
// online, it reads the live runtime state; otherwise it falls back to the
// latest save snapshot.
func (s *Service) InventoryQuery(ctx context.Context, kuID, world, session, source, sourceID string, refresh bool) (InventorySnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ku := strings.TrimSpace(kuID)
	if !validate.KuID(ku) {
		return InventorySnapshot{}, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "无效的玩家 KuId")
	}
	if s.invSvc == nil {
		return InventorySnapshot{}, apperrors.Internal("玩家背包服务未初始化", nil)
	}
	mode := strings.ToLower(strings.TrimSpace(source))
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "live" && mode != "save" {
		return InventorySnapshot{}, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "source 仅支持 auto、live 或 save")
	}
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	world = strings.TrimSpace(world)
	if mode == "save" {
		lv, err := s.inventorySaveWorld(cluster, world)
		if err != nil {
			return InventorySnapshot{}, err
		}
		return s.readSaveInventory(ku, cluster, lv, session, sourceID, refresh)
	}
	lv, online, locateErr := s.locateInventoryWorld(ctx, cluster, world, ku)
	if locateErr != nil {
		return InventorySnapshot{}, locateErr
	}
	if online {
		result, err := s.collectLiveInventory(ctx, cluster, lv, ku)
		if err != nil {
			return InventorySnapshot{}, err
		}
		return toInventorySnapshot(ku, lv.Uuid, result), nil
	}
	if mode == "live" {
		running := false
		if lv.Uuid != "" {
			if ok, err := s.worldRunning(cluster, lv.Uuid); err == nil {
				running = ok
			}
		}
		if lv.Uuid != "" && !running {
			return InventorySnapshot{}, apperrors.Conflict(apperrors.ERR_WORLD_NOT_RUNNING, "世界未运行，无法读取在线背包")
		}
		return InventorySnapshot{}, apperrors.Conflict(apperrors.ERR_PLAYER_OFFLINE, "玩家不在线")
	}
	if lv.Uuid == "" {
		lv, err := s.inventorySaveWorld(cluster, world)
		if err != nil {
			return InventorySnapshot{}, err
		}
		return s.readSaveInventory(ku, cluster, lv, session, sourceID, refresh)
	}
	return s.readSaveInventory(ku, cluster, lv, session, sourceID, refresh)
}

// Inventory returns the read-only save-backed inventory snapshot for a player,
// using the Master/first world when no world is supplied.
func (s *Service) Inventory(ctx context.Context, kuID string) (any, error) {
	return s.InventoryWithWorld(ctx, kuID, "", "")
}

// InventoryWithWorld returns the read-only save-backed inventory snapshot for
// a player in the given world and optional save session.
func (s *Service) InventoryWithWorld(ctx context.Context, kuID, world, session string) (any, error) {
	out, err := s.InventoryQuery(ctx, kuID, world, session, "save", "", false)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) defaultInventoryWorld(cluster string) (levelConfig.LevelInfo, error) {
	if s.levelSvc == nil {
		return levelConfig.LevelInfo{}, apperrors.Internal("世界服务未初始化", nil)
	}
	levels := s.levelSvc.GetLevelList(cluster)
	if len(levels) == 0 {
		return levelConfig.LevelInfo{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "没有可用的世界存档")
	}
	lv := levels[0]
	for _, candidate := range levels {
		if candidate.IsMaster || candidate.Uuid == "Master" {
			lv = candidate
			break
		}
	}
	return lv, nil
}

func (s *Service) inventorySaveWorld(cluster, world string) (levelConfig.LevelInfo, error) {
	world = strings.TrimSpace(world)
	if world != "" && !strings.EqualFold(world, "all") {
		return s.resolveWorld(cluster, world)
	}
	return s.defaultInventoryWorld(cluster)
}

// locateInventoryWorld resolves the world to inspect and reports whether kuID
// is currently present in its live snapshot.
func (s *Service) locateInventoryWorld(ctx context.Context, cluster, world, kuID string) (levelConfig.LevelInfo, bool, error) {
	world = strings.TrimSpace(world)
	if world != "" && !strings.EqualFold(world, "all") {
		lv, err := s.resolveWorld(cluster, world)
		if err != nil {
			return levelConfig.LevelInfo{}, false, err
		}
		running, err := s.worldRunning(cluster, lv.Uuid)
		if err != nil {
			return lv, false, err
		}
		if !running {
			return lv, false, nil
		}
		snap, err := s.SnapshotWorld(ctx, lv.Uuid)
		if err != nil {
			return lv, false, err
		}
		for _, p := range snap.Players {
			if p.KuID == kuID {
				return lv, true, nil
			}
		}
		return lv, false, nil
	}
	if s.levelSvc == nil {
		return levelConfig.LevelInfo{}, false, apperrors.Internal("世界服务未初始化", nil)
	}
	levels := s.levelSvc.GetLevelList(cluster)
	var selected levelConfig.LevelInfo
	for _, candidate := range levels {
		if selected.Uuid == "" || candidate.IsMaster || candidate.Uuid == "Master" {
			selected = candidate
		}
	}
	if len(levels) == 0 {
		return levelConfig.LevelInfo{}, false, nil
	}
	anyRunning := false
	anySnapshot := false
	var lastErr error
	for _, candidate := range levels {
		running, err := s.worldRunning(cluster, candidate.Uuid)
		if err != nil {
			lastErr = err
			continue
		}
		if !running {
			continue
		}
		anyRunning = true
		snap, err := s.SnapshotWorld(ctx, candidate.Uuid)
		if err != nil {
			lastErr = err
			continue
		}
		anySnapshot = true
		for _, p := range snap.Players {
			if p.KuID == kuID {
				return candidate, true, nil
			}
		}
	}
	if anyRunning && !anySnapshot && lastErr != nil {
		return selected, false, lastErr
	}
	return selected, false, nil
}

func (s *Service) readSaveInventory(ku, cluster string, lv levelConfig.LevelInfo, session, sourceID string, refresh bool) (InventorySnapshot, error) {
	levelPath, err := s.invSvc.ResolveLevelPath(cluster, lv.Uuid)
	if err != nil {
		return InventorySnapshot{}, apperrors.Internal("解析世界路径失败", err)
	}
	result, err := s.invSvc.ReadSaveWithOptions(levelPath, lv.Uuid, ku, playerinventory.SaveOptions{
		SessionID: strings.TrimSpace(session),
		SourceID:  strings.TrimSpace(sourceID),
		Refresh:   refresh,
	})
	if err != nil {
		var ambiguous *playerinventory.AmbiguousSourceError
		if errors.As(err, &ambiguous) {
			appErr := apperrors.Conflict(errSourceAmbiguousCode, ambiguous.Error())
			return InventorySnapshot{}, apperrors.WithDetails(appErr, map[string]any{"candidates": ambiguous.Candidates})
		}
		if errors.Is(err, playerinventory.ErrSourceNotFound) {
			return InventorySnapshot{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, err.Error())
		}
		msg := err.Error()
		switch {
		case strings.Contains(msg, "不存在"), strings.Contains(msg, "没有可用"), strings.Contains(msg, "未找到"):
			return InventorySnapshot{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, msg)
		case strings.Contains(msg, "无效"):
			return InventorySnapshot{}, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, msg)
		default:
			return InventorySnapshot{}, apperrors.New(422, apperrors.ERR_INVALID_PARAMS, msg)
		}
	}
	return toInventorySnapshot(ku, lv.Uuid, result), nil
}

func toInventorySnapshot(ku, worldUUID string, result playerinventory.Result) InventorySnapshot {
	equipment := result.Equipment
	if equipment == nil {
		equipment = []playerinventory.Item{}
	}
	inventory := result.Inventory
	if inventory == nil {
		inventory = []playerinventory.Item{}
	}
	warnings := result.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	limits := result.LimitsReached
	if limits == nil {
		limits = []string{}
	}
	status := result.Status
	if status == "" {
		if result.Partial {
			status = playerinventory.StatusPartial
		} else {
			status = playerinventory.StatusComplete
		}
	}
	coverage := result.Coverage
	if coverage == "" {
		coverage = playerinventory.CoverageStandardComponents
	}
	source := result.Source
	if source == "" {
		source = "save"
	}
	out := InventorySnapshot{
		KuID:           ku,
		WorldUUID:      worldUUID,
		SourceID:       result.SourceID,
		CapturedAt:     result.CapturedAt,
		SavedAt:        result.SavedAt,
		FileModifiedAt: result.FileModifiedAt,
		TimeSource:     result.TimeSource,
		LevelName:      result.LevelName,
		SessionID:      result.SessionID,
		FileName:       result.FileName,
		Character:      result.Character,
		Status:         status,
		Coverage:       coverage,
		Empty:          result.Empty,
		SlotCount:      result.SlotCount,
		Equipment:      equipment,
		Inventory:      inventory,
		ActiveItem:     result.ActiveItem,
		Warnings:       warnings,
		LimitsReached:  limits,
		Partial:        result.Partial || status != playerinventory.StatusComplete,
		Candidates:     result.Candidates,
		Source:         source,
	}
	if out.LevelName == "" {
		out.LevelName = worldUUID
	}
	return out
}
