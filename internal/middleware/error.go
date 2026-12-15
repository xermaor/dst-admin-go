package middleware

import (
	"fmt"
	"log"
	"net/http"
	"runtime/debug"

	"dst-admin-go/internal/pkg/response"

	"github.com/gin-gonic/gin"
)

func Recover(c *gin.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic: %v\n", r)
			debug.PrintStack()
			c.AbortWithStatusJSON(http.StatusInternalServerError, response.Response{
				Code: http.StatusInternalServerError,
				Msg:  "服务器内部错误",
			})
		}
	}()
	c.Next()
}

func errorToString(r interface{}) string {
	return fmt.Sprint(r)
}
