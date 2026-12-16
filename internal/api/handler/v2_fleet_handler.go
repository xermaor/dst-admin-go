package handler

import (
	stderrors "errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	pkgvalidate "dst-admin-go/internal/pkg/validate"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/fleet"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// V2FleetHandler exposes the v2 Fleet agent management endpoints.
type V2FleetHandler struct {
	svc *fleet.Service
}

// NewV2FleetHandler constructs a V2FleetHandler.
func NewV2FleetHandler(fleetSvc *fleet.Service) *V2FleetHandler {
	return &V2FleetHandler{svc: fleetSvc}
}

// RegisterProtected mounts authenticated Fleet agent routes.
func (h *V2FleetHandler) RegisterProtected(p *gin.RouterGroup) {
	group := p.Group("/fleet/agents")
	group.GET("", h.List)
	group.POST("", h.Create)
	group.PUT("/:id", h.Update)
	group.DELETE("/:id", h.Delete)
	group.POST("/:id/check", h.Check)
	group.GET("/:id/status", h.Status)
	group.POST("/:id/game/:action", h.GameAction)
	group.POST("/:id/command", h.Console)
	group.GET("/:id/backups", h.ListBackups)
	group.POST("/:id/backups", h.CreateBackup)
	group.POST("/:id/backups/restore", h.RestoreBackup)
}

func (h *V2FleetHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Fail(c, apperrors.Internal("Fleet 服务未初始化", nil))
		return false
	}
	return true
}

func v2FleetRequireIdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func v2FleetParseID(c *gin.Context) (uint, bool) {
	n, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || n == 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 Agent ID"))
		return 0, false
	}
	return uint(n), true
}

func v2FleetActor(c *gin.Context) string {
	actor := platformauth.GetUser(c)
	if strings.TrimSpace(actor) == "" {
		return "system"
	}
	return actor
}

func v2FleetFail(c *gin.Context, err error, fallback string, remote bool) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	if stderrors.Is(err, gorm.ErrRecordNotFound) {
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "Agent 不存在"))
		return
	}
	msg := strings.TrimSpace(err.Error())
	if remote {
		response.Fail(c, apperrors.New(http.StatusBadGateway, "ERR_AGENT_REQUEST_FAILED", msg))
		return
	}
	response.Fail(c, apperrors.Internal(fallback, err))
}

func v2FleetBindJSON(c *gin.Context, dst any, optional bool) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		if optional && stderrors.Is(err, io.EOF) {
			return true
		}
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return false
	}
	return true
}

