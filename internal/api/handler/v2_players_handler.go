package handler

import (
	"strconv"
	"strings"
	"time"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/playerstate"

	"github.com/gin-gonic/gin"
)

// V2PlayersHandler exposes v2 player query endpoints.
type V2PlayersHandler struct {
	svc *playerstate.Service
}

// NewV2PlayersHandler constructs a V2PlayersHandler.
func NewV2PlayersHandler(svc *playerstate.Service) *V2PlayersHandler {
	return &V2PlayersHandler{svc: svc}
}

// RegisterProtected mounts authenticated player query routes. Static routes are
// registered before the :kuId parameter route.
func (h *V2PlayersHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/players/online", h.Online)
	p.GET("/players", h.List)
	p.GET("/players/:kuId", h.Get)
	p.GET("/players/:kuId/history", h.History)
	p.GET("/players/:kuId/inventory", h.Inventory)
}

func (h *V2PlayersHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Fail(c, apperrors.Internal("玩家服务未初始化", nil))
		return false
	}
	return true
}

func playersFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	response.Fail(c, apperrors.Internal("玩家查询失败", err))
}

func parseOptionalInt(c *gin.Context, name string) (int, bool) {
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

func parseOptionalTime(c *gin.Context, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			parsed := t
			return &parsed, true
		}
	}
	response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 "+name+" 时间参数"))
	return nil, false
}

func (h *V2PlayersHandler) Online(c *gin.Context) {
	if !h.available(c) {
		return
	}
	result, err := h.svc.Online(c.Request.Context(), c.Query("world"))
	if err != nil {
		playersFail(c, err)
		return
	}
	response.OK(c, result)
}

func (h *V2PlayersHandler) List(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, ok := parseOptionalInt(c, "page")
	if !ok {
		return
	}
	pageSize, ok := parseOptionalInt(c, "pageSize")
	if !ok {
		return
	}
	items, total, err := h.svc.ListPlayers(c.Request.Context(), playerstate.PlayerFilter{
		Query:    c.Query("q"),
		Status:   c.Query("status"),
		Role:     c.Query("role"),
		World:    c.Query("world"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		playersFail(c, err)
		return
	}
	effPage, effSize := normalizePlayerPage(page, pageSize)
	if items == nil {
		items = []playerstate.Identity{}
	}
	response.Paginated(c, items, total, effPage, effSize)
}

func normalizePlayerPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func (h *V2PlayersHandler) Get(c *gin.Context) {
	if !h.available(c) {
		return
	}
	detail, err := h.svc.GetPlayer(c.Request.Context(), c.Param("kuId"), c.Query("world"))
	if err != nil {
		playersFail(c, err)
		return
	}
	response.OK(c, detail)
}

func (h *V2PlayersHandler) History(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, ok := parseOptionalInt(c, "page")
	if !ok {
		return
	}
	pageSize, ok := parseOptionalInt(c, "pageSize")
	if !ok {
		return
	}
	from, ok := parseOptionalTime(c, "from")
	if !ok {
		return
	}
	to, ok := parseOptionalTime(c, "to")
	if !ok {
		return
	}
	var types []string
	for _, raw := range strings.Split(c.Query("types"), ",") {
		if t := strings.TrimSpace(raw); t != "" {
			types = append(types, t)
		}
	}
	events, total, err := h.svc.History(c.Request.Context(), c.Param("kuId"), playerstate.HistoryFilter{
		From:     from,
		To:       to,
		Types:    types,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		playersFail(c, err)
		return
	}
	effPage, effSize := normalizePlayerPage(page, pageSize)
	if events == nil {
		events = []playerstate.Event{}
	}
	response.Paginated(c, events, total, effPage, effSize)
}

func (h *V2PlayersHandler) Inventory(c *gin.Context) {
	if !h.available(c) {
		return
	}
	refresh := false
	if raw := strings.TrimSpace(c.Query("refresh")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 refresh 参数"))
			return
		}
		refresh = value
	}
	data, err := h.svc.InventoryQuery(c.Request.Context(), c.Param("kuId"), c.Query("world"), c.Query("session"), c.Query("source"), c.Query("sourceId"), refresh)
	if err != nil {
		playersFail(c, err)
		return
	}
	response.OK(c, data)
}
