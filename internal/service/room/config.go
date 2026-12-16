package room

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/gameConfig"
)

var validGameModes = map[string]struct{}{
	"endless":    {},
	"survival":   {},
	"wilderness": {},
}

func (s *Service) readRawConfig(clusterName string) ([]byte, bool, error) {
	if s.resolver == nil {
		return nil, false, apperrors.Internal("路径解析服务未初始化", nil)
	}
	data, err := os.ReadFile(s.resolver.ClusterIniPath(clusterName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, apperrors.Internal("读取 cluster.ini 失败", err)
	}
	return data, true, nil
}

func (s *Service) configDTO(ini gameConfig.ClusterIni, token string, etag string) ConfigDTO {
	token = strings.TrimSpace(token)
	tokenSet := token != ""
	masked := ""
	if tokenSet {
		masked = maskedToken
	}
	return ConfigDTO{
		ClusterName:        ini.ClusterName,
		ClusterDescription: ini.ClusterDescription,
		ClusterIntention:   ini.ClusterIntention,
		ClusterPassword:    ini.ClusterPassword,
		ClusterLanguage:    ini.ClusterLanguage,
		MaxPlayers:         ini.MaxPlayers,
		GameMode:           ini.GameMode,
		Pvp:                ini.Pvp,
		PauseWhenNoPlayers: ini.PauseWhenNobody,
		VoteEnabled:        ini.VoteEnabled,
		VoteKickEnabled:    ini.VoteKickEnabled,
		LanOnlyCluster:     ini.LanOnlyCluster,
		OfflineCluster:     ini.OfflineCluster,
		WhitelistSlots:     ini.WhitelistSlots,
		TickRate:           ini.TickRate,
		ConsoleEnabled:     ini.ConsoleEnabled,
		MaxSnapshots:       ini.MaxSnapshots,
		ShardEnabled:       ini.ShardEnabled,
		BindIp:             ini.BindIp,
		MasterIp:           ini.MasterIp,
		MasterPort:         ini.MasterPort,
		ClusterKey:         ini.ClusterKey,
		SteamGroupId:       ini.SteamGroupId,
		SteamGroupOnly:     ini.SteamGroupOnly,
		SteamGroupAdmins:   ini.SteamGroupAdmins,
		ClusterToken:       masked,
		TokenSet:           tokenSet,
		ETag:               etag,
	}
}

// GetConfig reads cluster.ini and the cluster token. The token is masked
// unless revealToken is true. The returned ETag is the SHA-256 of the raw
// cluster.ini bytes (empty bytes when the file is missing).
func (s *Service) GetConfig(ctx context.Context, revealToken bool) (ConfigDTO, string, error) {
	if s.gameCfg == nil || s.resolver == nil {
		return ConfigDTO{}, "", apperrors.Internal("房间配置服务未初始化", nil)
	}
	clusterName := dstConfig.ClusterFor(ctx, s.cluster)
	ini, err := s.gameCfg.GetClusterIni(clusterName)
	if err != nil {
		return ConfigDTO{}, "", apperrors.Internal("读取 cluster.ini 失败", err)
	}
	raw, _, err := s.readRawConfig(clusterName)
	if err != nil {
		return ConfigDTO{}, "", err
	}
	etag := hashBytes(raw)

	token, err := s.gameCfg.GetClusterToken(clusterName)
	if err != nil {
		return ConfigDTO{}, "", apperrors.Internal("读取 cluster token 失败", err)
	}
	token = strings.TrimSpace(token)

	dto := s.configDTO(ini, token, etag)
	if revealToken && token != "" {
		dto.ClusterToken = token
	}
	return dto, etag, nil
}

func hasControlChars(v string) bool {
	for _, r := range v {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateConfigUpdate(u ConfigUpdate) map[string]string {
	details := map[string]string{}

	if u.ClusterName != nil {
		name := strings.TrimSpace(*u.ClusterName)
		n := utf8.RuneCountInString(name)
		if n < 1 || n > 64 {
			details["clusterName"] = "房间名称长度需在 1-64 个字符之间"
		} else if hasControlChars(name) {
			details["clusterName"] = "房间名称不能包含控制字符"
		}
	}
	if u.ClusterPassword != nil {
		if utf8.RuneCountInString(*u.ClusterPassword) > 64 {
			details["clusterPassword"] = "密码长度不能超过 64 个字符"
		} else if hasControlChars(*u.ClusterPassword) {
			details["clusterPassword"] = "密码不能包含控制字符"
		}
	}
	if u.MaxPlayers != nil && (*u.MaxPlayers < 1 || *u.MaxPlayers > 64) {
		details["maxPlayers"] = "最大玩家数需在 1-64 之间"
	}
	if u.GameMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*u.GameMode))
		if _, ok := validGameModes[mode]; !ok {
			details["gameMode"] = "游戏模式必须是 endless、survival 或 wilderness"
		}
	}
	if u.MasterPort != nil && (*u.MasterPort < 1 || *u.MasterPort > 65535) {
		details["masterPort"] = "端口需在 1-65535 之间"
	}
	checkString := func(name string, v *string) {
		if v == nil {
			return
		}
		if hasControlChars(*v) {
			details[name] = "不能包含控制字符"
		}
	}
	checkString("clusterDescription", u.ClusterDescription)
	checkString("clusterIntention", u.ClusterIntention)
	checkString("clusterLanguage", u.ClusterLanguage)
	checkString("bindIp", u.BindIp)
	checkString("masterIp", u.MasterIp)
	checkString("clusterKey", u.ClusterKey)
	checkString("steamGroupId", u.SteamGroupId)

	token := strings.TrimSpace(u.ClusterToken)
	if u.ClearToken && token != "" {
		details["clusterToken"] = "不能同时替换和清除 clusterToken"
	}
	if token != "" {
		if len(token) > 512 {
			details["clusterToken"] = "clusterToken 过长"
		} else if hasControlChars(token) {
			details["clusterToken"] = "clusterToken 不能包含控制字符"
		}
	}
	return details
}

