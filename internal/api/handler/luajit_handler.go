package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/luajit"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

type LuaJitHandler struct {
	service *luajit.Service
}

func NewLuaJitHandler(service *luajit.Service) *LuaJitHandler {
	return &LuaJitHandler{service: service}
}

func (h *LuaJitHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/luajit/status", h.Status)
	router.GET("/api/luajit/releases", h.Releases)
	router.POST("/api/luajit/install", h.Install)
	router.POST("/api/luajit/install-url", h.InstallFromURL)
	router.POST("/api/luajit/releases/:id/install", h.InstallFromCatalog)
	router.PUT("/api/luajit/mode", h.SetMode)
	router.DELETE("/api/luajit", h.Uninstall)
}

// Status 获取 LuaJIT 安装状态
// @Summary LuaJIT 状态
// @Description 获取当前集群 DST 安装目录的 LuaJIT 运行文件状态
// @Tags luajit
// @Produce json
// @Success 200 {object} response.Response{data=luajit.Status}
// @Router /api/luajit/status [get]
func (h *LuaJitHandler) Status(ctx *gin.Context) {
	status, err := h.service.Status(context.GetClusterName(ctx))
	if err != nil {
		response.FailWithMessage("获取 LuaJIT 状态失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(status, ctx)
}

// Install 安装 LuaJIT2 运行文件
// @Summary 安装 LuaJIT2
// @Description 上传包含 dontstarve_dedicated_server_nullrenderer_x64_luajit 的 ZIP，校验后安装到 bin64 并保留备份
// @Tags luajit
// @Accept multipart/form-data
// @Produce json
// @Success 200 {object} response.Response{data=luajit.Status}
// @Router /api/luajit/install [post]
func (h *LuaJitHandler) Install(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, luajit.MaxUploadSize+(1<<20))
	if err := ctx.Request.ParseMultipartForm(1 << 20); err != nil {
		response.FailWithCode(http.StatusBadRequest, "无法读取上传文件，ZIP 包不能超过 256 MiB", ctx)
		return
	}
	defer ctx.Request.MultipartForm.RemoveAll()
	files := ctx.Request.MultipartForm.File["file"]
	if len(files) != 1 || len(ctx.Request.MultipartForm.File) != 1 {
		response.FailWithCode(http.StatusBadRequest, "只允许上传一个 ZIP 文件", ctx)
		return
	}
	file := files[0]
	if strings.Contains(file.Filename, "..") || strings.ContainsAny(file.Filename, "/\\:") || !strings.EqualFold(filepath.Ext(file.Filename), ".zip") {
		response.FailWithCode(http.StatusBadRequest, "只允许上传 .zip 文件", ctx)
		return
	}
	f, err := file.Open()
	if err != nil {
		response.FailWithMessage("打开上传文件失败: "+err.Error(), ctx)
		return
	}
	defer f.Close()
	status, err := h.service.Install(context.GetClusterName(ctx), f, file.Size)
	if err != nil {
		response.FailWithMessage("安装 LuaJIT 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(status, ctx)
}

// Releases 列出 LuaJIT 可用发布项
// @Summary LuaJIT 发布列表
// @Description 返回配置的上游清单与本地缓存包
// @Tags luajit
// @Produce json
// @Param refresh query bool false "是否强制刷新上游清单"
// @Success 200 {object} response.Response{data=[]luajit.Release}
// @Router /api/luajit/releases [get]
func (h *LuaJitHandler) Releases(ctx *gin.Context) {
	refresh := ctx.Query("refresh") == "true" || ctx.Query("refresh") == "1"
	list, err := h.service.ListReleases(ctx.Request.Context(), refresh)
	if err != nil {
		response.FailWithMessage("获取 LuaJIT 发布列表失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(list, ctx)
}

// InstallFromCatalog 从发布目录安装 LuaJIT2
// @Summary 从目录安装 LuaJIT2
// @Description 根据发布项 ID 从本地缓存或 HTTPS 清单下载并安装 LuaJIT2
// @Tags luajit
// @Produce json
// @Param id path string true "发布项 ID"
// @Success 200 {object} response.Response{data=luajit.Status}
// @Router /api/luajit/releases/{id}/install [post]
func (h *LuaJitHandler) InstallFromCatalog(ctx *gin.Context) {
	status, err := h.service.InstallFromCatalog(ctx.Request.Context(), context.GetClusterName(ctx), ctx.Param("id"))
	if err != nil {
		response.FailWithMessage("安装 LuaJIT 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(status, ctx)
}

// InstallFromURL 通过 HTTPS URL 安装 LuaJIT2
// @Summary 下载并安装 LuaJIT2
// @Description 从 HTTPS 地址下载 ZIP，校验 SHA-256 后安装
// @Tags luajit
// @Accept json
// @Produce json
// @Param body body object true "url 与 sha256"
// @Success 200 {object} response.Response{data=luajit.Status}
// @Router /api/luajit/install-url [post]
func (h *LuaJitHandler) InstallFromURL(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 8<<10)
	var body struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	status, err := h.service.InstallFromURL(context.GetClusterName(ctx), body.URL, body.SHA256)
	if err != nil {
		response.FailWithMessage("安装 LuaJIT 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(status, ctx)
}

// SetMode 切换启动模式
// @Summary 切换 Lua 运行模式
// @Description 在原始 Game Lua 与 LuaJIT 启动模式间切换（保留性能补丁标记）
// @Tags luajit
// @Accept json
// @Produce json
// @Param body body object true "mode: game 或 luajit"
// @Success 200 {object} response.Response{data=luajit.Status}
// @Router /api/luajit/mode [put]
func (h *LuaJitHandler) SetMode(ctx *gin.Context) {
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 4096)
	var body struct {
		Mode string `json:"mode"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	status, err := h.service.SetMode(context.GetClusterName(ctx), body.Mode)
	if err != nil {
		response.FailWithMessage("切换 Lua 运行模式失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(status, ctx)
}

// Uninstall 卸载 LuaJIT2 运行文件
// @Summary 卸载 LuaJIT2
// @Description 删除已安装的 LuaJIT 文件并恢复安装前备份
// @Tags luajit
// @Produce json
// @Success 200 {object} response.Response{data=luajit.Status}
// @Router /api/luajit [delete]
func (h *LuaJitHandler) Uninstall(ctx *gin.Context) {
	status, err := h.service.Uninstall(context.GetClusterName(ctx))
	if err != nil {
		response.FailWithMessage("卸载 LuaJIT 失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(status, ctx)
}
