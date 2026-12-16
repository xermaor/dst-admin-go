package handler

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/dstMap"

	"github.com/gin-gonic/gin"
)

// V2MapHandler exposes v2 world map status, render and image endpoints.
type V2MapHandler struct {
	svc *dstMap.Service
}

// NewV2MapHandler constructs a V2MapHandler.
func NewV2MapHandler(svc *dstMap.Service) *V2MapHandler {
	return &V2MapHandler{svc: svc}
}

// RegisterProtected mounts authenticated world map routes.
func (h *V2MapHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/worlds/:uuid/map", h.Status)
	p.POST("/worlds/:uuid/map/render", h.Render)
	p.GET("/worlds/:uuid/map/image", h.Image)
}

func (h *V2MapHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Fail(c, apperrors.Internal("地图服务未初始化", nil))
		return false
	}
	return true
}

func mapFail(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	response.Fail(c, apperrors.Internal("地图操作失败", err))
}

// Status returns the cached map state and the latest save metadata.
func (h *V2MapHandler) Status(c *gin.Context) {
	if !h.available(c) {
		return
	}
	c.Header("Cache-Control", "no-store")
	status, err := h.svc.GetStatus(c.Request.Context(), c.Param("uuid"))
	if err != nil {
		mapFail(c, err)
		return
	}
	response.OK(c, status)
}

// Render queues an async map render job for the world.
func (h *V2MapHandler) Render(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body struct {
		Force bool `json:"force"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	job, err := h.svc.Render(
		c.Request.Context(),
		c.Param("uuid"),
		body.Force,
		v2Actor(c),
		v2RequestID(c),
	)
	if err != nil {
		mapFail(c, err)
		return
	}
	response.Accepted(c, gin.H{
		"jobId": job.ID,
		"job":   jobs.JobDTO(job),
	})
}

// Image streams the cached PNG map image.
func (h *V2MapHandler) Image(c *gin.Context) {
	if !h.available(c) {
		return
	}
	path, err := h.svc.ImagePath(c.Request.Context(), c.Param("uuid"))
	if err != nil {
		mapFail(c, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "地图尚未生成"))
			return
		}
		response.Fail(c, apperrors.Internal("读取地图图片失败", err))
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		response.Fail(c, apperrors.Internal("读取地图图片失败", err))
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", fmt.Sprintf("inline; filename=\"dst_map_%s.png\"", c.Param("uuid")))
	c.DataFromReader(http.StatusOK, info.Size(), "image/png", file, nil)
}
