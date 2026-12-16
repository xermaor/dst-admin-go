package handler

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"dst-admin-go/internal/luajit"
	pkgcontext "dst-admin-go/internal/pkg/context"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"

	"github.com/gin-gonic/gin"
)

// V2LuaJitHandler exposes the v2 LuaJIT2 installation and runtime-mode API.
type V2LuaJitHandler struct {
	svc *luajit.Service
}

// NewV2LuaJitHandler constructs a V2LuaJitHandler.
func NewV2LuaJitHandler(svc *luajit.Service) *V2LuaJitHandler {
	return &V2LuaJitHandler{svc: svc}
}

// RegisterProtected mounts authenticated LuaJIT routes.
func (h *V2LuaJitHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/luajit/catalog", h.Catalog)
	p.GET("/luajit/status", h.Status)
	p.GET("/luajit/releases", h.Releases)
	p.POST("/luajit/packages", h.UploadPackage)
	p.POST("/luajit/actions/download", h.Download)
	p.POST("/luajit/actions/install", h.Install)
	p.POST("/luajit/actions/uninstall", h.Uninstall)
	p.POST("/luajit/actions/rollback", h.Rollback)
	p.PUT("/luajit/mode", h.Mode)
	p.GET("/luajit/relay/:releaseId", h.Relay)
}

func luaJitActor(c *gin.Context) string {
	if user := platformauth.GetUser(c); user != "" {
		return user
	}
	return "admin"
}

func luaJitRequestID(c *gin.Context) string {
	if id := pkgcontext.GetRequestID(c); id != "" {
		return id
	}
	return c.GetString("request_id")
}

func luaJitQueryBool(c *gin.Context, key string) bool {
	value := strings.ToLower(strings.TrimSpace(c.Query(key)))
	return value == "true" || value == "1"
}

func requireLuaJitIdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func luaJitErrorDetail(err error) string {
	msg := strings.TrimSpace(err.Error())
	prefixes := []string{
		luajit.ErrRunning.Error() + ": ",
		luajit.ErrLeaseBusy.Error() + ": ",
		luajit.ErrUnsupported.Error() + ": ",
		luajit.ErrInvalidPackage.Error() + ": ",
		luajit.ErrDependencyMissing.Error() + ": ",
		luajit.ErrThirdPartyLauncher.Error() + ": ",
		luajit.ErrNotFound.Error() + ": ",
		luajit.ErrNotCached.Error() + ": ",
		luajit.ErrBundledUnavailable.Error() + ": ",
	}
	for {
		changed := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(msg, prefix) {
				msg = strings.TrimSpace(strings.TrimPrefix(msg, prefix))
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return msg
}

func dependencyMissingList(err error) []string {
	detail := luaJitErrorDetail(err)
	if detail == "" {
		return []string{}
	}
	parts := strings.Split(detail, ",")
	missing := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			missing = append(missing, trimmed)
		}
	}
	if len(missing) == 0 {
		return []string{detail}
	}
	return missing
}

func luaJitFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	detail := luaJitErrorDetail(err)
	switch {
	case luajit.IsRunning(err):
		if detail == "" {
			detail = "世界正在运行，无法执行 LuaJIT 操作"
		}
		response.Fail(c, apperrors.New(http.StatusConflict, apperrors.ERR_GAME_RUNNING, detail))
	case luajit.IsLeaseBusy(err):
		if detail == "" {
			detail = "LuaJIT 操作正在进行中"
		}
		response.Fail(c, apperrors.Conflict(apperrors.ERR_LEASE_BUSY, detail))
	case luajit.IsUnsupported(err):
		if detail == "" {
			detail = "当前环境不支持 LuaJIT2"
		}
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_LUAJIT_UNSUPPORTED, detail))
	case luajit.IsDependencyMissing(err):
		response.Fail(c, apperrors.WithDetails(
			apperrors.Unprocessable(apperrors.ERR_INVALID_PACKAGE, "LuaJIT2 安装包缺少运行库依赖"),
			gin.H{"missing": dependencyMissingList(err)},
		))
	case luajit.IsInvalidPackage(err), luajit.IsNotCached(err), luajit.IsBundledUnavailable(err):
		if detail == "" {
			detail = "LuaJIT2 安装包无效"
		}
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_INVALID_PACKAGE, detail))
	case luajit.IsThirdPartyLauncher(err):
		if detail == "" {
			detail = "检测到第三方启动器，请先恢复原版启动入口"
		}
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_LUAJIT_UNSUPPORTED, detail))
	case luajit.IsNotFound(err):
		if detail == "" {
			detail = "LuaJIT2 资源不存在"
		}
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, detail))
	default:
		response.Fail(c, apperrors.Internal("LuaJIT 操作失败", err))
	}
}

