package playerops

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
)

const (
	maxTargets      = 100
	maxReasonRunes  = 200
	maxItemsPerGive = 10
)

func invalidParams(message string, details map[string]any) *apperrors.AppError {
	err := apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, message)
	if len(details) > 0 {
		apperrors.WithDetails(err, details)
	}
	return err
}

func confirmRequired(message string, details map[string]any) *apperrors.AppError {
	err := apperrors.Unprocessable(apperrors.ERR_CONFIRM_REQUIRED, message)
	if len(details) > 0 {
		apperrors.WithDetails(err, details)
	}
	return err
}

func hasControlChars(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func numberValue(raw any) (float64, bool) {
	switch n := raw.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		v, err := n.Float64()
		if err != nil {
			return 0, false
		}
		return v, true
	}
	return 0, false
}

func parseItemsParam(raw any) ([]GiveItem, error) {
	var out []GiveItem
	switch items := raw.(type) {
	case []GiveItem:
		out = append(out, items...)
	case []map[string]any:
		for _, item := range items {
			g, err := parseGiveItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
	case []any:
		for _, entry := range items {
			item, ok := entry.(map[string]any)
			if !ok {
				return nil, errors.New("每项必须是 {prefab, amount} 对象")
			}
			g, err := parseGiveItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
	default:
		return nil, errors.New("items 必须是数组")
	}
	if len(out) == 0 {
		return nil, errors.New("items 至少包含 1 项")
	}
	if len(out) > maxItemsPerGive {
		return nil, errors.New("items 最多包含 10 项")
	}
	return out, nil
}

func enumContains(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

// ValidateRequest validates an operation request against the server action
// catalog and returns the metadata plus normalized parameters (defaults
// applied, numbers converted to float64, give_items expanded to []GiveItem).
func ValidateRequest(req OperationRequest) (ActionMeta, map[string]any, error) {
	meta, ok := Lookup(req.Action)
	if !ok {
		err := apperrors.Unprocessable(apperrors.ERR_INVALID_ACTION, "未知的玩家动作: "+req.Action)
		return ActionMeta{}, nil, err
	}
	if !meta.Enabled {
		err := apperrors.Unprocessable(apperrors.ERR_INVALID_ACTION, "动作尚未开放: "+req.Action)
		apperrors.WithDetails(err, map[string]any{"action": meta.ID, "verificationNote": meta.VerificationNote})
		return ActionMeta{}, nil, err
	}

	// Targets.
	if len(req.PlayerIDs) == 0 {
		return ActionMeta{}, nil, invalidParams("至少需要一个玩家目标", map[string]any{"field": "playerIds"})
	}
	if len(req.PlayerIDs) > maxTargets {
		return ActionMeta{}, nil, invalidParams("一次最多操作 100 个玩家", map[string]any{"field": "playerIds", "max": maxTargets})
	}
	seen := make(map[string]struct{}, len(req.PlayerIDs))
	for i, kuID := range req.PlayerIDs {
		if !validate.KuID(kuID) {
			return ActionMeta{}, nil, invalidParams("无效的玩家 KuId: "+kuID, map[string]any{"field": "playerIds", "index": i})
		}
		key := strings.ToUpper(kuID)
		if _, dup := seen[key]; dup {
			return ActionMeta{}, nil, invalidParams("玩家列表不能包含重复目标", map[string]any{"field": "playerIds", "kuId": kuID})
		}
		seen[key] = struct{}{}
	}
	if len(req.PlayerIDs) > 1 && !meta.Batchable {
		return ActionMeta{}, nil, invalidParams("该动作不支持批量操作", map[string]any{"field": "playerIds", "action": meta.ID})
	}

	// World.
	world := strings.TrimSpace(req.WorldUUID)
	if meta.OnlineOnly && world == "" {
		return ActionMeta{}, nil, invalidParams("该动作需要指定世界 worldUuid", map[string]any{"field": "worldUuid"})
	}
	if world != "" && !validate.SafeName(world) {
		return ActionMeta{}, nil, invalidParams("无效的世界标识", map[string]any{"field": "worldUuid"})
	}

	// Reason (validated even when optional).
	if req.Reason != "" {
		if hasControlChars(req.Reason) {
			return ActionMeta{}, nil, invalidParams("原因不能包含控制字符", map[string]any{"field": "reason"})
		}
		if utf8.RuneCountInString(req.Reason) > maxReasonRunes {
			return ActionMeta{}, nil, invalidParams("原因长度不能超过 200 个字符", map[string]any{"field": "reason"})
		}
	}
	if meta.RequiresReason && strings.TrimSpace(req.Reason) == "" {
		return ActionMeta{}, nil, confirmRequired("该动作必须填写原因", map[string]any{"field": "reason", "action": meta.ID})
	}

	// Confirmation.
	if meta.RequiresConfirm && !req.Confirm {
		return ActionMeta{}, nil, confirmRequired("该动作需要确认", map[string]any{"field": "confirm", "action": meta.ID})
	}
	if meta.RequiresConfirmText && req.ConfirmText != meta.ConfirmText {
		return ActionMeta{}, nil, confirmRequired("确认词不匹配", map[string]any{"field": "confirmText", "expected": meta.ConfirmText})
	}

	// Parameters.
	allowed := make(map[string]ParamMeta, len(meta.Params))
	for _, p := range meta.Params {
		allowed[p.Name] = p
	}
	for key := range req.Params {
		if _, ok := allowed[key]; !ok {
			return ActionMeta{}, nil, invalidParams("未知的动作参数: "+key, map[string]any{"param": key})
		}
	}
	normalized := make(map[string]any, len(meta.Params))
	for _, p := range meta.Params {
		raw, exists := req.Params[p.Name]
		if !exists || raw == nil {
			if p.Default != nil {
				raw = p.Default
				exists = true
			}
		}
		if !exists {
			if p.Required {
				return ActionMeta{}, nil, invalidParams("缺少必填参数: "+p.Name, map[string]any{"param": p.Name, "reason": "required"})
			}
			continue
		}
		switch p.Type {
		case "number":
			v, ok := numberValue(raw)
			if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
				return ActionMeta{}, nil, invalidParams("参数必须是数字: "+p.Name, map[string]any{"param": p.Name, "type": "number"})
			}
			if p.Min != nil && v < *p.Min {
				return ActionMeta{}, nil, invalidParams("参数小于最小值: "+p.Name, map[string]any{"param": p.Name, "min": *p.Min})
			}
			if p.Max != nil && v > *p.Max {
				return ActionMeta{}, nil, invalidParams("参数大于最大值: "+p.Name, map[string]any{"param": p.Name, "max": *p.Max})
			}
			if ((meta.ID == "give_item" && p.Name == "amount") || (meta.ID == "give_character_supplies" && p.Name == "count")) && math.Trunc(v) != v {
				return ActionMeta{}, nil, invalidParams("参数必须是整数: "+p.Name, map[string]any{"param": p.Name, "type": "integer"})
			}
			normalized[p.Name] = v
		case "bool":
			v, ok := raw.(bool)
			if !ok {
				return ActionMeta{}, nil, invalidParams("参数必须是布尔值: "+p.Name, map[string]any{"param": p.Name, "type": "bool"})
			}
			normalized[p.Name] = v
		case "string":
			v, ok := raw.(string)
			if !ok {
				return ActionMeta{}, nil, invalidParams("参数必须是字符串: "+p.Name, map[string]any{"param": p.Name, "type": "string"})
			}
			if hasControlChars(v) {
				return ActionMeta{}, nil, invalidParams("参数不能包含控制字符: "+p.Name, map[string]any{"param": p.Name})
			}
			if len(p.Enum) > 0 && !enumContains(p.Enum, v) {
				return ActionMeta{}, nil, invalidParams("参数不在允许的枚举中: "+p.Name, map[string]any{"param": p.Name})
			}
			if p.Pattern != "" {
				re, err := regexp.Compile(p.Pattern)
				if err != nil || !re.MatchString(v) {
					return ActionMeta{}, nil, invalidParams("参数格式不合法: "+p.Name, map[string]any{"param": p.Name, "pattern": p.Pattern})
				}
			}
			if meta.ID == "teleport_to_player" && p.Name == "targetKuId" && !validate.KuID(v) {
				return ActionMeta{}, nil, invalidParams("无效的目标玩家 KuId", map[string]any{"param": p.Name})
			}
			if meta.ID == "goto_poi" && p.Name == "poi" && !isAllowedPoi(v) {
				return ActionMeta{}, nil, invalidParams("不允许的传送地点", map[string]any{"param": p.Name})
			}
			normalized[p.Name] = v
		case "array":
			if meta.ID != "give_items" || p.Name != "items" {
				return ActionMeta{}, nil, invalidParams("不支持的数组参数: "+p.Name, map[string]any{"param": p.Name})
			}
			items, err := parseItemsParam(raw)
			if err != nil {
				return ActionMeta{}, nil, invalidParams("items 参数不合法: "+err.Error(), map[string]any{"param": p.Name})
			}
			normalized[p.Name] = items
		default:
			return ActionMeta{}, nil, invalidParams("不支持的参数类型: "+p.Type, map[string]any{"param": p.Name})
		}
	}

	if meta.ID == "give_character_supplies" {
		character, _ := normalized["character"].(string)
		prefab, _ := normalized["prefab"].(string)
		if !isCharacterSupplyAllowed(character, prefab) {
			return ActionMeta{}, nil, invalidParams("该用品不属于所选角色", map[string]any{"param": "prefab", "character": character})
		}
	}

	// teleport_to_player target must not be one of the targets themselves.
	if meta.ID == "teleport_to_player" {
		if target, ok := normalized["targetKuId"].(string); ok {
			for _, id := range req.PlayerIDs {
				if strings.EqualFold(id, target) {
					return ActionMeta{}, nil, invalidParams("不能将玩家传送到其自身位置", map[string]any{"param": "targetKuId", "reason": "self"})
				}
			}
		}
	}

	return meta, normalized, nil
}
