package handler

import (
	"errors"
	"strconv"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/worker"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// V2JobsHandler exposes job inspection and cancellation endpoints.
type V2JobsHandler struct {
	jobs   *jobs.Service
	runner *worker.Runner
}

// NewV2JobsHandler constructs a V2JobsHandler.
func NewV2JobsHandler(jobsSvc *jobs.Service, runner *worker.Runner) *V2JobsHandler {
	return &V2JobsHandler{jobs: jobsSvc, runner: runner}
}

// RegisterProtected mounts authenticated job routes.
func (h *V2JobsHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/jobs", h.List)
	p.GET("/jobs/:id", h.Get)
	p.POST("/jobs/:id/cancel", h.Cancel)
}

func parseJobID(c *gin.Context) (uint, bool) {
	n, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || n == 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的任务 ID"))
		return 0, false
	}
	return uint(n), true
}

func (h *V2JobsHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	pageSize, _ := strconv.Atoi(c.Query("pageSize"))
	page, pageSize = validate.Pagination(page, pageSize)

	list, total, err := h.jobs.List(c.Request.Context(), c.Query("status"), c.Query("kind"), "", page, pageSize)
	if err != nil {
		response.Fail(c, apperrors.Internal("查询任务列表失败", err))
		return
	}
	dtos := make([]map[string]any, 0, len(list))
	for i := range list {
		dtos = append(dtos, jobs.JobDTO(&list[i]))
	}
	response.Paginated(c, dtos, total, page, pageSize)
}

func (h *V2JobsHandler) Get(c *gin.Context) {
	id, ok := parseJobID(c)
	if !ok {
		return
	}
	job, err := h.jobs.Get(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "任务不存在"))
			return
		}
		response.Fail(c, apperrors.Internal("查询任务失败", err))
		return
	}
	response.OK(c, jobs.JobDTO(job))
}

func (h *V2JobsHandler) Cancel(c *gin.Context) {
	id, ok := parseJobID(c)
	if !ok {
		return
	}
	if h.runner == nil {
		response.Fail(c, apperrors.Internal("任务执行器未初始化", nil))
		return
	}
	ctx := c.Request.Context()
	current, err := h.jobs.Get(ctx, id)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "任务不存在"))
			return
		}
		response.Fail(c, apperrors.Internal("查询任务失败", err))
		return
	}
	queuedOwned := false
	switch current.Status {
	case jobs.StatusPending:
		// Queued jobs without a runner owner can be cancelled directly. Runner
		// owned queued jobs wait for the worker to release resources and ack.
		queuedOwned = h.runner.Tracks(id)
	case jobs.StatusRunning:
		if !jobs.Cancelable(current) || !h.runner.Tracks(id) {
			response.Fail(c, apperrors.New(409, "ERR_JOB_NOT_CANCELABLE", "任务已结束或不可取消"))
			return
		}
	case jobs.StatusCancelling:
		if !h.runner.Tracks(id) {
			response.Fail(c, apperrors.New(409, "ERR_JOB_NOT_CANCELABLE", "任务已结束或不可取消"))
			return
		}
	default:
		response.Fail(c, apperrors.New(409, "ERR_JOB_NOT_CANCELABLE", "任务已结束或不可取消"))
		return
	}
	var cancelErr error
	if queuedOwned {
		cancelErr = h.jobs.MarkCancelling(ctx, id)
	} else {
		cancelErr = h.jobs.Cancel(ctx, id)
	}
	if cancelErr != nil {
		switch {
		case errors.Is(cancelErr, jobs.ErrNotFound):
			response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "任务不存在"))
		case errors.Is(cancelErr, jobs.ErrNotCancelable):
			response.Fail(c, apperrors.New(409, "ERR_JOB_NOT_CANCELABLE", "任务已结束或不可取消"))
		default:
			response.Fail(c, apperrors.Internal("取消任务失败", cancelErr))
		}
		return
	}
	if h.runner.Tracks(id) {
		h.runner.Cancel(id)
	}
	job, err := h.jobs.Get(ctx, id)
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "任务不存在"))
			return
		}
		response.Fail(c, apperrors.Internal("查询任务失败", err))
		return
	}
	response.OK(c, jobs.JobDTO(job))
}
