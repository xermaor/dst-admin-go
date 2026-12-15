package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/login"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

type LoginHandler struct {
	loginService *login.LoginService
}

func NewLoginHandler(loginService *login.LoginService) *LoginHandler {
	return &LoginHandler{
		loginService: loginService,
	}
}

func (h *LoginHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/user", h.GetUserInfo)
	router.POST("/api/login", h.Login)
	router.POST("/api/logout", h.Logout)
	router.POST("/api/change/password", h.ChangePassword)
	router.POST("/api/user", h.UpdateUserInfo)
	router.GET("/api/init", h.CheckIsFirst)
	router.POST("/api/init", h.InitFirst)
}

// GetUserInfo 获取用户信息
// @Summary 获取用户信息
// @Description 获取用户信息
// @Tags user
// @Accept json
// @Produce json
// @Success 200 {object} response.Response{data=login.UserInfo}
// @Router /api/user [get]
func (h *LoginHandler) GetUserInfo(ctx *gin.Context) {
	info, err := h.loginService.GetUserInfo()
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, response.Response{
			Code: 500,
			Msg:  "读取用户信息失败: " + err.Error(),
			Data: nil,
		})
		return
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "success",
		Data: info,
	})
}

// Login 用户登录
// @Summary 用户登录
// @Description 用户登录
// @Tags user
// @Accept json
// @Produce json
// @Param user body login.UserInfo true "用户信息"
// @Success 200 {object} response.Response
// @Router /api/login [post]
func (h *LoginHandler) Login(ctx *gin.Context) {
	var userInfo login.UserInfo
	err := ctx.ShouldBind(&userInfo)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{
			Code: 400,
			Msg:  "Invalid request body: " + err.Error(),
			Data: nil,
		})
		return
	}

	res := h.loginService.Login(userInfo, ctx)
	ctx.JSON(http.StatusOK, res)
}

// Logout 用户登出
// @Summary 用户登出
// @Description 用户登出
// @Tags user
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/logout [post]
func (h *LoginHandler) Logout(ctx *gin.Context) {
	h.loginService.Logout(ctx)
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "Logout success",
		Data: nil,
	})
}

// ChangePassword 修改密码
// @Summary 修改密码
// @Description 修改密码
// @Tags user
// @Accept json
// @Produce json
// @Param password body object true "新密码"
// @Success 200 {object} response.Response
// @Router /api/change/password [post]
func (h *LoginHandler) ChangePassword(ctx *gin.Context) {
	var body struct {
		NewPassword string `json:"newPassword"`
	}
	if err := ctx.BindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{
			Code: 400,
			Msg:  "Invalid request body: " + err.Error(),
			Data: nil,
		})
		return
	}
	res := h.loginService.ChangePassword(body.NewPassword)

	ctx.JSON(http.StatusOK, res)
}

// UpdateUserInfo 更新用户信息
// @Summary 更新用户信息
// @Description 更新用户信息
// @Tags user
// @Accept json
// @Produce json
// @Param user body object true "用户信息"
// @Success 200 {object} response.Response
// @Router /api/user [post]
func (h *LoginHandler) UpdateUserInfo(ctx *gin.Context) {
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		PhotoURL    string `json:"photoURL"`
		Password    string `json:"password"`
	}
	if err := ctx.BindJSON(&body); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{
			Code: 400,
			Msg:  "Invalid request body: " + err.Error(),
			Data: nil,
		})
		return
	}
	if err := h.loginService.UpdateUserInfo(login.UserInfo{
		Username:    body.Username,
		DisplayName: body.DisplayName,
		PhotoURL:    body.PhotoURL,
		Password:    body.Password,
	}); err != nil {
		ctx.JSON(http.StatusInternalServerError, response.Response{
			Code: 500,
			Msg:  "修改用户信息失败: " + err.Error(),
			Data: nil,
		})
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "Update user info success",
		Data: nil,
	})
}

// InitFirst 初始化首次用户
// @Summary 初始化首次用户
// @Description 初始化系统首次用户信息
// @Tags user
// @Accept json
// @Produce json
// @Param userInfo body login.UserInfo true "用户信息"
// @Success 200 {object} response.Response
// @Router /api/init [post]
func (h *LoginHandler) InitFirst(ctx *gin.Context) {
	var payload struct {
		UserInfo login.UserInfo `json:"userInfo"`
	}
	if err := ctx.BindJSON(&payload); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{
			Code: 400,
			Msg:  "Invalid request body: " + err.Error(),
			Data: nil,
		})
		return
	}
	if err := h.loginService.InitFirst(payload.UserInfo); err != nil {
		switch {
		case errors.Is(err, login.ErrAlreadyInitialized):
			ctx.JSON(http.StatusConflict, response.Response{Code: 409, Msg: "系统已初始化", Data: nil})
		case errors.Is(err, login.ErrInvalidInput):
			ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error(), Data: nil})
		default:
			ctx.JSON(http.StatusInternalServerError, response.Response{Code: 500, Msg: "初始化失败: " + err.Error(), Data: nil})
		}
		return
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "success",
		Data: nil,
	})
}

// CheckIsFirst 检查是否首次初始化
// @Summary 检查是否首次初始化
// @Description 检查系统是否进行了首次初始化
// @Tags user
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/init [get]
func (h *LoginHandler) CheckIsFirst(ctx *gin.Context) {
	exist, err := h.loginService.IsInitialized()
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, response.Response{
			Code: 500,
			Msg:  "检查初始化状态失败: " + err.Error(),
			Data: nil,
		})
		return
	}
	code := 200
	msg := "is first"
	if exist {
		code = 400
		msg = "is not first"
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: code,
		Msg:  msg,
		Data: nil,
	})
}
