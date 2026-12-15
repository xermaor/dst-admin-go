package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/fleet"
	"net/http"
	"strconv"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

type FleetHandler struct {
	service *fleet.Service
}

func NewFleetHandler(service *fleet.Service) *FleetHandler {
	return &FleetHandler{service: service}
}

func (h *FleetHandler) RegisterRoute(router *gin.RouterGroup) {
	group := router.Group("/api/fleet/agents")
	{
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
}

func parseFleetID(ctx *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(ctx.Param("id"), 10, 64)
	if err != nil || id == 0 {
		response.FailWithCode(http.StatusBadRequest, "无效的 Agent ID", ctx)
		return 0, false
	}
	return uint(id), true
}

func operatorFromSession(ctx *gin.Context) string {
	if session := sessions.Default(ctx); session != nil {
		if username, ok := session.Get("username").(string); ok && username != "" {
			return username
		}
	}
	return "admin"
}

// List 获取 Agent 列表
// @Summary Agent 列表
// @Description 获取已注册的远程 Agent（不返回 token）
// @Tags fleet
// @Produce json
// @Success 200 {object} response.Response{data=[]fleet.AgentView}
// @Router /api/fleet/agents [get]
func (h *FleetHandler) List(ctx *gin.Context) {
	list, err := h.service.List()
	if err != nil {
		response.FailWithMessage("获取 Agent 列表失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(list, ctx)
}

// Create 注册 Agent
// @Summary 注册 Agent
// @Description 注册远程 DST Agent
// @Tags fleet
// @Accept json
// @Produce json
// @Success 200 {object} response.Response{data=fleet.AgentView}
// @Router /api/fleet/agents [post]
func (h *FleetHandler) Create(ctx *gin.Context) {
	var input fleet.Input
	if err := ctx.ShouldBindJSON(&input); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	view, err := h.service.Create(input)
	if err != nil {
		response.FailWithMessage("注册 Agent 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(view, ctx)
}

// Update 更新 Agent
// @Summary 更新 Agent
// @Description 更新 Agent 信息；token 为空时保留原值
// @Tags fleet
// @Accept json
// @Produce json
// @Success 200 {object} response.Response{data=fleet.AgentView}
// @Router /api/fleet/agents/{id} [put]
func (h *FleetHandler) Update(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	var input fleet.Input
	if err := ctx.ShouldBindJSON(&input); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	view, err := h.service.Update(id, input)
	if err != nil {
		response.FailWithMessage("更新 Agent 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(view, ctx)
}

// Delete 删除 Agent
// @Summary 删除 Agent
// @Description 删除远程 Agent 注册信息
// @Tags fleet
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id} [delete]
func (h *FleetHandler) Delete(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	if err := h.service.Delete(id); err != nil {
		response.FailWithMessage("删除 Agent 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("success", ctx)
}

// Check 检查 Agent 连通性
// @Summary 检查 Agent
// @Description 调用远程 Agent 状态接口并更新健康状态
// @Tags fleet
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/check [post]
func (h *FleetHandler) Check(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	data, err := h.service.Check(ctx.Request.Context(), id)
	if err != nil {
		response.FailWithMessage("Agent 检查失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}

// Status 获取 Agent 状态
// @Summary Agent 状态
// @Description 读取远程 Agent 集群状态
// @Tags fleet
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/status [get]
func (h *FleetHandler) Status(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	data, err := h.service.Status(ctx.Request.Context(), id)
	if err != nil {
		response.FailWithMessage("获取 Agent 状态失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}

// GameAction 控制远程游戏
// @Summary 远程游戏控制
// @Description 对 Agent 执行 start/stop/restart/startAll/stopAll
// @Tags fleet
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/game/{action} [post]
func (h *FleetHandler) GameAction(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil && ctx.Request.ContentLength > 0 {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	data, err := h.service.GameAction(ctx.Request.Context(), id, ctx.Param("action"), body.LevelName, operatorFromSession(ctx))
	if err != nil {
		response.FailWithMessage("远程操作失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}

// Console 执行远程控制台命令
// @Summary 远程控制台命令
// @Description 在 Agent 节点执行控制台命令并记录审计
// @Tags fleet
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/command [post]
func (h *FleetHandler) Console(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
		Command   string `json:"command"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	data, err := h.service.Console(ctx.Request.Context(), id, body.LevelName, body.Command, operatorFromSession(ctx))
	if err != nil {
		response.FailWithMessage("远程控制台命令失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}

// ListBackups 获取远程备份列表
// @Summary 远程备份列表
// @Description 获取 Agent 节点备份文件列表
// @Tags fleet
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/backups [get]
func (h *FleetHandler) ListBackups(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	data, err := h.service.ListBackups(ctx.Request.Context(), id)
	if err != nil {
		response.FailWithMessage("获取远程备份列表失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}

// CreateBackup 创建远程备份
// @Summary 创建远程备份
// @Description 在 Agent 节点创建存档备份
// @Tags fleet
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/backups [post]
func (h *FleetHandler) CreateBackup(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	var body struct {
		BackupName string `json:"backupName"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil && ctx.Request.ContentLength > 0 {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	data, err := h.service.CreateBackup(ctx.Request.Context(), id, body.BackupName)
	if err != nil {
		response.FailWithMessage("创建远程备份失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}

// RestoreBackup 恢复远程备份
// @Summary 恢复远程备份
// @Description 在 Agent 节点恢复指定备份
// @Tags fleet
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/fleet/agents/{id}/backups/restore [post]
func (h *FleetHandler) RestoreBackup(ctx *gin.Context) {
	id, ok := parseFleetID(ctx)
	if !ok {
		return
	}
	var body struct {
		BackupName string `json:"backupName"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	data, err := h.service.RestoreBackup(ctx.Request.Context(), id, body.BackupName)
	if err != nil {
		response.FailWithMessage("恢复远程备份失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(data, ctx)
}
