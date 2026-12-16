package handler

import (
	stderrors "errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	pkgcontext "dst-admin-go/internal/pkg/context"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/container"

	"github.com/gin-gonic/gin"
)

// V2ContainerHandler exposes container runtime status, logs and controls.
type V2ContainerHandler struct {
	runtime *container.Runtime
}

// NewV2ContainerHandler constructs a V2ContainerHandler.
func NewV2ContainerHandler(runtime *container.Runtime) *V2ContainerHandler {
	return &V2ContainerHandler{runtime: runtime}
}

// RegisterProtected mounts authenticated container routes.
func (h *V2ContainerHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/container/status", h.Status)
	p.GET("/container/logs", h.Logs)
	p.POST("/container/game/:action", h.Action)
}

func (h *V2ContainerHandler) available(c *gin.Context) bool {
	if h == nil || h.runtime == nil {
		response.Fail(c, apperrors.Internal("容器运行时未初始化", nil))
		return false
	}
	return true
}

func v2ContainerRequireIdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func v2ContainerFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	msg := strings.TrimSpace(err.Error())
	switch {
	case strings.Contains(msg, "无效的"):
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, msg))
	case strings.Contains(msg, "未找到"):
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, msg))
	default:
		response.Fail(c, apperrors.New(http.StatusBadGateway, "ERR_CONTAINER_RUNTIME", msg))
	}
}

func v2ContainerCluster(c *gin.Context) (string, bool) {
	clusterName := strings.TrimSpace(pkgcontext.GetClusterName(c))
	if clusterName == "" {
		response.Fail(c, apperrors.Internal("集群上下文未初始化", nil))
		return "", false
	}
	return clusterName, true
}

func (h *V2ContainerHandler) Status(c *gin.Context) {
	if !h.available(c) {
		return
	}
	clusterName, ok := v2ContainerCluster(c)
	if !ok {
		return
	}
	status := h.runtime.Status(c.Request.Context(), clusterName)
	response.OK(c, status)
}

func (h *V2ContainerHandler) Logs(c *gin.Context) {
	if !h.available(c) {
		return
	}
	clusterName, ok := v2ContainerCluster(c)
	if !ok {
		return
	}
	levelName := strings.TrimSpace(c.Query("levelName"))
	if !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName"))
		return
	}
	tail := 100
	if raw := strings.TrimSpace(c.Query("tail")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "tail 必须为正整数"))
			return
		}
		tail = n
	}
	if tail > 1000 {
		tail = 1000
	}
	logs, err := h.runtime.Logs(c.Request.Context(), clusterName, levelName, tail)
	if err != nil {
		v2ContainerFail(c, err)
		return
	}
	response.OK(c, gin.H{
		"levelName": levelName,
		"tail":      tail,
		"logs":      logs,
	})
}

func (h *V2ContainerHandler) Action(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !v2ContainerRequireIdempotencyKey(c) {
		return
	}
	action := c.Param("action")
	if action != "start" && action != "stop" && action != "restart" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_ACTION, "不支持的操作: "+action))
		return
	}
	var body struct {
		LevelName string `json:"levelName"`
		Confirm   bool   `json:"confirm"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		if stderrors.Is(err, io.EOF) {
			body.LevelName = ""
		} else {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
			return
		}
	}
	if !body.Confirm {
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_CONFIRM_REQUIRED, "容器操作需要 confirm=true 确认"))
		return
	}
	levelName := strings.TrimSpace(body.LevelName)
	if !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName"))
		return
	}
	clusterName, ok := v2ContainerCluster(c)
	if !ok {
		return
	}
	var err error
	switch action {
	case "start":
		err = h.runtime.Start(c.Request.Context(), clusterName, levelName)
	case "stop":
		err = h.runtime.Stop(c.Request.Context(), clusterName, levelName)
	case "restart":
		err = h.runtime.Restart(c.Request.Context(), clusterName, levelName)
	}
	if err != nil {
		v2ContainerFail(c, err)
		return
	}
	response.OK(c, gin.H{
		"action":    action,
		"levelName": levelName,
		"success":   true,
	})
}
