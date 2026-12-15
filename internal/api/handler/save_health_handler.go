package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/savehealth"

	"github.com/gin-gonic/gin"
)

type SaveHealthHandler struct {
	service *savehealth.Service
}

func NewSaveHealthHandler(service *savehealth.Service) *SaveHealthHandler {
	return &SaveHealthHandler{service: service}
}

func (h *SaveHealthHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/game/save/health", h.Check)
}

// Check 检查当前集群存档健康状态
// @Summary 存档健康检查
// @Description 检查 cluster.ini、token、level.json、世界目录与存档文件完整性
// @Tags save
// @Produce json
// @Success 200 {object} response.Response{data=savehealth.Report}
// @Router /api/game/save/health [get]
func (h *SaveHealthHandler) Check(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	report, err := h.service.Check(clusterName)
	if err != nil {
		response.FailWithMessage("存档健康检查失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(report, ctx)
}
