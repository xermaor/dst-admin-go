package handler

import (
	"strconv"
	"strings"

	pkgcontext "dst-admin-go/internal/pkg/context"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/room"

	"github.com/gin-gonic/gin"
)

// V2RoomHandler exposes v2 room endpoints.
type V2RoomHandler struct {
	svc *room.Service
}

// NewV2RoomHandler constructs a V2RoomHandler.
func NewV2RoomHandler(svc *room.Service) *V2RoomHandler {
	return &V2RoomHandler{svc: svc}
}

// RegisterProtected mounts authenticated room routes.
func (h *V2RoomHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/room/overview", h.Overview)
	p.GET("/room/config", h.GetConfig)
	p.PUT("/room/config", h.UpdateConfig)
	p.GET("/room/access-lists/:list", h.GetAccessList)
	p.PUT("/room/access-lists/:list", h.UpdateAccessList)
	p.POST("/room/actions", h.Action)
	p.GET("/room/health", h.Health)
}

func (h *V2RoomHandler) available(c *gin.Context) bool {
	if h.svc == nil {
		response.Fail(c, apperrors.Internal("房间服务未初始化", nil))
		return false
	}
	return true
}

func roomActor(c *gin.Context) string {
	actor := platformauth.GetUser(c)
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	return actor
}

func requestIDOf(c *gin.Context) string {
	return pkgcontext.GetRequestID(c)
}

// requiredIfMatch extracts and unquotes the If-Match header. It writes a 428
// response and returns false when missing.
func requiredIfMatch(c *gin.Context) (string, bool) {
	raw := strings.TrimSpace(c.GetHeader("If-Match"))
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, `"`)
	if strings.TrimSpace(raw) == "" {
		response.Fail(c, apperrors.New(428, apperrors.ERR_PRECONDITION_REQUIRED, "缺少 If-Match 请求头"))
		return "", false
	}
	return raw, true
}

func setETag(c *gin.Context, etag string) {
	if etag != "" {
		c.Header("ETag", strconv.Quote(etag))
	}
}

func bindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return false
	}
	return true
}

func (h *V2RoomHandler) Overview(c *gin.Context) {
	if !h.available(c) {
		return
	}
	dto, err := h.svc.Overview(c.Request.Context())
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, dto)
}

func (h *V2RoomHandler) GetConfig(c *gin.Context) {
	if !h.available(c) {
		return
	}
	reveal, _ := strconv.ParseBool(c.Query("revealToken"))
	dto, etag, err := h.svc.GetConfig(c.Request.Context(), reveal)
	if err != nil {
		response.Fail(c, err)
		return
	}
	setETag(c, etag)
	response.OK(c, dto)
}

func (h *V2RoomHandler) UpdateConfig(c *gin.Context) {
	if !h.available(c) {
		return
	}
	etag, ok := requiredIfMatch(c)
	if !ok {
		return
	}
	var update room.ConfigUpdate
	if !bindJSON(c, &update) {
		return
	}
	dto, newETag, diff, err := h.svc.UpdateConfig(c.Request.Context(), etag, update, roomActor(c), requestIDOf(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	setETag(c, newETag)
	response.OK(c, gin.H{
		"config": dto,
		"etag":   newETag,
		"diff":   diff,
	})
}

func (h *V2RoomHandler) GetAccessList(c *gin.Context) {
	if !h.available(c) {
		return
	}
	dto, etag, err := h.svc.GetAccessList(c.Request.Context(), c.Param("list"))
	if err != nil {
		response.Fail(c, err)
		return
	}
	setETag(c, etag)
	response.OK(c, dto)
}

func (h *V2RoomHandler) UpdateAccessList(c *gin.Context) {
	if !h.available(c) {
		return
	}
	etag, ok := requiredIfMatch(c)
	if !ok {
		return
	}
	var body struct {
		Items []string `json:"items"`
	}
	if !bindJSON(c, &body) {
		return
	}
	dto, newETag, err := h.svc.UpdateAccessList(c.Request.Context(), c.Param("list"), etag, body.Items, roomActor(c), requestIDOf(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	setETag(c, newETag)
	response.OK(c, dto)
}

func (h *V2RoomHandler) Action(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if strings.TrimSpace(c.GetHeader("Idempotency-Key")) == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "Idempotency-Key required"))
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if !bindJSON(c, &body) {
		return
	}
	job, err := h.svc.Action(c.Request.Context(), body.Action, roomActor(c), requestIDOf(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Accepted(c, gin.H{
		"jobId": job.ID,
		"job":   jobs.JobDTO(job),
	})
}

func (h *V2RoomHandler) Health(c *gin.Context) {
	if !h.available(c) {
		return
	}
	dto, err := h.svc.Health(c.Request.Context())
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, dto)
}
