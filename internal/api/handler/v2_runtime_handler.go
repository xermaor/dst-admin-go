package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dst-admin-go/internal/api/middleware"
	pkgcontext "dst-admin-go/internal/pkg/context"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	serviceruntime "dst-admin-go/internal/service/runtime"

	"github.com/gin-gonic/gin"
)

const (
	consoleRateLimit  = 30
	consoleRateWindow = time.Minute
	sseHeartbeat      = 15 * time.Second
	maxLogQueryLines  = 5000
)

// V2RuntimeHandler exposes runtime status, console and world-log endpoints.
type V2RuntimeHandler struct {
	svc         *serviceruntime.Service
	consoleRate gin.HandlerFunc
}

// NewV2RuntimeHandler constructs a V2RuntimeHandler.
func NewV2RuntimeHandler(svc *serviceruntime.Service) *V2RuntimeHandler {
	limiter := middleware.NewRateLimiter(consoleRateLimit, consoleRateWindow)
	return &V2RuntimeHandler{
		svc: svc,
		consoleRate: limiter.Middleware(func(c *gin.Context) string {
			return c.ClientIP() + "|" + platformauth.GetUser(c)
		}),
	}
}

// RegisterProtected mounts authenticated runtime and world-log routes.
func (h *V2RuntimeHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/runtime/targets", h.Targets)
	p.GET("/runtime/status", h.Status)
	p.GET("/worlds/:uuid/logs", h.Logs)
	p.GET("/worlds/:uuid/logs/stream", h.StreamLogs)
	p.GET("/worlds/:uuid/logs/download", h.DownloadLog)
	p.POST("/worlds/:uuid/console", h.consoleRate, h.Console)
	if h.svc != nil && h.svc.CanGameUpdate() {
		p.POST("/runtime/game-update", h.GameUpdate)
	}
}

func (h *V2RuntimeHandler) Targets(c *gin.Context) {
	targets, err := h.svc.Targets(c.Request.Context())
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, gin.H{"items": targets})
}

func (h *V2RuntimeHandler) Status(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	status, err := h.svc.Status(c.Request.Context())
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, status)
}

func parseLogLinesQuery(c *gin.Context, fallback int) (int, bool) {
	raw, ok := c.GetQuery("lines")
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "lines 必须为正整数"))
		return 0, false
	}
	if n > maxLogQueryLines {
		n = maxLogQueryLines
	}
	return n, true
}

func (h *V2RuntimeHandler) Logs(c *gin.Context) {
	lines, ok := parseLogLinesQuery(c, 500)
	if !ok {
		return
	}
	tail, err := h.svc.Logs(c.Request.Context(), c.Param("uuid"), lines)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, tail)
}

func (h *V2RuntimeHandler) DownloadLog(c *gin.Context) {
	levelName, path, err := h.svc.LogFile(c.Request.Context(), c.Param("uuid"))
	if err != nil {
		response.Fail(c, err)
		return
	}
	filename := "server_log.txt"
	if levelName != "" {
		filename = levelName + "_server_log.txt"
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.Header("Cache-Control", "no-store")
	c.File(path)
}

func writeSSEEvent(c *gin.Context, event string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if event != "" {
		if _, err := fmt.Fprintf(c.Writer, "event: %s\n", event); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

func (h *V2RuntimeHandler) StreamLogs(c *gin.Context) {
	lines, ok := parseLogLinesQuery(c, 200)
	if !ok {
		return
	}
	uuid := c.Param("uuid")
	ctx := c.Request.Context()
	if _, _, err := h.svc.LogFile(ctx, uuid); err != nil {
		response.Fail(c, err)
		return
	}
	if _, ok := c.Writer.(http.Flusher); !ok {
		response.Fail(c, apperrors.Internal("当前连接不支持流式响应", nil))
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	c.Writer.WriteHeaderNow()
	c.Writer.Flush()

	type streamEvent struct {
		name    string
		payload any
	}
	eventsCh := make(chan streamEvent, 256)
	errCh := make(chan error, 1)
	sendEvent := func(ev streamEvent) error {
		select {
		case eventsCh <- ev:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	go func() {
		errCh <- h.svc.FollowLogsWithSnapshot(ctx, uuid, lines, func(snapshot serviceruntime.LogTailDTO) error {
			return sendEvent(streamEvent{name: "snapshot", payload: snapshot})
		}, func(line string) error {
			return sendEvent(streamEvent{name: "log", payload: gin.H{"line": line}})
		})
	}()

	heartbeat := time.NewTicker(sseHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-eventsCh:
			if err := writeSSEEvent(c, ev.name, ev.payload); err != nil {
				return
			}
		case err := <-errCh:
			if err != nil && ctx.Err() == nil {
				_ = writeSSEEvent(c, "error", gin.H{"message": err.Error()})
			}
			return
		case <-heartbeat.C:
			if _, err := c.Writer.WriteString(": ping\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

func requireRuntimeIdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或非法的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func (h *V2RuntimeHandler) Console(c *gin.Context) {
	if !requireRuntimeIdempotencyKey(c) {
		return
	}
	var body struct {
		Command string `json:"command"`
		Confirm bool   `json:"confirm"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	if !body.Confirm {
		response.Fail(c, apperrors.Unprocessable(apperrors.ERR_CONFIRM_REQUIRED, "控制台命令需要 confirm=true 确认"))
		return
	}
	actor := platformauth.GetUser(c)
	if actor == "" {
		actor = "unknown"
	}
	result, err := h.svc.Console(c.Request.Context(), c.Param("uuid"), body.Command, actor, pkgcontext.GetRequestID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, result)
}

func (h *V2RuntimeHandler) GameUpdate(c *gin.Context) {
	if !requireRuntimeIdempotencyKey(c) {
		return
	}
	if h.svc == nil || !h.svc.CanGameUpdate() {
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "游戏更新未启用"))
		return
	}
	actor := platformauth.GetUser(c)
	if actor == "" {
		actor = "unknown"
	}
	job, err := h.svc.GameUpdate(c.Request.Context(), actor, pkgcontext.GetRequestID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Accepted(c, gin.H{"jobId": job.ID, "job": jobs.JobDTO(job)})
}
