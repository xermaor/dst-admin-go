package handler

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/pkg/validate"
	"net/http"

	"github.com/gin-gonic/gin"
)

// validateLevelName validates a required path/shard identifier used as a
// directory/file component or process argument.
func validateLevelName(ctx *gin.Context, levelName string) bool {
	return validateSafeIdentifier(ctx, "levelName", levelName, true)
}

// validateUUID validates an optional world uuid identifier.
func validateUUID(ctx *gin.Context, uuid string) bool {
	return validateSafeIdentifier(ctx, "uuid", uuid, false)
}

func validateSafeIdentifier(ctx *gin.Context, fieldName, value string, required bool) bool {
	if value == "" && !required {
		return true
	}
	if !validate.SafeName(value) {
		ctx.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  fieldName + " 必须是非空的安全名称，且不能包含路径分隔符或 ..",
		})
		return false
	}
	return true
}

func validateDisplayName(ctx *gin.Context, fieldName, value string) bool {
	if !validate.DisplayName(value) {
		ctx.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  fieldName + " 不能为空，且不能包含路径分隔符或 ..",
		})
		return false
	}
	return true
}
