package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/kv"
	"net/http"

	"github.com/gin-gonic/gin"
)

type KvHandler struct {
	service *kv.Service
}

func NewKvHandler(service *kv.Service) *KvHandler {
	return &KvHandler{service: service}
}

func (i *KvHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/kv", i.GetKv)
	router.POST("/api/kv", i.SaveKv)
}

// GetKv 生成 swagger 文档注释
// @Summary 获取kv值
// @Description 获取kv值
// @Tags kv
// @Param key query string true "key"
// @Success 200 {object} response.Response
// @Router /api/kv [get]
func (i *KvHandler) GetKv(ctx *gin.Context) {
	value, err := i.service.Get(ctx.Query("key"))
	if err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	response.OkWithData(value, ctx)
}

// SaveKv 生成 swagger 文档注释
// @Summary 保存kv值
// @Description 保存kv值
// @Tags kv
// @Param key formData string true "key"
// @Param value formData string true "value"
// @Success 200 {object} response.Response
// @Router /api/kv [post]
func (i *KvHandler) SaveKv(ctx *gin.Context) {
	var payload struct {
		Key   string `json:"key" form:"key"`
		Value string `json:"value" form:"value"`
	}
	if err := ctx.ShouldBind(&payload); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "参数解析失败: " + err.Error()})
		return
	}
	if err := i.service.Set(payload.Key, payload.Value); err != nil {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	response.OkWithData(payload.Value, ctx)
}
