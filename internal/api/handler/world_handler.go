package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/world"
	"strconv"

	"github.com/gin-gonic/gin"
)

type WorldHandler struct {
	service *world.Service
}

func NewWorldHandler(service *world.Service) *WorldHandler {
	return &WorldHandler{service: service}
}

func (h *WorldHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/world/overview", h.Overview)
	router.GET("/api/world/console/records", h.ConsoleRecords)
	router.GET("/api/world/spawns", h.Spawns)
	router.GET("/api/world/connects", h.Connects)
}

// Overview 返回世界状态与近期玩家事件概览
// @Summary 世界概览
// @Description 返回世界运行状态、近期控制台记录、生成记录和连接记录
// @Tags world
// @Produce json
// @Success 200 {object} response.Response{data=world.Overview}
// @Router /api/world/overview [get]
func (h *WorldHandler) Overview(ctx *gin.Context) {
	response.OkWithData(h.service.GetOverview(context.GetClusterName(ctx)), ctx)
}

// ConsoleRecords 查询控制台审计记录
// @Summary 控制台审计记录
// @Description 查询通过面板执行的控制台命令记录
// @Tags world
// @Produce json
// @Param levelName query string false "世界 UUID"
// @Param limit query int false "返回数量"
// @Success 200 {object} response.Response{data=[]model.ConsoleRecord}
// @Router /api/world/console/records [get]
func (h *WorldHandler) ConsoleRecords(ctx *gin.Context) {
	levelName := ctx.Query("levelName")
	if levelName != "" && !validateLevelName(ctx, levelName) {
		return
	}
	limit, _ := strconv.Atoi(ctx.DefaultQuery("limit", "50"))
	records, err := h.service.ListConsole(context.GetClusterName(ctx), levelName, limit)
	if err != nil {
		response.FailWithMessage("获取控制台记录失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(records, ctx)
}

// Spawns 查询玩家角色生成记录
// @Summary 角色生成记录
// @Description 查询采集到的玩家角色生成记录
// @Tags world
// @Produce json
// @Param limit query int false "返回数量"
// @Success 200 {object} response.Response{data=[]model.Spawn}
// @Router /api/world/spawns [get]
func (h *WorldHandler) Spawns(ctx *gin.Context) {
	limit, _ := strconv.Atoi(ctx.DefaultQuery("limit", "50"))
	records, err := h.service.ListSpawns(context.GetClusterName(ctx), limit)
	if err != nil {
		response.FailWithMessage("获取生成记录失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(records, ctx)
}

// Connects 查询玩家连接记录
// @Summary 玩家连接记录
// @Description 查询采集到的玩家连接记录
// @Tags world
// @Produce json
// @Param limit query int false "返回数量"
// @Success 200 {object} response.Response{data=[]model.Connect}
// @Router /api/world/connects [get]
func (h *WorldHandler) Connects(ctx *gin.Context) {
	limit, _ := strconv.Atoi(ctx.DefaultQuery("limit", "50"))
	records, err := h.service.ListConnects(context.GetClusterName(ctx), limit)
	if err != nil {
		response.FailWithMessage("获取连接记录失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(records, ctx)
}
