package handler

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/playerlog"
	"dst-admin-go/internal/service/statistics"

	"github.com/gin-gonic/gin"
)

// V2PlayerLogHandler exposes v2 player log and statistics endpoints backed by
// the legacy playerlog and statistics services.
type V2PlayerLogHandler struct {
	playerLogs *playerlog.Service
	stats      *statistics.Service
}

// NewV2PlayerLogHandler constructs a V2PlayerLogHandler.
func NewV2PlayerLogHandler(playerLog *playerlog.Service, stats *statistics.Service) *V2PlayerLogHandler {
	return &V2PlayerLogHandler{playerLogs: playerLog, stats: stats}
}

// RegisterProtected mounts authenticated player log and statistics routes.
func (h *V2PlayerLogHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/player-logs", h.ListPlayerLogs)
	p.DELETE("/player-logs", h.DeletePlayerLogs)

	p.GET("/statistics/active/user", h.CountActiveUser)
	p.GET("/statistics/top/death", h.TopDeaths)
	p.GET("/statistics/top/login", h.TopUserLogins)
	p.GET("/statistics/top/active", h.TopUserActiveTimes)
	p.GET("/statistics/rate/role", h.CountRoleRate)
	p.GET("/statistics/regenerate", h.LastRegenerate)
}

type playerLogItem struct {
	ID          uint      `json:"id"`
	Name        string    `json:"name"`
	Role        string    `json:"role"`
	KuID        string    `json:"kuId"`
	SteamID     string    `json:"steamId"`
	Time        string    `json:"time"`
	Action      string    `json:"action"`
	ActionDesc  string    `json:"actionDesc"`
	IP          string    `json:"ip"`
	ClusterName string    `json:"clusterName"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func playerLogItems(logs []model.PlayerLog) []playerLogItem {
	items := make([]playerLogItem, 0, len(logs))
	for _, log := range logs {
		items = append(items, playerLogItem{
			ID:          log.ID,
			Name:        log.Name,
			Role:        log.Role,
			KuID:        log.KuId,
			SteamID:     log.SteamId,
			Time:        log.Time,
			Action:      log.Action,
			ActionDesc:  log.ActionDesc,
			IP:          log.Ip,
			ClusterName: log.ClusterName,
			CreatedAt:   log.CreatedAt,
			UpdatedAt:   log.UpdatedAt,
		})
	}
	return items
}

type regenerateItem struct {
	ID          uint      `json:"id"`
	ClusterName string    `json:"clusterName"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func regenerateItems(items []model.Regenerate) []regenerateItem {
	result := make([]regenerateItem, 0, len(items))
	for _, item := range items {
		result = append(result, regenerateItem{
			ID:          item.ID,
			ClusterName: item.ClusterName,
			CreatedAt:   item.CreatedAt,
			UpdatedAt:   item.UpdatedAt,
		})
	}
	return result
}

func parseLogInt(c *gin.Context, name string) (int, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return 0, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 "+name+" 参数"))
		return 0, false
	}
	return value, true
}

func firstQuery(c *gin.Context, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(c.Query(name)); value != "" {
			return value
		}
	}
	return ""
}

// ListPlayerLogs returns a paginated, filtered player log list. Legacy filter
// names are accepted alongside their v2 aliases.
func (h *V2PlayerLogHandler) ListPlayerLogs(c *gin.Context) {
	if h == nil || h.playerLogs == nil {
		response.Fail(c, apperrors.Internal("玩家日志服务未初始化", nil))
		return
	}
	page, ok := parseLogInt(c, "page")
	if !ok {
		return
	}
	pageSize, ok := parseLogInt(c, "pageSize")
	if !ok {
		return
	}
	if pageSize == 0 {
		pageSize, ok = parseLogInt(c, "size")
		if !ok {
			return
		}
	}
	page, pageSize = validate.Pagination(page, pageSize)

	filter := playerlog.Filter{
		Name:    firstQuery(c, "name"),
		KuID:    firstQuery(c, "kuId", "kuid", "ku_id"),
		SteamID: firstQuery(c, "steamId", "steamid", "steam_id"),
		Role:    firstQuery(c, "role"),
		Action:  firstQuery(c, "action", "type"),
		IP:      firstQuery(c, "ip"),
	}
	result, err := h.playerLogs.QueryPage(filter, page, pageSize)
	if err != nil {
		response.Fail(c, apperrors.Internal("查询玩家日志失败", err))
		return
	}
	response.Paginated(c, playerLogItems(result.Data), result.Total, result.Page, result.Size)
}

type deletePlayerLogsRequest struct {
	IDs []int64 `json:"ids"`
	All bool    `json:"all"`
}

func parseQueryIDs(c *gin.Context) ([]int64, bool) {
	var ids []int64
	for _, raw := range c.QueryArray("ids") {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 ids 参数"))
				return nil, false
			}
			ids = append(ids, id)
		}
	}
	return ids, true
}

