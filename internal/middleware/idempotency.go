package middleware

import (
	"bytes"
	"dst-admin-go/internal/model"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	idempotencyHeader = "Idempotency-Key"
	idempotencyTTL    = 24 * time.Hour
)

type captureWriter struct {
	gin.ResponseWriter
	status      int
	body        bytes.Buffer
	wroteHeader bool
}

func (w *captureWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.status = code
	w.wroteHeader = true
}

func (w *captureWriter) WriteHeaderNow() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.wroteHeader = true
}

func (w *captureWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeaderNow()
	}
	return w.body.Write(data)
}

func (w *captureWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *captureWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *captureWriter) Size() int {
	return w.body.Len()
}

func (w *captureWriter) Written() bool {
	return w.wroteHeader || w.body.Len() > 0
}

// Idempotency provides header-based idempotency for write requests. Requests
// without Idempotency-Key are passed through unchanged.
func Idempotency(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			c.Next()
			return
		}
		key := c.GetHeader(idempotencyHeader)
		if key == "" || len(key) > 128 {
			c.Next()
			return
		}
		if db == nil {
			c.Next()
			return
		}

		existing := model.IdempotencyRecord{}
		err := db.Where("key = ?", key).First(&existing).Error
		if err == nil {
			if time.Now().After(existing.ExpiresAt) {
				_ = db.Unscoped().Delete(&existing).Error
			} else {
				if existing.Status == 0 {
					c.AbortWithStatusJSON(http.StatusConflict, gin.H{"code": http.StatusConflict, "msg": "相同幂等键的请求正在处理中"})
					return
				}
				c.Header("Idempotent-Replayed", "true")
				if existing.ContentType != "" {
					c.Header("Content-Type", existing.ContentType)
				}
				c.Status(existing.Status)
				_, _ = c.Writer.WriteString(existing.ResponseBody)
				c.Abort()
				return
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Println("幂等记录查询失败:", err)
		}

		record := model.IdempotencyRecord{
			Key:       key,
			Method:    c.Request.Method,
			Path:      c.Request.URL.Path,
			Status:    0,
			ExpiresAt: time.Now().Add(idempotencyTTL),
		}
		if err := db.Create(&record).Error; err != nil {
			// Another request created the same key concurrently.
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"code": http.StatusConflict, "msg": "相同幂等键的请求正在处理中"})
			return
		}

		orig := c.Writer
		capture := &captureWriter{ResponseWriter: orig}
		c.Writer = capture
		c.Next()
		c.Writer = orig

		status := capture.Status()
		body := capture.body.String()
		contentType := orig.Header().Get("Content-Type")
		db.Model(&model.IdempotencyRecord{}).Where("id = ?", record.ID).Updates(map[string]interface{}{
			"status":        status,
			"content_type":  contentType,
			"response_body": body,
			"expires_at":    time.Now().Add(idempotencyTTL),
		})

		orig.WriteHeader(status)
		if body != "" {
			_, _ = orig.WriteString(body)
		}
		c.Abort()
	}
}
