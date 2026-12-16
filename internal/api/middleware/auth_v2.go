package middleware

import (
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/login"

	"github.com/gin-gonic/gin"
)

// V2Authentication enforces the authenticated session for v2 routes. Requests
// from whitelisted admin IPs are logged in directly.
func V2Authentication(loginService *login.LoginService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if platformauth.GetUser(c) != "" {
			c.Next()
			return
		}
		if loginService != nil && loginService.IsWhiteIP(c) {
			loginService.DirectLogin(c)
			c.Next()
			return
		}
		response.Abort(c, apperrors.Unauthorized("未登录"))
	}
}
