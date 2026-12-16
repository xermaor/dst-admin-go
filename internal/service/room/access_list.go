package room

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/service/dstConfig"
)

const (
	listAdmins    = "admins"
	listWhitelist = "whitelist"
	listBlacklist = "blacklist"
)

type accessListSpec struct {
	get func(clusterName string) ([]string, error)
	put func(clusterName string, items []string) error
}

func (s *Service) accessListSpec(list string) (accessListSpec, string, bool) {
	if s.gameCfg == nil {
		return accessListSpec{}, "", false
	}
	switch list {
	case listAdmins:
		return accessListSpec{get: s.gameCfg.GetAdminList, put: s.gameCfg.SaveAdminList}, "adminlist.txt", true
	case listWhitelist:
		return accessListSpec{get: s.gameCfg.GetWhithList, put: s.gameCfg.SaveWhithList}, "whitelist.txt", true
	case listBlacklist:
		return accessListSpec{get: s.gameCfg.GetBlackList, put: s.gameCfg.SaveBlackList}, "blocklist.txt", true
	}
	return accessListSpec{}, "", false
}

func (s *Service) listFilePath(list, clusterName string) string {
	if s.resolver == nil {
		return ""
	}
	switch list {
	case listAdmins:
		return s.resolver.AdminlistPath(clusterName)
	case listWhitelist:
		return s.resolver.WhitelistPath(clusterName)
	case listBlacklist:
		return s.resolver.BlacklistPath(clusterName)
	}
	return ""
}

func hashLines(items []string) string {
	return hashBytes([]byte(strings.Join(items, "\n")))
}

// normalizeList trims, drops empty entries and dedupes preserving order.
func normalizeList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", ""), "\n", ""))
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func validateListItems(items []string) ([]string, map[string]string) {
	details := map[string]string{}
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for i, raw := range items {
		key := fmt.Sprintf("items[%d]", i)
		item := strings.TrimSpace(raw)
		if item == "" {
			details[key] = "条目不能为空"
			continue
		}
		if hasControlChars(item) {
			details[key] = "条目不能包含控制字符"
			continue
		}
		if utf8.RuneCountInString(item) > 64 {
			details[key] = "条目长度不能超过 64 个字符"
			continue
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	if len(details) > 0 {
		return nil, details
	}
	return out, nil
}

func (s *Service) accessListUpdatedAt(list, clusterName string) string {
	path := s.listFilePath(list, clusterName)
	if path == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return info.ModTime().UTC().Format(time.RFC3339)
}

func invalidListError() *apperrors.AppError {
	e := apperrors.New(400, apperrors.ERR_INVALID_PARAMS, "无效的名单类型")
	apperrors.WithDetails(e, map[string]any{"allowed": []string{listAdmins, listWhitelist, listBlacklist}})
	return e
}

// GetAccessList reads one of admins/whitelist/blacklist with a normalized
// content ETag.
func (s *Service) GetAccessList(ctx context.Context, list string) (AccessListDTO, string, error) {
	if s.gameCfg == nil {
		return AccessListDTO{}, "", apperrors.Internal("房间配置服务未初始化", nil)
	}
	spec, _, ok := s.accessListSpec(list)
	if !ok {
		return AccessListDTO{}, "", invalidListError()
	}
	clusterName := dstConfig.ClusterFor(ctx, s.cluster)
	raw, err := spec.get(clusterName)
	if err != nil {
		return AccessListDTO{}, "", apperrors.Internal("读取名单失败", err)
	}
	items := normalizeList(raw)
	etag := hashLines(items)
	return AccessListDTO{
		List:      list,
		Items:     items,
		ETag:      etag,
		UpdatedAt: s.accessListUpdatedAt(list, clusterName),
	}, etag, nil
}

// UpdateAccessList atomically replaces a list after optimistic concurrency
// checks, validation, backup and audit.
func (s *Service) UpdateAccessList(ctx context.Context, list, expectedETag string, items []string, actor, requestID string) (AccessListDTO, string, error) {
	if s.gameCfg == nil {
		return AccessListDTO{}, "", apperrors.Internal("房间配置服务未初始化", nil)
	}
	spec, fileName, ok := s.accessListSpec(list)
	if !ok {
		return AccessListDTO{}, "", invalidListError()
	}
	expected := normalizeETag(expectedETag)
	if expected == "" {
		return AccessListDTO{}, "", apperrors.New(428, apperrors.ERR_PRECONDITION_REQUIRED, "缺少 If-Match 条件")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	clusterName := dstConfig.ClusterFor(ctx, s.cluster)

	currentRaw, err := spec.get(clusterName)
	if err != nil {
		return AccessListDTO{}, "", apperrors.Internal("读取名单失败", err)
	}
	current := normalizeList(currentRaw)
	currentETag := hashLines(current)
	if expected != currentETag {
		err := apperrors.PreconditionFailed(apperrors.ERR_VERSION_CONFLICT, "名单已被修改，请刷新后重试")
		apperrors.WithDetails(err, map[string]any{"currentEtag": currentETag})
		return AccessListDTO{}, "", err
	}

	cleaned, details := validateListItems(items)
	if len(details) > 0 {
		err := apperrors.New(422, apperrors.ERR_INVALID_PARAMS, "名单条目校验失败")
		apperrors.WithDetails(err, details)
		return AccessListDTO{}, "", err
	}

	path := s.listFilePath(list, clusterName)
	if path != "" {
		if err := s.backupFile(path, list+".txt"); err != nil {
			return AccessListDTO{}, "", apperrors.Internal("备份名单失败", err)
		}
	}
	if err := spec.put(clusterName, cleaned); err != nil {
		return AccessListDTO{}, "", apperrors.Internal("保存名单失败", err)
	}

	added, removed := diffLists(current, cleaned)
	auditDetail, _ := json.Marshal(map[string]any{
		"list":    list,
		"file":    fileName,
		"added":   added,
		"removed": removed,
	})
	s.recordAudit(ctx, clusterName, actor, "room.access_list.update", fileName, string(auditDetail), requestID)

	etag := hashLines(cleaned)
	return AccessListDTO{
		List:      list,
		Items:     cleaned,
		ETag:      etag,
		UpdatedAt: s.accessListUpdatedAt(list, clusterName),
	}, etag, nil
}

func diffLists(before, after []string) (added, removed []string) {
	oldSet := make(map[string]struct{}, len(before))
	for _, item := range before {
		oldSet[item] = struct{}{}
	}
	newSet := make(map[string]struct{}, len(after))
	for _, item := range after {
		newSet[item] = struct{}{}
		if _, ok := oldSet[item]; !ok {
			added = append(added, item)
		}
	}
	for _, item := range before {
		if _, ok := newSet[item]; !ok {
			removed = append(removed, item)
		}
	}
	return added, removed
}
