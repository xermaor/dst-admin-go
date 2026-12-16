package playerops

import (
	"context"
	"strings"

	apperrors "dst-admin-go/internal/platform/errors"
)

type moderationSpec struct {
	list string
	add  bool
	kick bool
}

func moderationSpecFor(action string) (moderationSpec, bool) {
	switch action {
	case "admin_add":
		return moderationSpec{list: "admins", add: true}, true
	case "admin_remove":
		return moderationSpec{list: "admins", add: false}, true
	case "whitelist_add":
		return moderationSpec{list: "whitelist", add: true}, true
	case "whitelist_remove":
		return moderationSpec{list: "whitelist", add: false}, true
	case "ban":
		return moderationSpec{list: "blacklist", add: true, kick: true}, true
	case "unban":
		return moderationSpec{list: "blacklist", add: false}, true
	}
	return moderationSpec{}, false
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func removeString(items []string, target string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item != target {
			out = append(out, item)
		}
	}
	return out
}

func copyStrings(items []string) []string {
	if items == nil {
		return []string{}
	}
	return append([]string{}, items...)
}

func (s *Service) handleModeration(ctx context.Context, meta ActionMeta, req OperationRequest, kuID, actor, requestID string) targetOutcome {
	out := targetOutcome{Result: OperationResult{OK: false}}
	spec, ok := moderationSpecFor(meta.ID)
	if !ok {
		out.Result.Status = StatusFailed
		out.Result.ErrorCode = apperrors.ERR_INVALID_ACTION
		out.Result.Message = "未知的管理动作"
		return out
	}
	if s.room == nil {
		out.Result.Status = StatusFailed
		out.Result.ErrorCode = apperrors.ERR_ACCESS_LIST_WRITE
		out.Result.Message = "名单服务未初始化"
		return out
	}

	var beforeItems, afterItems []string
	changed := false
	listStatus := "failed"
	var writeErr error
	for attempt := 0; attempt < 3; attempt++ {
		dto, etag, err := s.room.GetAccessList(ctx, spec.list)
		if err != nil {
			writeErr = err
			break
		}
		beforeItems = copyStrings(dto.Items)
		present := containsString(dto.Items, kuID)
		if spec.add == present {
			afterItems = beforeItems
			changed = false
			listStatus = "unchanged"
			writeErr = nil
			break
		}
		newItems := copyStrings(dto.Items)
		if spec.add {
			newItems = append(newItems, kuID)
		} else {
			newItems = removeString(newItems, kuID)
		}
		updated, _, err := s.room.UpdateAccessList(ctx, spec.list, etag, newItems, actor, requestID)
		if err != nil {
			if appErr, ok := apperrors.As(err); ok && appErr.ErrorCode == apperrors.ERR_VERSION_CONFLICT && attempt < 2 {
				continue
			}
			writeErr = err
			break
		}
		afterItems = copyStrings(updated.Items)
		changed = true
		listStatus = "updated"
		writeErr = nil
		break
	}

	beforePresent := containsString(beforeItems, kuID)
	afterPresent := beforePresent
	if listStatus == "updated" || listStatus == "unchanged" {
		afterPresent = containsString(afterItems, kuID)
	}
	out.Before = map[string]any{"list": spec.list, "items": beforeItems, "present": beforePresent}
	if listStatus == "updated" || listStatus == "unchanged" {
		out.After = map[string]any{"list": spec.list, "items": afterItems, "present": afterPresent}
	}

	if writeErr != nil {
		out.Result.Status = StatusFailed
		out.Result.ErrorCode = apperrors.ERR_ACCESS_LIST_WRITE
		out.Result.Message = "更新名单失败: " + writeErr.Error()
		out.Result.ListStatus = "failed"
		return out
	}

	out.Result.Status = StatusConfirmed
	out.Result.OK = true
	out.Result.ListStatus = listStatus
	out.Result.Message = moderationMessage(meta.ID, changed)

	if spec.kick {
		kickStatus := s.kickForBan(ctx, kuID, actor, requestID, &out)
		out.Result.KickStatus = kickStatus
		switch kickStatus {
		case "skipped":
			out.Result.Message += "（玩家不在线，未踢出）"
		case "submitted":
			out.Result.Message += "（已发送踢出命令，待核实）"
		case "failed":
			out.Result.Message += "（踢出命令发送失败，封禁已生效，请核实）"
		}
	}
	return out
}

func moderationMessage(action string, changed bool) string {
	switch action {
	case "admin_add":
		if changed {
			return "已添加管理员（下次连接/重载生效）"
		}
		return "目标已是管理员，名单未变化"
	case "admin_remove":
		if changed {
			return "已移除管理员（下次连接/重载生效）"
		}
		return "目标不在管理员名单中"
	case "whitelist_add":
		if changed {
			return "已加入白名单（下次连接/重载生效）"
		}
		return "目标已在白名单中"
	case "whitelist_remove":
		if changed {
			return "已移出白名单（下次连接/重载生效）"
		}
		return "目标不在白名单中"
	case "ban":
		if changed {
			return "已写入黑名单"
		}
		return "目标已在黑名单中"
	case "unban":
		if changed {
			return "已解除封禁"
		}
		return "目标不在黑名单中"
	}
	return "操作已完成"
}

// kickForBan attempts to kick an online banned player. Any failure is reported
// through kickStatus and never rolls back the blacklist write.
func (s *Service) kickForBan(ctx context.Context, kuID, actor, requestID string, out *targetOutcome) string {
	if s.state == nil {
		return "skipped"
	}
	detail, err := s.state.GetPlayer(ctx, kuID, "")
	if err != nil || !detail.Online || detail.Snapshot == nil {
		return "skipped"
	}
	out.Name = detail.Identity.Name
	out.SteamID = detail.Identity.SteamID
	if out.Name == "" {
		out.Name = detail.Snapshot.Name
	}
	if out.SteamID == "" {
		out.SteamID = detail.Snapshot.SteamID
	}
	world := strings.TrimSpace(detail.Snapshot.WorldUUID)
	if world == "" {
		return "skipped"
	}
	if s.runtime == nil {
		return "failed"
	}
	cmd, err := BuildCommand("kick", kuID, nil, requestID)
	if err != nil {
		return "failed"
	}
	if _, err := s.runtime.Console(ctx, world, cmd, actor, requestID); err != nil {
		return "failed"
	}
	return "submitted"
}
