package playerstate

import (
	"context"
	"sort"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/dstConfig"

	"gorm.io/gorm"
)

func cleanText(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || v == "-" {
		return ""
	}
	return v
}

func identityKey(kuID, steamID, name string) string {
	if ku := cleanText(kuID); ku != "" {
		return "ku:" + strings.ToUpper(ku)
	}
	if steam := cleanText(steamID); steam != "" {
		return "steam:" + steam
	}
	if n := cleanText(name); n != "" {
		return "name:" + n
	}
	return ""
}

func ensureIdentity(identities map[string]*Identity, kuID, steamID, name string) *Identity {
	key := identityKey(kuID, steamID, name)
	if key == "" {
		return nil
	}
	id := identities[key]
	if id == nil {
		id = &Identity{Roles: []string{}}
		identities[key] = id
	}
	if v := cleanText(kuID); v != "" {
		id.KuID = v
	}
	if v := cleanText(steamID); v != "" {
		id.SteamID = v
	}
	if v := cleanText(name); v != "" {
		id.Name = v
	}
	return id
}

func bumpLastOnline(id *Identity, t time.Time) {
	if id == nil || t.IsZero() {
		return
	}
	if id.LastOnlineAt == nil || t.After(*id.LastOnlineAt) {
		tt := t
		id.LastOnlineAt = &tt
	}
}