func configDiff(before, after gameConfig.ClusterIni, tokenAction string) []string {
	diff := make([]string, 0)
	add := func(name string, changed bool) {
		if changed {
			diff = append(diff, name)
		}
	}
	add("clusterName", before.ClusterName != after.ClusterName)
	add("clusterDescription", before.ClusterDescription != after.ClusterDescription)
	add("clusterPassword", before.ClusterPassword != after.ClusterPassword)
	add("clusterIntention", before.ClusterIntention != after.ClusterIntention)
	add("clusterLanguage", before.ClusterLanguage != after.ClusterLanguage)
	add("maxPlayers", before.MaxPlayers != after.MaxPlayers)
	add("gameMode", before.GameMode != after.GameMode)
	add("pvp", before.Pvp != after.Pvp)
	add("pauseWhenNoPlayers", before.PauseWhenNobody != after.PauseWhenNobody)
	add("voteEnabled", before.VoteEnabled != after.VoteEnabled)
	add("voteKickEnabled", before.VoteKickEnabled != after.VoteKickEnabled)
	add("lanOnlyCluster", before.LanOnlyCluster != after.LanOnlyCluster)
	add("offlineCluster", before.OfflineCluster != after.OfflineCluster)
	add("whitelistSlots", before.WhitelistSlots != after.WhitelistSlots)
	add("tickRate", before.TickRate != after.TickRate)
	add("consoleEnabled", before.ConsoleEnabled != after.ConsoleEnabled)
	add("maxSnapshots", before.MaxSnapshots != after.MaxSnapshots)
	add("shardEnabled", before.ShardEnabled != after.ShardEnabled)
	add("bindIp", before.BindIp != after.BindIp)
	add("masterIp", before.MasterIp != after.MasterIp)
	add("masterPort", before.MasterPort != after.MasterPort)
	add("clusterKey", before.ClusterKey != after.ClusterKey)
	add("steamGroupId", before.SteamGroupId != after.SteamGroupId)
	add("steamGroupOnly", before.SteamGroupOnly != after.SteamGroupOnly)
	add("steamGroupAdmins", before.SteamGroupAdmins != after.SteamGroupAdmins)
	if tokenAction != "" && tokenAction != "unchanged" {
		diff = append(diff, "clusterToken")
	}
	return diff
}

