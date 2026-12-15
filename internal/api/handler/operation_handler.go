package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/operation"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

type OperationHandler struct {
	jobs *operation.JobService
}

func NewOperationHandler(jobs *operation.JobService) *OperationHandler {
	return &OperationHandler{jobs: jobs}
}

func (h *OperationHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/operations/jobs", h.List)
	router.GET("/api/operations/jobs/:id", h.Get)
}

// List 获取操作任务列表
// @Summary 获取操作任务列表
// @Description 获取最近的操作任务与进度
// @Tags operation
// @Produce json
// @Param limit query int false "返回数量，默认 50，最大 200"
// @Success 200 {object} response.Response{data=[]model.OperationJob}
// @Router /api/operations/jobs [get]
func (h *OperationHandler) List(ctx *gin.Context) {
	limit, _ := strconv.Atoi(ctx.DefaultQuery("limit", "50"))
	jobs, err := h.jobs.List(limit)
	if err != nil {
		response.FailWithMessage("获取任务列表失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(jobs, ctx)
}

// Get 获取操作任务详情
// @Summary 获取操作任务详情
// @Description 获取单个操作任务的状态与进度
// @Tags operation
// @Produce json
// @Param id path int true "任务 ID"
// @Success 200 {object} response.Response{data=model.OperationJob}
// @Router /api/operations/jobs/{id} [get]
func (h *OperationHandler) Get(ctx *gin.Context) {
	id, err := strconv.ParseUint(ctx.Param("id"), 10, 64)
	if err != nil || id == 0 {
		response.FailWithCode(http.StatusBadRequest, "无效的任务 ID", ctx)
		return
	}
	job, err := h.jobs.Get(uint(id))
	if err != nil {
		response.FailWithCode(http.StatusNotFound, "任务不存在", ctx)
		return
	}
	response.OkWithData(job, ctx)
}
