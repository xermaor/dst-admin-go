package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/playerlog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

type PlayerLogHandler struct {
	service *playerlog.Service
}

func NewPlayerLogHandler(service *playerlog.Service) *PlayerLogHandler {
	return &PlayerLogHandler{service: service}
}

func (l *PlayerLogHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/player/log", l.PlayerLogQueryPage)
	router.POST("/api/player/log/delete", l.DeletePlayerLog)
	router.POST("/api/player/log/delete/all", l.DeletePlayerLogAll)
}

// PlayerLogQueryPage 生成 swagger 文档注释
// @Summary 分页查询玩家日志
// @Description 分页查询玩家日志
// @Tags playerLog
// @Param name query string false "玩家名称"
// @Param kuId query string false "KuId"
// @Param steamId query string false "SteamId"
// @Param role query string false "角色"
// @Param action query string false "操作"
// @Param ip query string false "IP地址"
// @Param page query int false "页码" default(1)
// @Param size query int false "每页数量" default(10)
// @Success 200 {object} response.Response
// @Router /api/player/log [get]
func (l *PlayerLogHandler) PlayerLogQueryPage(ctx *gin.Context) {
	page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(ctx.DefaultQuery("size", "10"))
	filter := playerlog.Filter{
		Name:    ctx.Query("name"),
		KuID:    ctx.Query("kuId"),
		SteamID: ctx.Query("steamId"),
		Role:    ctx.Query("role"),
		Action:  ctx.Query("action"),
		IP:      ctx.Query("ip"),
	}
	result, err := l.service.QueryPage(filter, page, size)
	if err != nil {
		response.FailWithMessage("查询玩家日志失败: "+err.Error(), ctx)
		return
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "success",
		Data: response.Page{
			Data:       result.Data,
			Page:       result.Page,
			Size:       result.Size,
			Total:      result.Total,
			TotalPages: result.TotalPages,
		},
	})
}

// DeletePlayerLog 删除玩家日志
// @Summary 删除玩家日志
// @Description 删除玩家日志
// @Tags playerLog
// @Param ids body []int64 true "ID列表"
// @Success 200 {object} response.Response
// @Router /api/player/log/delete [post]
func (l *PlayerLogHandler) DeletePlayerLog(ctx *gin.Context) {
	var payload struct {
		Ids []int64 `json:"ids"`
	}
	if err := ctx.ShouldBindJSON(&payload); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "参数解析失败: " + err.Error()})
		return
	}
	if len(payload.Ids) == 0 {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "ids 不能为空"})
		return
	}
	if err := l.service.DeleteIDs(payload.Ids); err != nil {
		response.FailWithMessage("删除玩家日志失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("success", ctx)
}

// DeletePlayerLogAll 删除所有玩家日志
// @Summary 删除所有玩家日志
// @Description 删除所有玩家
// @Tags playerLog
// @Success 200 {object} response.Response
// @Router /api/player/log/delete/all [post]
func (l *PlayerLogHandler) DeletePlayerLogAll(ctx *gin.Context) {
	if err := l.service.DeleteAll(); err != nil {
		response.FailWithMessage("删除玩家日志失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("success", ctx)
}
