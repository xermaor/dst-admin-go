package middleware

import (
	"dst-admin-go/internal/service/login"
	"net/http"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// publicPaths lists endpoints that must be reachable before login. Do not use
// substring matching here: any non-/api route would otherwise bypass auth.
var publicPaths = []string{"/api/login", "/api/logout", "/ws", "/api/dst-static", "/api/init", "/api/install/steamcmd"}

func isPublicPath(path string) bool {
	if path == "/api/dst-static" || strings.HasPrefix(path, "/api/dst-static/") {
		return true
	}
	for _, v := range publicPaths {
		if v == path {
			return true
		}
	}
	return false
}

func Authentication(loginService *login.LoginService) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if isPublicPath(path) {
			c.Next()
			return
		}
		session := sessions.Default(c)
		username := session.Get("username")
		if username == nil {
			if loginService.IsWhiteIP(c) {
				loginService.DirectLogin(c)
				c.Next()
				return
			}
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Next()
	}
}

func SseHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Writer.Header().Set("Transfer-Encoding", "chunked")
		c.Next()
	}
}