// v2FleetAgentDTO deliberately omits the agent token.
type v2FleetAgentDTO struct {
	ID         uint       `json:"id"`
	Name       string     `json:"name"`
	BaseURL    string     `json:"baseUrl"`
	Enabled    bool       `json:"enabled"`
	HasToken   bool       `json:"hasToken"`
	LastStatus string     `json:"lastStatus"`
	LastError  string     `json:"lastError"`
	LastSeen   *time.Time `json:"lastSeen"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

func v2FleetToDTO(view *fleet.AgentView) v2FleetAgentDTO {
	if view == nil {
		return v2FleetAgentDTO{}
	}
	return v2FleetAgentDTO{
		ID:         view.ID,
		Name:       view.Name,
		BaseURL:    view.BaseURL,
		Enabled:    view.Enabled,
		HasToken:   view.HasToken,
		LastStatus: view.LastStatus,
		LastError:  view.LastError,
		LastSeen:   view.LastSeen,
		CreatedAt:  view.CreatedAt,
		UpdatedAt:  view.UpdatedAt,
	}
}

type v2FleetAgentRequest struct {
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	Token   string `json:"token"`
	Enabled bool   `json:"enabled"`
}

func (r v2FleetAgentRequest) input() fleet.Input {
	return fleet.Input{Name: r.Name, BaseURL: r.BaseURL, Token: r.Token, Enabled: r.Enabled}
}

func v2FleetValidateInput(in fleet.Input, requireToken bool) *apperrors.AppError {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "\x00\r\n") {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "name 不能为空且长度不能超过 64")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if baseURL == "" || len(baseURL) > 2048 {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "baseUrl 不能为空且长度不能超过 2048")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "baseUrl 必须是有效的 http/https 地址，且不能包含用户信息、查询参数或片段")
	}
	token := strings.TrimSpace(in.Token)
	if requireToken && token == "" {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "token 不能为空")
	}
	if len(token) > 512 || strings.ContainsAny(token, "\x00\r\n") {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "token 非法")
	}
	return nil
}

func (h *V2FleetHandler) List(c *gin.Context) {
	if !h.available(c) {
		return
	}
	list, err := h.svc.List()
	if err != nil {
		v2FleetFail(c, err, "获取 Agent 列表失败", false)
		return
	}
	items := make([]v2FleetAgentDTO, 0, len(list))
	for i := range list {
		items = append(items, v2FleetToDTO(&list[i]))
	}
	response.OK(c, gin.H{"items": items, "total": len(items)})
}

func (h *V2FleetHandler) Create(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	var body v2FleetAgentRequest
	if !v2FleetBindJSON(c, &body, false) {
		return
	}
	input := body.input()
	if appErr := v2FleetValidateInput(input, true); appErr != nil {
		response.Fail(c, appErr)
		return
	}
	view, err := h.svc.Create(input)
	if err != nil {
		v2FleetFail(c, err, "注册 Agent 失败", false)
		return
	}
	response.Created(c, v2FleetToDTO(view))
}

func (h *V2FleetHandler) Update(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	var body v2FleetAgentRequest
	if !v2FleetBindJSON(c, &body, false) {
		return
	}
	input := body.input()
	if appErr := v2FleetValidateInput(input, false); appErr != nil {
		response.Fail(c, appErr)
		return
	}
	view, err := h.svc.Update(id, input)
	if err != nil {
		v2FleetFail(c, err, "更新 Agent 失败", false)
		return
	}
	response.OK(c, v2FleetToDTO(view))
}

func (h *V2FleetHandler) Delete(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(id); err != nil {
		v2FleetFail(c, err, "删除 Agent 失败", false)
		return
	}
	response.OK(c, gin.H{"id": id, "deleted": true})
}

func (h *V2FleetHandler) Check(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	data, err := h.svc.Check(c.Request.Context(), id)
	if err != nil {
		v2FleetFail(c, err, "Agent 检查失败", true)
		return
	}
	response.OK(c, data)
}

func (h *V2FleetHandler) Status(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	data, err := h.svc.Status(c.Request.Context(), id)
	if err != nil {
		v2FleetFail(c, err, "获取 Agent 状态失败", true)
		return
	}
	response.OK(c, data)
}

func (h *V2FleetHandler) GameAction(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	action := c.Param("action")
	switch action {
	case "start", "stop", "restart", "startAll", "stopAll":
	default:
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_ACTION, "不支持的 Agent 游戏操作: "+action))
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
	}
	if !v2FleetBindJSON(c, &body, true) {
		return
	}
	levelName := strings.TrimSpace(body.LevelName)
	if action != "startAll" && action != "stopAll" && !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName"))
		return
	}
	data, err := h.svc.GameAction(c.Request.Context(), id, action, levelName, v2FleetActor(c))
	if err != nil {
		v2FleetFail(c, err, "远程操作失败", true)
		return
	}
	response.OK(c, data)
}

func (h *V2FleetHandler) Console(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
		Command   string `json:"command"`
	}
	if !v2FleetBindJSON(c, &body, false) {
		return
	}
	levelName := strings.TrimSpace(body.LevelName)
	if !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName"))
		return
	}
	command := strings.TrimSpace(body.Command)
	if command == "" || len(command) > 10000 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "command 不能为空且不能超过 10000 字节"))
		return
	}
	data, err := h.svc.Console(c.Request.Context(), id, levelName, body.Command, v2FleetActor(c))
	if err != nil {
		v2FleetFail(c, err, "远程控制台命令失败", true)
		return
	}
	response.OK(c, data)
}

func (h *V2FleetHandler) ListBackups(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	data, err := h.svc.ListBackups(c.Request.Context(), id)
	if err != nil {
		v2FleetFail(c, err, "获取远程备份列表失败", true)
		return
	}
	response.OK(c, data)
}

func (h *V2FleetHandler) CreateBackup(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	var body struct {
		BackupName string `json:"backupName"`
	}
	if !v2FleetBindJSON(c, &body, true) {
		return
	}
	name := strings.TrimSpace(body.BackupName)
	if name != "" {
		if len(name) > 255 || strings.ContainsAny(name, `/\:`+"\x00\r\n") || strings.Contains(name, "..") {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "非法备份文件名"))
			return
		}
	}
	data, err := h.svc.CreateBackup(c.Request.Context(), id, name)
	if err != nil {
		v2FleetFail(c, err, "创建远程备份失败", true)
		return
	}
	response.OK(c, data)
}

func (h *V2FleetHandler) RestoreBackup(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2FleetRequireIdempotencyKey(c) {
		return
	}
	id, ok := v2FleetParseID(c)
	if !ok {
		return
	}
	var body struct {
		BackupName string `json:"backupName"`
	}
	if !v2FleetBindJSON(c, &body, false) {
		return
	}
	name := strings.TrimSpace(body.BackupName)
	if !pkgvalidate.BackupZipName(name) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "只允许恢复 .zip 备份文件"))
		return
	}
	data, err := h.svc.RestoreBackup(c.Request.Context(), id, name)
	if err != nil {
		v2FleetFail(c, err, "恢复远程备份失败", true)
		return
	}
	response.OK(c, data)
}
