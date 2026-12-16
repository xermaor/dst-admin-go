package handler

import (
	"errors"
	"strings"
	"time"

	"dst-admin-go/internal/api/middleware"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/login"

	"github.com/gin-gonic/gin"
)

func newAuthRateLimiter() gin.HandlerFunc {
	return middleware.NewRateLimiter(10, time.Minute).Middleware(nil)
}

// V2AuthHandler exposes the v2 authentication, initialization and account
// endpoints.
type V2AuthHandler struct {
	login *login.LoginService
}

// NewV2AuthHandler constructs a V2AuthHandler.
func NewV2AuthHandler(loginSvc *login.LoginService) *V2AuthHandler {
	return &V2AuthHandler{login: loginSvc}
}

// RegisterPublic mounts unauthenticated auth endpoints behind a shared rate
// limiter.
func (h *V2AuthHandler) RegisterPublic(v2 *gin.RouterGroup) {
	limited := v2.Group("")
	limited.Use(newAuthRateLimiter())
	limited.GET("/init", h.InitStatus)
	limited.POST("/init", h.InitFirst)
	limited.POST("/auth/login", h.Login)
	limited.POST("/auth/logout", h.Logout)
}

// RegisterProtected mounts authenticated account endpoints.
func (h *V2AuthHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/user", h.GetUser)
	p.PUT("/user", h.UpdateUser)
	p.POST("/auth/change-password", h.ChangePassword)
}

func (h *V2AuthHandler) InitStatus(c *gin.Context) {
	initialized, err := h.login.IsInitialized()
	if err != nil {
		response.Fail(c, apperrors.Internal("检查初始化状态失败", err))
		return
	}
	response.OK(c, gin.H{"initialized": initialized})
}

func (h *V2AuthHandler) InitFirst(c *gin.Context) {
	var body struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		PhotoURL    string `json:"photoURL"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	if strings.TrimSpace(body.Username) == "" || body.Password == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "username 和 password 不能为空"))
		return
	}
	err := h.login.InitFirst(login.UserInfo{
		Username:    body.Username,
		Password:    body.Password,
		DisplayName: body.DisplayName,
		PhotoURL:    body.PhotoURL,
	})
	if err != nil {
		switch {
		case errors.Is(err, login.ErrAlreadyInitialized):
			response.Fail(c, apperrors.New(409, "ERR_ALREADY_INITIALIZED", "系统已初始化"))
		case errors.Is(err, login.ErrInvalidInput):
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, err.Error()))
		default:
			response.Fail(c, apperrors.Internal("初始化失败", err))
		}
		return
	}
	response.Created(c, gin.H{"initialized": true})
}

func (h *V2AuthHandler) Login(c *gin.Context) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	res := h.login.Login(login.UserInfo{Username: body.Username, Password: body.Password}, c)
	if res == nil {
		response.Fail(c, apperrors.Internal("登录失败", nil))
		return
	}
	if res.Code == 200 {
		response.OK(c, res.Data)
		return
	}
	status := res.Code
	errorCode := apperrors.ERR_INTERNAL
	switch status {
	case 401, 403:
		errorCode = "ERR_INVALID_CREDENTIALS"
	case 400:
		errorCode = apperrors.ERR_INVALID_REQUEST
	default:
		status = 500
		errorCode = apperrors.ERR_INTERNAL
	}
	response.Fail(c, apperrors.New(status, errorCode, res.Msg))
}

func (h *V2AuthHandler) Logout(c *gin.Context) {
	h.login.Logout(c)
	response.OK(c, nil)
}

func userPayload(info login.UserInfo) gin.H {
	return gin.H{
		"username":    info.Username,
		"displayName": info.DisplayName,
		"photoURL":    info.PhotoURL,
	}
}

func (h *V2AuthHandler) GetUser(c *gin.Context) {
	info, err := h.login.GetUserInfo()
	if err != nil {
		response.Fail(c, apperrors.Internal("读取用户信息失败", err))
		return
	}
	response.OK(c, userPayload(info))
}

func (h *V2AuthHandler) UpdateUser(c *gin.Context) {
	var body struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		PhotoURL    string `json:"photoURL"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	err := h.login.UpdateUserInfo(login.UserInfo{
		Username:    body.Username,
		Password:    body.Password,
		DisplayName: body.DisplayName,
		PhotoURL:    body.PhotoURL,
	})
	if err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, err.Error()))
		return
	}
	info, err := h.login.GetUserInfo()
	if err != nil {
		response.Fail(c, apperrors.Internal("读取用户信息失败", err))
		return
	}
	response.OK(c, userPayload(info))
}

func (h *V2AuthHandler) ChangePassword(c *gin.Context) {
	var body struct {
		Password    string `json:"password"`
		NewPassword string `json:"newPassword"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	res := h.login.ChangePassword(body.NewPassword)
	if res == nil || res.Code != 200 {
		msg := "修改密码失败"
		if res != nil && res.Msg != "" {
			msg = res.Msg
		}
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, msg))
		return
	}
	response.OK(c, nil)
}
