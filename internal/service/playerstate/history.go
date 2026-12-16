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
)

type timedEvent struct {
	t   time.Time
	seq int
	ev  Event
}

func parseEventTime(raw string, fallback time.Time) time.Time {
	raw = strings.TrimSpace(raw)
	if raw != "" && raw != "-" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t
		}
		for _, layout := range []string{
			"2006-01-02 15:04:05",
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05.000",
			"2006-01-02 15:04",
			"2006-01-02",
		} {
			if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
				return t
			}
		}
		if t, err := time.Parse("15:04:05", raw); err == nil {
			base := fallback
			if base.IsZero() {
				base = time.Now()
			}
			y, m, d := base.Date()
			return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), 0, base.Location())
		}
	}
	return fallback
}

func matchTypeFilter(types map[string]bool, ev Event) bool {
	if len(types) == 0 {
		return true
	}
	if types[strings.ToLower(ev.Type)] || types[strings.ToLower(ev.Source)] {
		return true
	}
	detail := strings.ToLower(ev.Detail)
	for wanted := range types {
		if wanted != "" && strings.Contains(detail, wanted) {
			return true
		}
	}
	return false
}

// History merges PlayerLog, Spawn, Connect, Regenerate and PlayerOperation
// records for a player into a unified timeline sorted newest first.
func (s *Service) History(ctx context.Context, kuID string, filter HistoryFilter) ([]Event, int64, error) {
	cluster := dstConfig.ClusterFor(ctx, s.cluster)
	_ = ctx
	ku := strings.TrimSpace(kuID)
	if !validate.KuID(ku) {
		return nil, 0, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "无效的玩家 KuId")
	}
	if s.db == nil {
		return nil, 0, apperrors.Internal("数据库未初始化", nil)
	}
	upperKu := strings.ToUpper(ku)
	timeline := make([]timedEvent, 0)
	seq := 0
	addEvent := func(t time.Time, ev Event) {
		if t.IsZero() {
			t = time.Now()
		}
		ev.Time = t.UTC().Format(time.RFC3339)
		if ev.WorldUUID == "" {
			ev.WorldUUID = ""
		}
		if ev.KuID == "" {
			ev.KuID = ku
		}
		timeline = append(timeline, timedEvent{t: t, seq: seq, ev: ev})
		seq++
	}

	var logs []model.PlayerLog
	if err := s.scopedModel(cluster, &model.PlayerLog{}).
		Where("UPPER(ku_id) = ?", upperKu).
		Order("created_at ASC").
		Find(&logs).Error; err != nil {
		return nil, 0, apperrors.Internal("读取玩家日志失败", err)
	}
	for _, l := range logs {
		detail := strings.TrimSpace(strings.TrimSpace(l.Action) + " " + strings.TrimSpace(l.ActionDesc))
		role := l.Role
		if role == "-" {
			role = ""
		}
		addEvent(parseEventTime(l.Time, l.CreatedAt), Event{
			Type:   "log",
			Name:   l.Name,
			KuID:   l.KuId,
			Role:   role,
			Detail: detail,
			Source: "player_log",
		})
	}

	var connects []model.Connect
	if err := s.scopedModel(cluster, &model.Connect{}).
		Where("UPPER(ku_id) = ?", upperKu).
		Order("created_at ASC").
		Find(&connects).Error; err != nil {
		return nil, 0, apperrors.Internal("读取玩家连接记录失败", err)
	}
	names := make(map[string]bool)
	for _, c := range connects {
		if n := cleanText(c.Name); n != "" {
			names[n] = true
		}
		addEvent(parseEventTime(c.Time, c.CreatedAt), Event{
			Type:   "connect",
			Name:   c.Name,
			KuID:   ku,
			Detail: "connected",
			Source: "connect",
		})
	}

	var ops []model.PlayerOperation
	if err := s.scopedModel(cluster, &model.PlayerOperation{}).
		Where("UPPER(ku_id) = ?", upperKu).
		Order("created_at ASC").
		Find(&ops).Error; err != nil {
		return nil, 0, apperrors.Internal("读取玩家操作记录失败", err)
	}
	for _, op := range ops {
		if n := cleanText(op.Name); n != "" {
			names[n] = true
		}
		detail := strings.TrimSpace(op.Action)
		if detail == "" {
			detail = "operation"
		}
		if msg := strings.TrimSpace(op.Message); msg != "" {
			detail = strings.TrimSpace(detail + " " + msg)
		}
		addEvent(op.CreatedAt, Event{
			Type:      "operation",
			WorldUUID: op.WorldUUID,
			Name:      op.Name,
			KuID:      op.KuID,
			Detail:    detail,
			Source:    "player_operation",
		})
	}

	// Spawn records carry no KuId; include only names uniquely associated with
	// this KuId so distinct KuIds sharing a nickname are never merged.
	for name := range names {
		var conflicts int64
		if err := s.scopedModel(cluster, &model.Connect{}).
			Where("UPPER(name) = ? AND TRIM(COALESCE(ku_id, '')) <> '' AND UPPER(ku_id) <> ?", strings.ToUpper(name), upperKu).
			Count(&conflicts).Error; err != nil {
			return nil, 0, apperrors.Internal("读取玩家连接记录失败", err)
		}
		if conflicts > 0 {
			continue
		}
		var spawns []model.Spawn
		if err := s.scopedModel(cluster, &model.Spawn{}).
			Where("UPPER(name) = ?", strings.ToUpper(name)).
			Order("created_at ASC").
			Find(&spawns).Error; err != nil {
			return nil, 0, apperrors.Internal("读取玩家角色记录失败", err)
		}
		for _, sp := range spawns {
			addEvent(parseEventTime(sp.Time, sp.CreatedAt), Event{
				Type:   "spawn",
				Name:   sp.Name,
				KuID:   ku,
				Role:   sp.Role,
				Detail: "spawn",
				Source: "spawn",
			})
		}
	}

	var regens []model.Regenerate
	if err := s.scopedModel(cluster, &model.Regenerate{}).
		Order("created_at ASC").
		Find(&regens).Error; err != nil {
		return nil, 0, apperrors.Internal("读取世界重生成记录失败", err)
	}
	for _, rg := range regens {
		addEvent(rg.CreatedAt, Event{
			Type:   "regenerate",
			Name:   "-",
			KuID:   ku,
			Detail: "world regenerated",
			Source: "regenerate",
		})
	}

	types := make(map[string]bool, len(filter.Types))
	for _, t := range filter.Types {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" {
			types[t] = true
		}
	}
	filtered := timeline[:0]
	for _, item := range timeline {
		if filter.From != nil && item.t.Before(*filter.From) {
			continue
		}
		if filter.To != nil && item.t.After(*filter.To) {
			continue
		}
		if !matchTypeFilter(types, item.ev) {
			continue
		}
		filtered = append(filtered, item)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].t.Equal(filtered[j].t) {
			return filtered[i].t.After(filtered[j].t)
		}
		return filtered[i].seq > filtered[j].seq
	})

	total := int64(len(filtered))
	page, pageSize := validate.Pagination(filter.Page, filter.PageSize)
	start := (page - 1) * pageSize
	if start >= len(filtered) {
		return []Event{}, total, nil
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	out := make([]Event, 0, end-start)
	for _, item := range filtered[start:end] {
		out = append(out, item.ev)
	}
	return out, total, nil
}
