package playerstate

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/playerinventory"
)

//go:embed scripts/inventory.lua
var inventoryLiveScript string

const (
	inventoryPlayerSlot    = "__USER_ID__"
	inventorySchemaVersion = 1
)

func buildInventoryCommand(requestID, kuID string) string {
	script := strings.ReplaceAll(inventoryLiveScript, "\r\n", "\n")
	script = strings.ReplaceAll(script, "\n", " ")
	script = strings.ReplaceAll(script, snapshotRequestSlot, requestID)
	script = strings.ReplaceAll(script, inventoryPlayerSlot, strconv.Quote(kuID))
	return strings.TrimSpace(script)
}

type liveInventoryPayload struct {
	SchemaVersion int    `json:"schemaVersion"`
	Error         string `json:"error"`
	Message       string `json:"message"`
	playerinventory.Result
}

func parseLiveInventoryPayload(data []byte) (liveInventoryPayload, error) {
	var payload liveInventoryPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return payload, errSnapshotParse
	}
	if payload.SchemaVersion != inventorySchemaVersion {
		return payload, errSnapshotParse
	}
	if payload.Error != "" {
		return payload, errSnapshotParse
	}
	if payload.Equipment == nil {
		payload.Equipment = []playerinventory.Item{}
	}
	if payload.Inventory == nil {
		payload.Inventory = []playerinventory.Item{}
	}
	if payload.Warnings == nil {
		payload.Warnings = []string{}
	}
	if payload.LimitsReached == nil {
		payload.LimitsReached = []string{}
	}
	return payload, nil
}

func (s *Service) collectLiveInventory(ctx context.Context, cluster string, lv levelConfig.LevelInfo, kuID string) (playerinventory.Result, error) {
	if s.resolver == nil {
		return playerinventory.Result{}, apperrors.Internal("路径解析服务未初始化", nil)
	}
	if !validate.SafeName(lv.Uuid) {
		return playerinventory.Result{}, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "非法的世界 uuid")
	}
	if s.gameProc == nil {
		return playerinventory.Result{}, apperrors.Internal("游戏进程服务未初始化", nil)
	}
	logPath := s.resolver.ServerLogPath(cluster, lv.Uuid)
	offset := int64(0)
	if info, err := os.Stat(logPath); err == nil {
		offset = info.Size()
	}
	requestID, err := newRequestID()
	if err != nil {
		return playerinventory.Result{}, apperrors.Internal("生成请求标识失败", err)
	}
	if err := s.gameProc.Command(cluster, lv.Uuid, buildInventoryCommand(requestID, kuID)); err != nil {
		return playerinventory.Result{}, apperrors.Internal("发送背包读取命令失败: "+err.Error(), err)
	}
	timeout := s.commandTimeout
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}
	poll := s.pollInterval
	if poll <= 0 {
		poll = defaultPollInterval
	}
	var running func() bool
	if s.gameProc != nil {
		running = func() bool {
			ok, statusErr := s.gameProc.Status(cluster, lv.Uuid)
			if statusErr != nil {
				return true
			}
			return ok
		}
	}
	raw, err := readMarker(ctx, logPath, requestID, offset, timeout, poll, running)
	if err != nil {
		return playerinventory.Result{}, err
	}
	payload, parseErr := parseLiveInventoryPayload(raw)
	if parseErr != nil {
		if payload.Error != "" {
			switch payload.Error {
			case "PLAYER_NOT_FOUND":
				return playerinventory.Result{}, apperrors.Conflict(apperrors.ERR_PLAYER_OFFLINE, "玩家不在线")
			case "PLAYER_LOCATION_UNCERTAIN":
				return playerinventory.Result{}, apperrors.Conflict(apperrors.ERR_PLAYER_OFFLINE, "玩家所在位置暂不可用")
			default:
				message := "在线背包读取失败: " + payload.Error
				if payload.Message != "" {
					message += " (" + payload.Message + ")"
				}
				return playerinventory.Result{}, apperrors.New(502, errSnapshotParseCode, message)
			}
		}
		return playerinventory.Result{}, apperrors.New(502, errSnapshotParseCode, "在线背包数据解析失败")
	}
	result := payload.Result
	result.PlayerID = kuID
	result.LevelName = lv.Uuid
	result.Source = "live"
	result.Coverage = playerinventory.CoverageStandardComponents
	if result.Status == "" {
		result.Status = playerinventory.StatusComplete
	}
	result.Partial = result.Status != playerinventory.StatusComplete
	result.CapturedAt = time.Now().UTC()
	result.TimeSource = "captured"
	result.Equipment = nonNilItems(result.Equipment)
	result.Inventory = nonNilItems(result.Inventory)
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	if result.LimitsReached == nil {
		result.LimitsReached = []string{}
	}
	result.Empty = !result.Partial && len(result.Equipment) == 0 && len(result.Inventory) == 0 && result.ActiveItem == nil
	return result, nil
}

func nonNilItems(items []playerinventory.Item) []playerinventory.Item {
	if items == nil {
		return []playerinventory.Item{}
	}
	return items
}
