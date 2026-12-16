package handler

import (
	stderrors "errors"
	"io"
	"strings"

	pkgcontext "dst-admin-go/internal/pkg/context"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/world"

	"github.com/gin-gonic/gin"
)

// V2WorldHandler exposes the v2 world management endpoints.
type V2WorldHandler struct {
	svc *world.DomainService
}

// NewV2WorldHandler constructs a V2WorldHandler.
func NewV2WorldHandler(svc *world.DomainService) *V2WorldHandler {
	return &V2WorldHandler{svc: svc}
}

// RegisterProtected mounts authenticated world routes.
func (h *V2WorldHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/worlds", h.List)
	p.POST("/worlds", h.Create)
	p.GET("/worlds/:uuid", h.Get)
	p.GET("/worlds/:uuid/config", h.GetConfig)
	p.PUT("/worlds/:uuid", h.UpdateConfig)
	p.PUT("/worlds/:uuid/config", h.UpdateConfig)
	p.GET("/worlds/:uuid/preflight", h.Preflight)
	p.POST("/worlds/:uuid/actions", h.Action)
	p.DELETE("/worlds/:uuid", h.Delete)
	p.GET("/worlds/:uuid/save-summary", h.SaveSummary)
	p.GET("/preinstall", h.Preinstall)
	p.POST("/preinstall", h.ApplyPreinstall)
}

func worldActor(c *gin.Context) string {
	if user := platformauth.GetUser(c); user != "" {
		return user
	}
	return "admin"
}

func worldRequestID(c *gin.Context) string {
	if id := pkgcontext.GetRequestID(c); id != "" {
		return id
	}
	return c.GetString("request_id")
}

func requireWorldIdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func worldFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	response.Fail(c, apperrors.Internal("世界操作失败", err))
}

func (h *V2WorldHandler) List(c *gin.Context) {
	items, err := h.svc.List(c.Request.Context())
	if err != nil {
		worldFail(c, err)
		return
	}
	if items == nil {
		items = []world.WorldDTO{}
	}
	response.OK(c, gin.H{"items": items})
}

type createWorldBody struct {
	Name     string `json:"name"`
	Uuid     string `json:"uuid"`
	IsMaster bool   `json:"isMaster"`
	Port     uint   `json:"port"`
	Template string `json:"template"`
}

func (h *V2WorldHandler) Create(c *gin.Context) {
	if !requireWorldIdempotencyKey(c) {
		return
	}
	var body createWorldBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	job, err := h.svc.Create(c.Request.Context(), world.CreateWorldRequest{
		Name:     body.Name,
		Uuid:     body.Uuid,
		IsMaster: body.IsMaster,
		Port:     body.Port,
		Template: body.Template,
	}, worldActor(c), worldRequestID(c))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2WorldHandler) Get(c *gin.Context) {
	dto, err := h.svc.Get(c.Request.Context(), c.Param("uuid"))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.OK(c, dto)
}

func (h *V2WorldHandler) GetConfig(c *gin.Context) {
	dto, etag, err := h.svc.GetConfig(c.Request.Context(), c.Param("uuid"))
	if err != nil {
		worldFail(c, err)
		return
	}
	c.Header("ETag", etag)
	c.Header("Cache-Control", "no-store")
	response.OK(c, dto)
}

func (h *V2WorldHandler) UpdateConfig(c *gin.Context) {
	etag := c.GetHeader("If-Match")
	if strings.TrimSpace(etag) == "" {
		response.Fail(c, apperrors.New(428, apperrors.ERR_PRECONDITION_REQUIRED, "缺少 If-Match 版本条件"))
		return
	}
	var body struct {
		ServerIni         *string `json:"serverIni"`
		LevelDataOverride *string `json:"levelDataOverride"`
		ModOverrides      *string `json:"modOverrides"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	dto, newETag, diff, err := h.svc.UpdateConfig(c.Request.Context(), c.Param("uuid"), etag, world.WorldConfigUpdate{
		ServerIni:         body.ServerIni,
		LevelDataOverride: body.LevelDataOverride,
		ModOverrides:      body.ModOverrides,
	}, worldActor(c), worldRequestID(c))
	if err != nil {
		worldFail(c, err)
		return
	}
	if diff == nil {
		diff = []string{}
	}
	c.Header("ETag", newETag)
	c.Header("Cache-Control", "no-store")
	response.OK(c, gin.H{"config": dto, "etag": newETag, "diff": diff})
}

func (h *V2WorldHandler) Preflight(c *gin.Context) {
	dto, err := h.svc.Preflight(c.Request.Context(), c.Param("uuid"), c.Query("action"))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.OK(c, dto)
}

func (h *V2WorldHandler) Action(c *gin.Context) {
	if !requireWorldIdempotencyKey(c) {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	job, err := h.svc.Action(c.Request.Context(), c.Param("uuid"), body.Action, worldActor(c), worldRequestID(c))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2WorldHandler) Delete(c *gin.Context) {
	if !requireWorldIdempotencyKey(c) {
		return
	}
	var body struct {
		ConfirmName string `json:"confirmName"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !stderrors.Is(err, io.EOF) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	confirmName := body.ConfirmName
	if strings.TrimSpace(confirmName) == "" {
		confirmName = c.Query("confirmName")
	}
	job, err := h.svc.Delete(c.Request.Context(), c.Param("uuid"), confirmName, worldActor(c), worldRequestID(c))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2WorldHandler) Preinstall(c *gin.Context) {
	items, err := h.svc.PreinstallTemplates(c.Request.Context())
	if err != nil {
		worldFail(c, err)
		return
	}
	if items == nil {
		items = []world.TemplateDTO{}
	}
	response.OK(c, gin.H{"items": items})
}

func (h *V2WorldHandler) ApplyPreinstall(c *gin.Context) {
	if !requireWorldIdempotencyKey(c) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !stderrors.Is(err, io.EOF) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = strings.TrimSpace(c.Query("name"))
	}
	if name == "" {
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "缺少模板名称"))
		return
	}
	job, err := h.svc.ApplyPreinstall(c.Request.Context(), name, worldActor(c), worldRequestID(c))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2WorldHandler) SaveSummary(c *gin.Context) {
	dto, err := h.svc.SaveSummary(c.Request.Context(), c.Param("uuid"))
	if err != nil {
		worldFail(c, err)
		return
	}
	response.OK(c, dto)
}
