package response

import (
	"log/slog"
	"net/http"

	pkgcontext "dst-admin-go/internal/pkg/context"
	apperrors "dst-admin-go/internal/platform/errors"

	"github.com/gin-gonic/gin"
)

// Envelope is the standard JSON response wrapper.
type Envelope struct {
	Code      int    `json:"code"`
	Msg       string `json:"msg"`
	Data      any    `json:"data"`
	ErrorCode string `json:"errorCode,omitempty"`
	Details   any    `json:"details,omitempty"`
	RequestID string `json:"requestId,omitempty"`
}

// Page describes a paginated collection response.
type Page struct {
	Items      any   `json:"items"`
	Total      int64 `json:"total"`
	Page       int   `json:"page"`
	PageSize   int   `json:"pageSize"`
	TotalPages int   `json:"totalPages"`
}

func requestID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if id := pkgcontext.GetRequestID(c); id != "" {
		return id
	}
	return c.GetString("request_id")
}

func write(c *gin.Context, status int, env Envelope) {
	if c == nil {
		return
	}
	env.RequestID = requestID(c)
	c.JSON(status, env)
}

// OK responds with HTTP 200 and code 200.
func OK(c *gin.Context, data any) {
	write(c, http.StatusOK, Envelope{Code: 200, Msg: "success", Data: data})
}

// Created responds with HTTP 201 and code 201.
func Created(c *gin.Context, data any) {
	write(c, http.StatusCreated, Envelope{Code: 201, Msg: "success", Data: data})
}

// Accepted responds with HTTP 202 and code 202.
func Accepted(c *gin.Context, data any) {
	write(c, http.StatusAccepted, Envelope{Code: 202, Msg: "accepted", Data: data})
}

// Paginated responds with HTTP 200 and a Page payload.
func Paginated(c *gin.Context, items any, total int64, page, pageSize int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 1
	}
	var totalPages int
	if total > 0 {
		totalPages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	write(c, http.StatusOK, Envelope{
		Code: 200,
		Msg:  "success",
		Data: Page{
			Items:      items,
			Total:      total,
			Page:       page,
			PageSize:   pageSize,
			TotalPages: totalPages,
		},
	})
}

// Fail writes an error response, mapping AppError fields or falling back to 500.
func Fail(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	code := http.StatusInternalServerError
	errorCode := apperrors.ERR_INTERNAL
	message := "internal server error"
	var details any

	if appErr, ok := apperrors.As(err); ok {
		if appErr.HTTPStatus > 0 {
			status = appErr.HTTPStatus
		}
		code = appErr.Code
		if code == 0 {
			code = status
		}
		if appErr.ErrorCode != "" {
			errorCode = appErr.ErrorCode
		}
		if appErr.Message != "" {
			message = appErr.Message
		}
		details = appErr.Details
	} else if err != nil {
		slog.Error("request failed", "error", err)
	}

	write(c, status, Envelope{
		Code:      code,
		Msg:       message,
		Data:      nil,
		ErrorCode: errorCode,
		Details:   details,
	})
}

// Abort writes an error response and aborts the remaining handler chain.
func Abort(c *gin.Context, err error) {
	Fail(c, err)
	c.Abort()
}
