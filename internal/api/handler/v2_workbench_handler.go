package handler

import (
	"net/http"
	"strings"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/workbench"

	"github.com/gin-gonic/gin"
)

// V2WorkbenchHandler exposes the embedded prefab catalog and artwork used by
// the panel's item and entity pickers.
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
}

func (h *V2WorkbenchHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Fail(c, apperrors.Internal("物品目录服务未初始化", nil))
		return false
	}
	return true
}

// Catalog returns the full prefab catalog.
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

// Artwork streams a prefab icon as WebP.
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
	c.Data(http.StatusOK, "image/webp", art.Data)
}
