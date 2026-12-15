package context

import "github.com/gin-gonic/gin"

const requestIDKey = "request_id"

// SetRequestID stores the request correlation id in gin context.
func SetRequestID(c *gin.Context, id string) {
	c.Set(requestIDKey, id)
}

// GetRequestID returns the request correlation id, or "" when absent.
func GetRequestID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if value, ok := c.Get(requestIDKey); ok {
		if id, ok := value.(string); ok {
			return id
		}
	}
	return ""
}
