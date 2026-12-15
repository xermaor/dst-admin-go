package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/playerinventory"
	"net/http"

	"github.com/gin-gonic/gin"
)

type PlayerInventoryHandler struct {
	service *playerinventory.Service
}

func NewPlayerInventoryHandler(service *playerinventory.Service) *PlayerInventoryHandler {
	return &PlayerInventoryHandler{service: service}
}

func (h *PlayerInventoryHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/player/inventory", h.GetInventory)
}

// GetInventory 读取玩家存档背包快照
// @Summary 玩家背包只读查询
// @Description 从最近存档快照读取装备、物品栏与容器内容，不修改存档
// @Tags player
// @Produce json
// @Param levelName query string true "世界 UUID"
// @Param kuId query string true "玩家 KU ID"
// @Param session query string false "指定存档 session ID"
// @Success 200 {object} response.Response{data=playerinventory.Result}
// @Router /api/player/inventory [get]
func (h *PlayerInventoryHandler) GetInventory(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	levelName := ctx.Query("levelName")
	kuId := ctx.Query("kuId")
	session := ctx.Query("session")
	if !validateLevelName(ctx, levelName) {
		return
	}
	if kuId == "" {
		response.FailWithCode(http.StatusBadRequest, "kuId 不能为空", ctx)
		return
	}
	levelPath, err := h.service.ResolveLevelPath(clusterName, levelName)
	if err != nil {
		response.FailWithMessage(err.Error(), ctx)
		return
	}
	result, err := h.service.ReadSave(levelPath, levelName, kuId, session)
	if err != nil {
		response.FailWithMessage("读取玩家背包失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(result, ctx)
}