// DeletePlayerLogs deletes player logs by IDs or clears every log when all is
// requested. It requires an Idempotency-Key header for this destructive action.
func (h *V2PlayerLogHandler) DeletePlayerLogs(c *gin.Context) {
	if h == nil || h.playerLogs == nil {
		response.Fail(c, apperrors.Internal("玩家日志服务未初始化", nil))
		return
	}
	if strings.TrimSpace(c.GetHeader("Idempotency-Key")) == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少 Idempotency-Key 请求头"))
		return
	}
	var payload deletePlayerLogsRequest
	if c.Request != nil && c.Request.Body != nil && c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&payload); err != nil && !errors.Is(err, io.EOF) {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "参数解析失败: "+err.Error()))
			return
		}
	}
	queryIDs, ok := parseQueryIDs(c)
	if !ok {
		return
	}
	payload.IDs = append(payload.IDs, queryIDs...)

	all := payload.All
	if raw := strings.TrimSpace(c.Query("all")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 all 参数"))
			return
		}
		all = all || parsed
	}
	if all && len(payload.IDs) > 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "ids 与 all 不能同时指定"))
		return
	}
	if all {
		if err := h.playerLogs.DeleteAll(); err != nil {
			response.Fail(c, apperrors.Internal("删除玩家日志失败", err))
			return
		}
		response.OK(c, gin.H{"all": true})
		return
	}
	if len(payload.IDs) == 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "ids 不能为空"))
		return
	}
	if err := h.playerLogs.DeleteIDs(payload.IDs); err != nil {
		response.Fail(c, apperrors.Internal("删除玩家日志失败", err))
		return
	}
	response.OK(c, gin.H{"deleted": len(payload.IDs)})
}

func v2ParseStatDate(c *gin.Context, key string) (time.Time, bool) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return time.Time{}, true
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, true
		}
	}
	response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, key+" 时间格式无效"))
	return time.Time{}, false
}

func v2ParseStatLimit(c *gin.Context) (int, bool) {
	raw := strings.TrimSpace(c.Query("N"))
	if raw == "" {
		return 0, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "N 必须为整数"))
		return 0, false
	}
	return limit, true
}

func statsFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	response.Fail(c, apperrors.Internal("查询统计失败", err))
}

func (h *V2PlayerLogHandler) statsAvailable(c *gin.Context) bool {
	if h == nil || h.stats == nil {
		response.Fail(c, apperrors.Internal("统计服务未初始化", nil))
		return false
	}
	return true
}

func v2ParseStatRange(c *gin.Context) (time.Time, time.Time, bool) {
	start, ok := v2ParseStatDate(c, "startDate")
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	end, ok := v2ParseStatDate(c, "endDate")
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

func (h *V2PlayerLogHandler) CountActiveUser(c *gin.Context) {
	if !h.statsAvailable(c) {
		return
	}
	start, end, ok := v2ParseStatRange(c)
	if !ok {
		return
	}
	axis, err := h.stats.CountActiveUser(c.Query("unit"), start, end)
	if err != nil {
		if errors.Is(err, statistics.ErrInvalidUnit) {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, err.Error()))
			return
		}
		statsFail(c, err)
		return
	}
	response.OK(c, axis)
}

func (h *V2PlayerLogHandler) top(c *gin.Context, query func(time.Time, time.Time, int) ([]statistics.TopStatistics, error)) {
	if !h.statsAvailable(c) {
		return
	}
	start, end, ok := v2ParseStatRange(c)
	if !ok {
		return
	}
	limit, ok := v2ParseStatLimit(c)
	if !ok {
		return
	}
	data, err := query(start, end, limit)
	if err != nil {
		statsFail(c, err)
		return
	}
	if data == nil {
		data = []statistics.TopStatistics{}
	}
	response.OK(c, data)
}

func (h *V2PlayerLogHandler) TopUserActiveTimes(c *gin.Context) {
	if !h.statsAvailable(c) {
		return
	}
	h.top(c, h.stats.TopUserActiveTimes)
}

func (h *V2PlayerLogHandler) TopUserLogins(c *gin.Context) {
	if !h.statsAvailable(c) {
		return
	}
	h.top(c, h.stats.TopUserLoginTimes)
}

func (h *V2PlayerLogHandler) TopDeaths(c *gin.Context) {
	if !h.statsAvailable(c) {
		return
	}
	h.top(c, h.stats.TopDeaths)
}

func (h *V2PlayerLogHandler) CountRoleRate(c *gin.Context) {
	if !h.statsAvailable(c) {
		return
	}
	start, end, ok := v2ParseStatRange(c)
	if !ok {
		return
	}
	data, err := h.stats.CountRoleRate(start, end)
	if err != nil {
		statsFail(c, err)
		return
	}
	if data == nil {
		data = []statistics.RoleRateStatistics{}
	}
	response.OK(c, data)
}

func (h *V2PlayerLogHandler) LastRegenerate(c *gin.Context) {
	if !h.statsAvailable(c) {
		return
	}
	limit, ok := v2ParseStatLimit(c)
	if !ok {
		return
	}
	data, err := h.stats.LastRegenerate(limit)
	if err != nil {
		statsFail(c, err)
		return
	}
	response.OK(c, regenerateItems(data))
}
