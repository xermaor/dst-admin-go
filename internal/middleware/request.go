package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"time"

	pkgcontext "dst-admin-go/internal/pkg/context"

	"github.com/gin-gonic/gin"
)

const requestIDHeader = "X-Request-ID"

// RequestID assigns or propagates a correlation id for every request.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(requestIDHeader)
		if id == "" || len(id) > 128 {
			buf := make([]byte, 16)
			if _, err := rand.Read(buf); err == nil {
				id = hex.EncodeToString(buf)
			} else {
				id = "unknown"
			}
		}
		pkgcontext.SetRequestID(c, id)
		c.Header(requestIDHeader, id)
		c.Next()
	}
}

// RequestTiming emits one structured log line per request with timing and id.
func RequestTiming() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		duration := time.Since(start)
		slog.Info("http_request",
			"request_id", pkgcontext.GetRequestID(c),
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration_ms", duration.Milliseconds(),
			"client_ip", c.ClientIP(),
		)
	}
}
