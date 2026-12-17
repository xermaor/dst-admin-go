package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/workbench"

	"github.com/gin-gonic/gin"
)

// V2WorkbenchHandler exposes the external prefab catalog, artwork and sync
// status used by the panel's item and entity pickers.
type V2WorkbenchHandler struct {
	svc *workbench.Service
}

// NewV2WorkbenchHandler constructs a V2WorkbenchHandler.
func NewV2WorkbenchHandler(svc *workbench.Service) *V2WorkbenchHandler {
	return &V2WorkbenchHandler{svc: svc}
}

// RegisterProtected mounts authenticated workbench catalog routes.
func (h *V2WorkbenchHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/workbench/catalog", h.Catalog)
	p.GET("/workbench/artwork/:prefab", h.Artwork)
	p.GET("/workbench/pack", h.PackStatus)
	p.POST("/workbench/pack/sync", h.SyncPack)
}

func (h *V2WorkbenchHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Fail(c, apperrors.Internal("物品目录服务未初始化", nil))
		return false
	}
	return true
}

// Catalog returns the full prefab catalog of the active external pack.
func (h *V2WorkbenchHandler) Catalog(c *gin.Context) {
	if !h.available(c) {
		return
	}
	catalog, err := h.svc.Catalog()
	if err != nil {
		response.Fail(c, apperrors.Internal("加载物品目录失败", err))
		return
	}
	response.OK(c, catalog)
}

// PackStatus returns the external pack metadata and sync state.
func (h *V2WorkbenchHandler) PackStatus(c *gin.Context) {
	if !h.available(c) {
		return
	}
	response.OK(c, h.svc.Status())
}

// SyncPack checks the configured DST installation and rebuilds the pack.
func (h *V2WorkbenchHandler) SyncPack(c *gin.Context) {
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
	status, err := h.svc.Sync(c.Request.Context(), "", body.Force)
	if err != nil {
		response.Fail(c, apperrors.Internal("同步物品资源包失败", err))
		return
	}
	response.OK(c, status)
}

// Artwork streams a prefab icon from the active external pack.
func (h *V2WorkbenchHandler) Artwork(c *gin.Context) {
	if !h.available(c) {
		return
	}
	art, ok, err := h.svc.Artwork(strings.TrimSpace(c.Param("prefab")))
	if err != nil {
		response.Fail(c, apperrors.Internal("读取物品图片失败", err))
		return
	}
	if !ok {
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "物品图片不存在"))
		return
	}
	etag := `"` + art.ETag + `"`
	c.Header("ETag", etag)
	if ifNoneMatch := c.GetHeader("If-None-Match"); ifNoneMatch != "" && strings.Contains(ifNoneMatch, etag) {
		c.Status(http.StatusNotModified)
		return
	}
	contentType := art.ContentType
	if contentType == "" {
		contentType = "image/png"
	}
	c.Data(http.StatusOK, contentType, art.Data)
}
