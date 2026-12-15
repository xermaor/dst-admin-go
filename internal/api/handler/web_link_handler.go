package handler

import (
	"net/http"
	"strconv"
	"strings"

	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/webLink"

	"github.com/gin-gonic/gin"
)

type WebLinkHandler struct {
	service *webLink.Service
}

func NewWebLinkHandler(service *webLink.Service) *WebLinkHandler {
	return &WebLinkHandler{service: service}
}

func (h *WebLinkHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/web/link", h.List)
	router.POST("/api/web/link", h.Create)
	router.DELETE("/api/web/link", h.Delete)
}

func anyToString(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

// List 获取外链列表
// @Summary 获取外链列表
// @Description 获取全部外链配置
// @Tags webLink
// @Produce json
// @Success 200 {object} response.Response{data=[]model.WebLink}
// @Router /api/web/link [get]
func (h *WebLinkHandler) List(ctx *gin.Context) {
	links, err := h.service.List()
	if err != nil {
		response.FailWithMessage("获取外链列表失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(links, ctx)
}

// Create 新增外链
// @Summary 新增外链
// @Description 新增一个导航外链
// @Tags webLink
// @Accept json
// @Produce json
// @Param data body model.WebLink true "外链信息"
// @Success 200 {object} response.Response{data=model.WebLink}
// @Router /api/web/link [post]
func (h *WebLinkHandler) Create(ctx *gin.Context) {
	var payload struct {
		Title  string      `json:"title"`
		Url    string      `json:"url"`
		Width  interface{} `json:"width"`
		Height interface{} `json:"height"`
	}
	if err := ctx.ShouldBindJSON(&payload); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "参数解析失败: " + err.Error()})
		return
	}
	title := strings.TrimSpace(payload.Title)
	url := strings.TrimSpace(payload.Url)
	if title == "" || url == "" {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "title 和 url 不能为空"})
		return
	}
	link, err := h.service.Create(title, url, anyToString(payload.Width), anyToString(payload.Height))
	if err != nil {
		response.FailWithMessage("保存外链失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(link, ctx)
}

// Delete 删除外链
// @Summary 删除外链
// @Description 根据 ID 删除外链
// @Tags webLink
// @Produce json
// @Param ID query int true "外链ID"
// @Success 200 {object} response.Response
// @Router /api/web/link [delete]
func (h *WebLinkHandler) Delete(ctx *gin.Context) {
	rawID := ctx.Query("ID")
	if rawID == "" {
		rawID = ctx.Query("id")
	}
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || id == 0 {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "无效的外链 ID"})
		return
	}
	if err := h.service.Delete(uint(id)); err != nil {
		response.FailWithMessage("删除外链失败: "+err.Error(), ctx)
		return
	}
	response.OkWithMessage("删除成功", ctx)
}
