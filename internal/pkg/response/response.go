package response

import (
	"dst-admin-go/internal/pkg/context"
	"net/http"

	"github.com/gin-gonic/gin"
)

type Response struct {
	Code      int         `json:"code"` //提示代码
	Msg       string      `json:"msg"`  //提示信息
	Data      interface{} `json:"data"` //数据
	RequestID string      `json:"requestId,omitempty"`
}

func requestID(ctx *gin.Context) string {
	return context.GetRequestID(ctx)
}

type Page struct {
	Data       interface{} `json:"data"`
	Total      int64       `json:"total"`
	TotalPages int64       `json:"totalPages"`
	Page       int         `json:"page"`
	Size       int         `json:"size"`
}

// OkWithData 成功响应带数据
func OkWithData(data interface{}, ctx *gin.Context) {
	ctx.JSON(http.StatusOK, Response{
		Code:      200,
		Msg:       "success",
		Data:      data,
		RequestID: requestID(ctx),
	})
}

// OkWithMessage 成功响应带消息
func OkWithMessage(message string, ctx *gin.Context) {
	ctx.JSON(http.StatusOK, Response{
		Code:      200,
		Msg:       message,
		Data:      nil,
		RequestID: requestID(ctx),
	})
}

// FailWithMessage 失败响应带消息
func FailWithMessage(message string, ctx *gin.Context) {
	ctx.JSON(http.StatusOK, Response{
		Code:      500,
		Msg:       message,
		Data:      nil,
		RequestID: requestID(ctx),
	})
}

// FailWithCode returns a failure response with an explicit HTTP/business code.
func FailWithCode(httpStatus int, message string, ctx *gin.Context) {
	ctx.JSON(httpStatus, Response{
		Code:      httpStatus,
		Msg:       message,
		Data:      nil,
		RequestID: requestID(ctx),
	})
}

// OkWithPage 成功响应带分页数据
func OkWithPage(data interface{}, total, page, size int64, ctx *gin.Context) {
	totalPages := (total + size - 1) / size
	ctx.JSON(http.StatusOK, Response{
		Code:      200,
		Msg:       "success",
		RequestID: requestID(ctx),
		Data: Page{
			Data:       data,
			Total:      total,
			TotalPages: totalPages,
			Page:       int(page),
			Size:       int(size),
		},
	})
}
