package handler

import (
	"strconv"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	pkgcontext "dst-admin-go/internal/pkg/context"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/playerops"

	"github.com/gin-gonic/gin"
)

// V2PlayerOpsHandler exposes typed player action catalog, execution and
// operation history endpoints.
type V2PlayerOpsHandler struct {
	svc *playerops.Service
}

// NewV2PlayerOpsHandler constructs a V2PlayerOpsHandler.
func NewV2PlayerOpsHandler(svc *playerops.Service) *V2PlayerOpsHandler {
	return &V2PlayerOpsHandler{svc: svc}
}

// RegisterProtected mounts authenticated player operations routes.
func (h *V2PlayerOpsHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/players/actions", h.Actions)
	p.POST("/players/operations", h.Execute)
	p.GET("/players/operations", h.History)
}

func (h *V2PlayerOpsHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Fail(c, apperrors.Internal("玩家操作服务未初始化", nil))
		return false
	}
	return true
}

func (h *V2PlayerOpsHandler) Actions(c *gin.Context) {
	if !h.available(c) {
		return
	}
	actions := h.svc.Actions()
	if actions == nil {
		actions = []playerops.ActionMeta{}
	}
	response.OK(c, gin.H{"items": actions})
}

func (h *V2PlayerOpsHandler) Execute(c *gin.Context) {
	if !h.available(c) {
		return
	}
	idempotencyKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if idempotencyKey == "" || len(idempotencyKey) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "Idempotency-Key required"))
		return
	}
	var req playerops.OperationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	actor := platformauth.GetUser(c)
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	requestID := pkgcontext.GetRequestID(c)
	resp, status, err := h.svc.Execute(c.Request.Context(), req, actor, requestID, idempotencyKey)
	if err != nil {
		response.Fail(c, err)
		return
	}
	if resp.Results == nil {
		resp.Results = []playerops.OperationResult{}
	}
	if status == 202 {
		response.Accepted(c, resp)
		return
	}
	response.OK(c, resp)
}

func parseOpsInt(c *gin.Context, name string) (int, bool) {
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

func parseOpsTime(c *gin.Context, name string) (*time.Time, bool) {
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

func (h *V2PlayerOpsHandler) History(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, ok := parseOpsInt(c, "page")
	if !ok {
		return
	}
	pageSize, ok := parseOpsInt(c, "pageSize")
	if !ok {
		return
	}
	from, ok := parseOpsTime(c, "from")
	if !ok {
		return
	}
	to, ok := parseOpsTime(c, "to")
	if !ok {
		return
	}
	items, total, err := h.svc.History(c.Request.Context(), playerops.OperationFilter{
		Operator:  strings.TrimSpace(c.Query("operator")),
		Action:    strings.TrimSpace(c.Query("action")),
		KuID:      strings.TrimSpace(c.Query("kuId")),
		WorldUUID: strings.TrimSpace(c.Query("world")),
		Status:    strings.TrimSpace(c.Query("status")),
		From:      from,
		To:        to,
		Page:      page,
		PageSize:  pageSize,
	})
	if err != nil {
		response.Fail(c, err)
		return
	}
	effPage, effSize := normalizePlayerPage(page, pageSize)
	if items == nil {
		items = []model.PlayerOperation{}
	}
	response.Paginated(c, items, total, effPage, effSize)
}