// UpdateConfig applies a partial update to cluster.ini after optimistic
// concurrency checks, backs up the previous file and audits the change.
func (s *Service) UpdateConfig(ctx context.Context, expectedETag string, update ConfigUpdate, actor, requestID string) (ConfigDTO, string, []string, error) {
	if s.gameCfg == nil || s.resolver == nil {
		return ConfigDTO{}, "", nil, apperrors.Internal("房间配置服务未初始化", nil)
	}
	expected := normalizeETag(expectedETag)
	if expected == "" {
		return ConfigDTO{}, "", nil, apperrors.New(428, apperrors.ERR_PRECONDITION_REQUIRED, "缺少 If-Match 条件")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	clusterName := dstConfig.ClusterFor(ctx, s.cluster)

	raw, existed, err := s.readRawConfig(clusterName)
	if err != nil {
		return ConfigDTO{}, "", nil, err
	}
	currentETag := hashBytes(raw)
	if expected != currentETag {
		err := apperrors.PreconditionFailed(apperrors.ERR_VERSION_CONFLICT, "配置已被修改，请刷新后重试")
		apperrors.WithDetails(err, map[string]any{"currentEtag": currentETag})
		return ConfigDTO{}, "", nil, err
	}

	details := validateConfigUpdate(update)
	if len(details) > 0 {
		err := apperrors.New(422, apperrors.ERR_INVALID_PARAMS, "配置参数校验失败")
		apperrors.WithDetails(err, details)
		return ConfigDTO{}, "", nil, err
	}

	currentIni, err := s.gameCfg.GetClusterIni(clusterName)
	if err != nil {
		return ConfigDTO{}, "", nil, apperrors.Internal("读取 cluster.ini 失败", err)
	}

	nextIni := currentIni
	applyConfigUpdate(&nextIni, update)

	tokenAction := "unchanged"
	tokenValue := ""
	if update.ClearToken {
		tokenAction = "cleared"
	} else if strings.TrimSpace(update.ClusterToken) != "" {
		tokenAction = "updated"
		tokenValue = strings.TrimSpace(update.ClusterToken)
	}

	diff := configDiff(currentIni, nextIni, tokenAction)

	if existed {
		if err := s.backupFile(s.resolver.ClusterIniPath(clusterName), "cluster.ini"); err != nil {
			return ConfigDTO{}, "", nil, apperrors.Internal("备份 cluster.ini 失败", err)
		}
	}

	if err := s.gameCfg.SaveClusterIni(clusterName, &nextIni); err != nil {
		return ConfigDTO{}, "", nil, apperrors.Internal("保存 cluster.ini 失败", err)
	}
	if tokenAction == "cleared" {
		if err := s.gameCfg.SaveClusterToken(clusterName, ""); err != nil {
			return ConfigDTO{}, "", nil, apperrors.Internal("清除 cluster token 失败", err)
		}
	} else if tokenAction == "updated" {
		if err := s.gameCfg.SaveClusterToken(clusterName, tokenValue); err != nil {
			return ConfigDTO{}, "", nil, apperrors.Internal("保存 cluster token 失败", err)
		}
	}

	auditDetail, _ := json.Marshal(map[string]any{
		"diff":  diff,
		"token": tokenAction,
	})
	s.recordAudit(ctx, clusterName, actor, "room.config.update", "cluster.ini", string(auditDetail), requestID)

	dto, etag, err := s.GetConfig(ctx, false)
	if err != nil {
		return ConfigDTO{}, "", nil, err
	}
	return dto, etag, diff, nil
}