func unionRoles(existing, extra []string) []string {
	out := make([]string, 0, len(existing)+len(extra))
	seen := make(map[string]bool, len(existing)+len(extra))
	for _, r := range existing {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	for _, r := range extra {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

func hasRole(roles []string, target string) bool {
	for _, r := range roles {
		if strings.EqualFold(strings.TrimSpace(r), target) {
			return true
		}
	}
	return false
}

func (s *Service) scopedModel(cluster string, m any) *gorm.DB {
	q := s.db.Model(m)
	return q.Where("(cluster_name = ? OR cluster_name = '' OR cluster_name IS NULL)", cluster)
}

// loadIdentities aggregates known-player identities from persisted records and
// applies access-list roles. Identities are keyed by KuId when known, otherwise
// SteamId or name, and are never merged across different KuIds.
func (s *Service) loadIdentities(cluster string) (map[string]*Identity, error) {
	if s.db == nil {
		return nil, apperrors.Internal("数据库未初始化", nil)
	}
	identities := make(map[string]*Identity)

	var connects []model.Connect
	if err := s.scopedModel(cluster, &model.Connect{}).Order("created_at ASC").Find(&connects).Error; err != nil {
		return nil, apperrors.Internal("读取玩家连接记录失败", err)
	}
	for _, c := range connects {
		id := ensureIdentity(identities, c.KuId, c.SteamId, c.Name)
		if id == nil {
			continue
		}
		if v := cleanText(c.Ip); v != "" {
			id.IP = v
		}
		bumpLastOnline(id, parseEventTime(c.Time, c.CreatedAt))
	}

	var spawns []model.Spawn
	if err := s.scopedModel(cluster, &model.Spawn{}).Order("created_at ASC").Find(&spawns).Error; err != nil {
		return nil, apperrors.Internal("读取玩家角色记录失败", err)
	}
	for _, sp := range spawns {
		id := ensureIdentity(identities, "", "", sp.Name)
		if id == nil {
			continue
		}
		if v := cleanText(sp.Role); v != "" {
			id.Prefab = v
		}
		bumpLastOnline(id, parseEventTime(sp.Time, sp.CreatedAt))
	}

	var logs []model.PlayerLog
	if err := s.scopedModel(cluster, &model.PlayerLog{}).Order("created_at ASC").Find(&logs).Error; err != nil {
		return nil, apperrors.Internal("读取玩家日志失败", err)
	}
	for _, l := range logs {
		id := ensureIdentity(identities, l.KuId, l.SteamId, l.Name)
		if id == nil {
			continue
		}
		if v := cleanText(l.Role); v != "" {
			id.Prefab = v
		}
		if v := cleanText(l.Ip); v != "" {
			id.IP = v
		}
		bumpLastOnline(id, parseEventTime(l.Time, l.CreatedAt))
	}

	var ops []model.PlayerOperation
	if err := s.scopedModel(cluster, &model.PlayerOperation{}).Order("created_at ASC").Find(&ops).Error; err != nil {
		return nil, apperrors.Internal("读取玩家操作记录失败", err)
	}
	for _, op := range ops {
		id := ensureIdentity(identities, op.KuID, op.SteamID, op.Name)
		if id == nil {
			continue
		}
		if v := cleanText(op.WorldUUID); v != "" {
			id.LastWorld = v
		}
		bumpLastOnline(id, op.CreatedAt)
	}

	access := s.loadAccessRoles(cluster)
	for _, id := range identities {
		id.Roles = unionRoles(id.Roles, access.rolesFor(id.KuID, id.SteamID))
	}
	return identities, nil
}

func (s *Service) collectOnlineSnapshots(ctx context.Context, world string) []WorldSnapshot {
	result, err := s.Online(ctx, world)
	if err != nil {
		return nil
	}
	return result.Worlds
}

func (s *Service) mergeOnlineSnapshots(cluster string, identities map[string]*Identity, snaps []WorldSnapshot) {
	access := s.loadAccessRoles(cluster)
	for _, ws := range snaps {
		for _, p := range ws.Players {
			id := ensureIdentity(identities, p.KuID, p.SteamID, p.Name)
			if id == nil {
				continue
			}
			id.Online = true
			worldUUID := cleanText(p.WorldUUID)
			if worldUUID == "" {
				worldUUID = cleanText(ws.WorldUUID)
			}
			if worldUUID != "" {
				id.WorldUUID = worldUUID
			}
			if v := cleanText(p.SteamID); v != "" {
				id.SteamID = v
			}
			if v := cleanText(p.Name); v != "" {
				id.Name = v
			}
			if v := cleanText(p.Prefab); v != "" {
				id.Prefab = v
			}
			roles := append([]string{}, p.Roles...)
			roles = append(roles, access.rolesFor(id.KuID, id.SteamID)...)
			id.Roles = unionRoles(id.Roles, roles)
		}
	}
}

// ListPlayers returns known players with optional filters and pagination.
func (s *Service) ListPlayers(ctx context.Context, filter PlayerFilter) ([]Identity, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	ctx = dstConfig.WithCluster(ctx, cluster)
	identities, err := s.loadIdentities(cluster)
	if err != nil {
		return nil, 0, err
	}
	status := strings.ToLower(strings.TrimSpace(filter.Status))
	switch status {
	case "", "online", "offline", "banned", "whitelisted", "admin":
	default:
		return nil, 0, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "无效的玩家状态过滤")
	}
	worldFilter := strings.TrimSpace(filter.World)
	worldAll := worldFilter == "" || strings.EqualFold(worldFilter, "all")
	canonicalWorld := ""
	if !worldAll {
		if lv, err := s.resolveWorld(cluster, worldFilter); err == nil {
			canonicalWorld = lv.Uuid
		} else {
			canonicalWorld = worldFilter
		}
	}

	// Always merge live snapshots across running worlds before filtering and
	// sorting so default/all/admin lists include current online players, roles,
	// worlds and offline classification. SnapshotWorld reads through the cache.
	snaps := s.collectOnlineSnapshots(ctx, "all")
	s.mergeOnlineSnapshots(cluster, identities, snaps)

	query := strings.ToLower(strings.TrimSpace(filter.Query))
	roleFilter := strings.ToLower(strings.TrimSpace(filter.Role))

	filtered := make([]Identity, 0, len(identities))
	for _, id := range identities {
		if query != "" {
			matched := strings.Contains(strings.ToLower(id.Name), query) ||
				strings.Contains(strings.ToLower(id.KuID), query) ||
				strings.Contains(strings.ToLower(id.SteamID), query)
			if !matched {
				continue
			}
		}
		switch status {
		case "online":
			if !id.Online {
				continue
			}
		case "offline":
			if id.Online {
				continue
			}
		case "banned", "whitelisted", "admin":
			if !hasRole(id.Roles, status) {
				continue
			}
		}
		if roleFilter != "" {
			if !strings.EqualFold(id.Prefab, roleFilter) && !hasRole(id.Roles, roleFilter) {
				continue
			}
		}
		if !worldAll {
			worldUUID := id.LastWorld
			if id.Online {
				worldUUID = id.WorldUUID
			} else if worldUUID == "" {
				worldUUID = id.WorldUUID
			}
			if worldUUID != canonicalWorld {
				continue
			}
		}
		copied := *id
		copied.Roles = append([]string{}, id.Roles...)
		if copied.Roles == nil {
			copied.Roles = []string{}
		}
		filtered = append(filtered, copied)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].Online != filtered[j].Online {
			return filtered[i].Online
		}
		li, lj := filtered[i].LastOnlineAt, filtered[j].LastOnlineAt
		if li != nil && lj != nil && !li.Equal(*lj) {
			return li.After(*lj)
		}
		if li != nil && lj == nil {
			return true
		}
		if li == nil && lj != nil {
			return false
		}
		if filtered[i].KuID != filtered[j].KuID {
			return filtered[i].KuID < filtered[j].KuID
		}
		return filtered[i].Name < filtered[j].Name
	})

	page, pageSize := validate.Pagination(filter.Page, filter.PageSize)
	total := int64(len(filtered))
	start := (page - 1) * pageSize
	if start >= len(filtered) {
		return []Identity{}, total, nil
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[start:end], total, nil
}

// GetPlayer returns the live snapshot when online plus identity and recent
// timeline events.
func (s *Service) GetPlayer(ctx context.Context, kuID, world string) (PlayerDetail, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ku := strings.TrimSpace(kuID)
	if !validate.KuID(ku) {
		return PlayerDetail{}, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "无效的玩家 KuId")
	}
	world = strings.TrimSpace(world)
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	ctx = dstConfig.WithCluster(ctx, cluster)

	var snapshot *PlayerSnapshot
	findInWorld := func(target string) error {
		ws, err := s.SnapshotWorld(ctx, target)
		if err != nil {
			return err
		}
		for i := range ws.Players {
			if strings.EqualFold(ws.Players[i].KuID, ku) {
				found := ws.Players[i]
				snapshot = &found
				return nil
			}
		}
		return nil
	}

	if world != "" && !strings.EqualFold(world, "all") {
		if err := findInWorld(world); err != nil {
			return PlayerDetail{}, err
		}
	} else {
		if s.levelSvc == nil {
			return PlayerDetail{}, apperrors.Internal("世界服务未初始化", nil)
		}
		for _, lv := range s.levelSvc.GetLevelList(cluster) {
			running, err := s.worldRunning(cluster, lv.Uuid)
			if err != nil || !running {
				continue
			}
			if err := findInWorld(lv.Uuid); err != nil {
				continue
			}
			if snapshot != nil {
				break
			}
		}
	}

	identities, err := s.loadIdentities(cluster)
	if err != nil {
		return PlayerDetail{}, err
	}
	identity := Identity{KuID: ku, Roles: []string{}}
	if existing := identities["ku:"+strings.ToUpper(ku)]; existing != nil {
		identity = *existing
		identity.Roles = append([]string{}, existing.Roles...)
	}
	if snapshot != nil {
		if snapshot.KuID != "" {
			identity.KuID = snapshot.KuID
		}
		if v := cleanText(snapshot.SteamID); v != "" {
			identity.SteamID = v
		}
		if v := cleanText(snapshot.Name); v != "" {
			identity.Name = v
		}
		if v := cleanText(snapshot.Prefab); v != "" {
			identity.Prefab = v
		}
		identity.Online = true
		identity.WorldUUID = snapshot.WorldUUID
		identity.Roles = unionRoles(identity.Roles, snapshot.Roles)
	}
	identity.Roles = unionRoles(identity.Roles, s.loadAccessRoles(cluster).rolesFor(identity.KuID, identity.SteamID))
	if identity.Roles == nil {
		identity.Roles = []string{}
	}

	events, _, err := s.History(ctx, ku, HistoryFilter{Page: 1, PageSize: 10})
	if err != nil {
		return PlayerDetail{}, err
	}
	if events == nil {
		events = []Event{}
	}
	if snapshot == nil && identity.Name == "" && identity.SteamID == "" && identity.LastOnlineAt == nil && len(events) == 0 {
		return PlayerDetail{}, apperrors.NotFound(apperrors.ERR_PLAYER_NOT_FOUND, "玩家不存在: "+ku)
	}
	return PlayerDetail{
		Online:       snapshot != nil,
		Snapshot:     snapshot,
		Identity:     identity,
		RecentEvents: events,
	}, nil
}
