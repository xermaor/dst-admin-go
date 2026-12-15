package handler

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/autoCheck"

	"github.com/gin-gonic/gin"
)

type AutoCheckHandler struct {
	service *autoCheck.Service
}

func NewAutoCheckHandler(service *autoCheck.Service) *AutoCheckHandler {
	return &AutoCheckHandler{service: service}
}

func (h *AutoCheckHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/auto/check2", h.List)
	router.POST("/api/auto/check2", h.Save)
}

// List 获取自动维护配置
// @Summary 获取自动维护配置
// @Description 获取当前集群指定 checkType 的自动维护配置，缺失的世界自动补齐
// @Tags autoCheck
// @Accept json
// @Produce json
// @Param checkType query string true "检查类型：LEVEL_DOWN、UPDATE_GAME、LEVEL_MOD"
// @Success 200 {object} response.Response{data=[]model.AutoCheck}
// @Router /api/auto/check2 [get]
func (h *AutoCheckHandler) List(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	checkType := strings.TrimSpace(ctx.Query("checkType"))
	if checkType == "" {
		response.FailWithMessage("checkType 不能为空", ctx)
		return
	}
	list, err := h.service.List(clusterName, checkType)
	if err != nil {
		response.FailWithMessage("获取自动维护配置失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(list, ctx)
}

type autoCheckPayload struct {
	CheckType    string          `json:"checkType"`
	LevelName    string          `json:"levelName"`
	Uuid         string          `json:"uuid"`
	Enable       json.RawMessage `json:"enable"`
	Interval     int             `json:"interval"`
	Announcement string          `json:"announcement"`
	Sleep        int             `json:"sleep"`
	Times        int             `json:"times"`
}

func parseBoolInt(raw json.RawMessage) int {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0
	}
	switch text {
	case "true", `"true"`, "1", `"1"`:
		return 1
	case "false", `"false"`, "0", `"0"`:
		return 0
	}
	if n, err := strconv.Atoi(text); err == nil && n != 0 {
		return 1
	}
	return 0
}

// Save 保存自动维护配置
// @Summary 保存自动维护配置
// @Description 根据 cluster/checkType/uuid 新增或更新自动维护配置
// @Tags autoCheck
// @Accept json
// @Produce json
// @Param data body autoCheckPayload true "自动维护配置"
// @Success 200 {object} response.Response{data=model.AutoCheck}
// @Router /api/auto/check2 [post]
func (h *AutoCheckHandler) Save(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	var payload autoCheckPayload
	if err := ctx.ShouldBindJSON(&payload); err != nil {
		response.FailWithMessage("参数解析失败: "+err.Error(), ctx)
		return
	}
	if strings.TrimSpace(payload.Uuid) == "" {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "uuid 不能为空"})
		return
	}
	if !validateUUID(ctx, payload.Uuid) {
		return
	}
	saved, err := h.service.Save(clusterName, autoCheck.UpdateInput{
		CheckType:    payload.CheckType,
		LevelName:    payload.LevelName,
		Uuid:         payload.Uuid,
		Enable:       parseBoolInt(payload.Enable),
		Interval:     payload.Interval,
		Announcement: payload.Announcement,
		Sleep:        payload.Sleep,
		Times:        payload.Times,
	})
	if err != nil {
		response.FailWithMessage("保存自动维护配置失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(saved, ctx)
}