func (h *V2LuaJitHandler) Catalog(c *gin.Context) {
	refresh := luaJitQueryBool(c, "refreshUpstream") || luaJitQueryBool(c, "refresh")
	dto, err := h.svc.Catalog(c.Request.Context(), refresh)
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.OK(c, dto)
}

func (h *V2LuaJitHandler) Status(c *gin.Context) {
	refresh := luaJitQueryBool(c, "refreshUpstream")
	dto, err := h.svc.Status(c.Request.Context(), refresh)
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.OK(c, dto)
}

func (h *V2LuaJitHandler) Releases(c *gin.Context) {
	refresh := luaJitQueryBool(c, "refresh")
	catalog, err := h.svc.Catalog(c.Request.Context(), refresh)
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.OK(c, gin.H{
		"releases":      catalog.Releases,
		"recommendedId": catalog.RecommendedID,
		"cached":        catalog.Cached,
		"warning":       catalog.Warning,
	})
}

func (h *V2LuaJitHandler) UploadPackage(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, luajit.MaxArchiveBytes+(1<<20))
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_INVALID_PACKAGE, "无法读取上传文件，ZIP 包不能超过 256 MiB"))
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	files := c.Request.MultipartForm.File["file"]
	if len(files) != 1 || len(c.Request.MultipartForm.File) != 1 {
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_INVALID_PACKAGE, "只允许上传一个 ZIP 文件"))
		return
	}
	fileHeader := files[0]
	if strings.Contains(fileHeader.Filename, "..") ||
		strings.ContainsAny(fileHeader.Filename, "/\\:") ||
		!strings.EqualFold(filepath.Ext(fileHeader.Filename), ".zip") {
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_INVALID_PACKAGE, "只允许上传 .zip 文件"))
		return
	}
	expectedSHA := strings.TrimSpace(c.Query("sha256"))
	if expectedSHA == "" {
		expectedSHA = strings.TrimSpace(c.Query("expectedSha"))
	}
	if expectedSHA == "" {
		expectedSHA = strings.TrimSpace(c.GetHeader("X-Content-SHA256"))
	}
	f, err := fileHeader.Open()
	if err != nil {
		response.Fail(c, apperrors.Internal("打开上传文件失败", err))
		return
	}
	defer f.Close()
	release, err := h.svc.UploadPackage(c.Request.Context(), f, expectedSHA)
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.Created(c, release)
}

func (h *V2LuaJitHandler) Download(c *gin.Context) {
	if !requireLuaJitIdempotencyKey(c) {
		return
	}
	var body struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	job, err := h.svc.ImportURL(c.Request.Context(), body.URL, body.SHA256, luaJitActor(c), luaJitRequestID(c))
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2LuaJitHandler) Install(c *gin.Context) {
	if !requireLuaJitIdempotencyKey(c) {
		return
	}
	var body struct {
		ReleaseID string `json:"releaseId"`
		Source    string `json:"source"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	job, err := h.svc.Install(c.Request.Context(), body.ReleaseID, body.Source, luaJitActor(c), luaJitRequestID(c))
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2LuaJitHandler) Uninstall(c *gin.Context) {
	if !requireLuaJitIdempotencyKey(c) {
		return
	}
	job, err := h.svc.Uninstall(c.Request.Context(), luaJitActor(c), luaJitRequestID(c))
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2LuaJitHandler) Rollback(c *gin.Context) {
	if !requireLuaJitIdempotencyKey(c) {
		return
	}
	job, err := h.svc.Rollback(c.Request.Context(), luaJitActor(c), luaJitRequestID(c))
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}

func (h *V2LuaJitHandler) Mode(c *gin.Context) {
	if !requireLuaJitIdempotencyKey(c) {
		return
	}
	var body struct {
		WorldUUID string `json:"worldUuid"`
		Mode      string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	result, err := h.svc.Mode(c.Request.Context(), body.WorldUUID, body.Mode)
	if err != nil {
		luaJitFail(c, err)
		return
	}
	response.OK(c, result)
}

func (h *V2LuaJitHandler) Relay(c *gin.Context) {
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		response.Fail(c, apperrors.Unauthorized("缺少有效的传包凭据"))
		return
	}
	token := strings.TrimSpace(parts[1])
	rc, rel, err := h.svc.OpenRelay(token, c.Param("releaseId"))
	if err != nil {
		switch {
		case errors.Is(err, luajit.ErrRelayToken):
			response.Fail(c, apperrors.Unauthorized("传包凭据无效或已过期"))
		case errors.Is(err, luajit.ErrNotCached):
			response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "安装包不在缓存中"))
		default:
			luaJitFail(c, err)
		}
		return
	}
	defer rc.Close()
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", "attachment; filename=\""+rel.ID+".zip\"")
	if rel.Size > 0 {
		c.Header("Content-Length", strconv.FormatInt(rel.Size, 10))
	}
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}
