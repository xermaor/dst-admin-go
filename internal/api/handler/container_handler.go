package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/container"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

type ContainerHandler struct {
	runtime *container.Runtime
}

func NewContainerHandler(runtime *container.Runtime) *ContainerHandler {
	return &ContainerHandler{runtime: runtime}
}

func (h *ContainerHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/container/status", h.Status)
	router.GET("/api/container/logs", h.Logs)
	router.POST("/api/container/game/:action", h.Action)
}

// Status 获取容器运行时状态
// @Summary 容器运行时状态
// @Description 返回 Docker 引擎版本及当前集群的托管容器列表
// @Tags container
// @Produce json
// @Success 200 {object} response.Response{data=container.Status}
// @Router /api/container/status [get]
func (h *ContainerHandler) Status(ctx *gin.Context) {
	status := h.runtime.Status(ctx.Request.Context(), context.GetClusterName(ctx))
	response.OkWithData(status, ctx)
}

// Logs 获取容器日志
// @Summary 容器日志
// @Description 获取当前集群指定世界容器的末尾日志
// @Tags container
// @Produce json
// @Param levelName query string true "世界 UUID"
// @Param tail query int false "日志行数，默认 100，最大 1000"
// @Success 200 {object} response.Response{data=string}
// @Router /api/container/logs [get]
func (h *ContainerHandler) Logs(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}
	tail, _ := strconv.Atoi(ctx.DefaultQuery("tail", "100"))
	logs, err := h.runtime.Logs(ctx.Request.Context(), context.GetClusterName(ctx), levelName, tail)
	if err != nil {
		response.FailWithMessage("读取容器日志失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(logs, ctx)
}

// Action 控制容器世界
// @Summary 容器世界控制
// @Description 对当前集群指定世界的容器执行 start/stop/restart
// @Tags container
// @Accept json
// @Produce json
// @Param action path string true "start/stop/restart"
// @Success 200 {object} response.Response
// @Router /api/container/game/{action} [post]
func (h *ContainerHandler) Action(ctx *gin.Context) {
	action := ctx.Param("action")
	if action != "start" && action != "stop" && action != "restart" {
		response.FailWithCode(http.StatusBadRequest, "不支持的操作: "+action, ctx)
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	if !validateLevelName(ctx, body.LevelName) {
		return
	}
	clusterName := context.GetClusterName(ctx)
	var err error
	switch action {
	case "start":
		err = h.runtime.Start(ctx.Request.Context(), clusterName, body.LevelName)
	case "stop":
		err = h.runtime.Stop(ctx.Request.Context(), clusterName, body.LevelName)
	case "restart":
		err = h.runtime.Restart(ctx.Request.Context(), clusterName, body.LevelName)
	}
	if err != nil {
		response.FailWithMessage("容器操作失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("success", ctx)
}
