package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/monitor"

	"github.com/gin-gonic/gin"
)

const (
	monitorHeartbeatInterval = 15 * time.Second
	monitorRetryMillis       = 3000
)

var monitorDefaultTopics = []string{"world", "players", "player", "event", "job", "luajit", "alerts", "system"}

// V2MonitorHandler exposes monitor snapshot, alerts and SSE stream endpoints.
type V2MonitorHandler struct {
	svc *monitor.Service
}

// NewV2MonitorHandler constructs a V2MonitorHandler.
func NewV2MonitorHandler(svc *monitor.Service) *V2MonitorHandler {
	return &V2MonitorHandler{svc: svc}
}

// RegisterProtected mounts authenticated monitor routes.
func (h *V2MonitorHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/monitor/stream", h.Stream)
	p.GET("/monitor/snapshot", h.Snapshot)
	p.GET("/monitor/alerts", h.Alerts)
}

func (h *V2MonitorHandler) available(c *gin.Context) bool {
	if h.svc == nil || h.svc.Hub() == nil {
		response.Fail(c, apperrors.Internal("监控服务未初始化", nil))
		return false
	}
	return true
}

func parseMonitorTopics(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return append([]string(nil), monitorDefaultTopics...)
	}
	seen := make(map[string]bool)
	topics := make([]string, 0, len(monitorDefaultTopics))
	for _, part := range strings.Split(raw, ",") {
		topic := strings.TrimSpace(part)
		if topic == "" || seen[topic] {
			continue
		}
		seen[topic] = true
		topics = append(topics, topic)
	}
	if len(topics) == 0 {
		return append([]string(nil), monitorDefaultTopics...)
	}
	return topics
}

// writeMonitorSSE writes one SSE frame. It is kept independent of gin so the
// framing can be unit tested.
func writeMonitorSSE(w io.Writer, id, event string, data []byte) error {
	if id != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
			return err
		}
	}
	if event != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", event); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	return nil
}

func (h *V2MonitorHandler) writeMonitorEvent(c *gin.Context, id, event string, payload any) error {
	env := monitor.SSEEnvelope{
		Epoch:   h.svc.Hub().Epoch(),
		Ts:      time.Now().UTC(),
		Payload: payload,
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if err := writeMonitorSSE(c.Writer, id, event, data); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

// Snapshot returns the current monitor baseline for polling fallback.
func (h *V2MonitorHandler) Snapshot(c *gin.Context) {
	if !h.available(c) {
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, h.svc.Snapshot(c.Request.Context()))
}

// Alerts returns stored alerts.
func (h *V2MonitorHandler) Alerts(c *gin.Context) {
	if !h.available(c) {
		return
	}
	c.Header("Cache-Control", "no-store")
	items := h.svc.Alerts(c.Request.Context())
	if items == nil {
		items = []monitor.Alert{}
	}
	response.OK(c, gin.H{"items": items})
}

// Stream serves the monitor SSE stream. It sends a baseline snapshot (and a
// reset control event when the cursor is invalid or absent) before replaying
// and streaming buffered events.
func (h *V2MonitorHandler) Stream(c *gin.Context) {
	if !h.available(c) {
		return
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		response.Fail(c, apperrors.Internal("当前连接不支持流式响应", nil))
		return
	}
	hub := h.svc.Hub()
	scope := h.svc.Scope()
	topics := parseMonitorTopics(c.Query("topics"))
	cursor := strings.TrimSpace(c.GetHeader("Last-Event-ID"))
	if cursor == "" {
		cursor = strings.TrimSpace(c.Query("cursor"))
	}

	sub, err := hub.Subscribe(scope, topics, cursor)
	if err != nil {
		response.Fail(c, apperrors.Internal("订阅监控流失败", err))
		return
	}
	defer sub.Cancel()

	ctx := c.Request.Context()
	snap := h.svc.Snapshot(ctx)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	c.Writer.WriteHeaderNow()
	if _, err := fmt.Fprintf(c.Writer, "retry: %d\n\n", monitorRetryMillis); err != nil {
		return
	}
	c.Writer.Flush()

	baselineID := fmt.Sprintf("%s:%d", snap.Epoch, snap.Seq)
	if sub.Reset {
		resetEnv := monitor.SSEEnvelope{
			Epoch:   snap.Epoch,
			Seq:     snap.Seq,
			Ts:      snap.Ts,
			Payload: map[string]any{"reason": "reset"},
		}
		data, marshalErr := json.Marshal(resetEnv)
		if marshalErr != nil {
			return
		}
		if err := writeMonitorSSE(c.Writer, baselineID, "reset", data); err != nil {
			return
		}
		c.Writer.Flush()
	}
	snapEnv := monitor.SSEEnvelope{
		Epoch:   snap.Epoch,
		Seq:     snap.Seq,
		Ts:      snap.Ts,
		Payload: snap,
	}
	snapData, err := json.Marshal(snapEnv)
	if err != nil {
		return
	}
	if err := writeMonitorSSE(c.Writer, baselineID, "snapshot", snapData); err != nil {
		return
	}
	c.Writer.Flush()

	heartbeat := time.NewTicker(monitorHeartbeatInterval)
	defer heartbeat.Stop()

	lastSeq := snap.Seq
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			// The baseline snapshot already includes every event up to its
			// sequence. Never replay older events after it, otherwise the client
			// cursor and state regress to pre-snapshot samples.
			if ev.Seq <= lastSeq {
				continue
			}
			lastSeq = ev.Seq
			env := monitor.SSEEnvelope{
				Epoch:   snap.Epoch,
				Seq:     ev.Seq,
				Ts:      ev.Ts,
				Payload: json.RawMessage(ev.Payload),
			}
			data, marshalErr := json.Marshal(env)
			if marshalErr != nil {
				continue
			}
			id := fmt.Sprintf("%s:%d", snap.Epoch, ev.Seq)
			if err := writeMonitorSSE(c.Writer, id, ev.Topic, data); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprintf(c.Writer, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
