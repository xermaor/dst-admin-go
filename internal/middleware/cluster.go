package middleware

import (
	"dst-admin-go/internal/pkg/response"
	apperrors "dst-admin-go/internal/platform/errors"
	platformresponse "dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/dstConfig"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	clusterNameKey = "cluster_name"
	dstConfigKey   = "dst_config"
)

func isV2Path(path string) bool {
	return path == "/api/v2" || strings.HasPrefix(path, "/api/v2/")
}

func abortClusterMiddleware(c *gin.Context, status int, errorCode, message string) {
	if isV2Path(c.Request.URL.Path) {
		platformresponse.Abort(c, apperrors.New(status, errorCode, message))
		return
	}
	c.AbortWithStatusJSON(status, response.Response{
		Code: status,
		Msg:  message,
	})
}

// ClusterMiddleware loads the configured single cluster and injects it into the
// gin context. A Cluster header is optional; when provided it must match the
// configured cluster. The configuration is read per request so runtime cluster
// switches take effect immediately. This deliberately simplifies the previous
// fake multi-cluster behaviour where any header was accepted.
func ClusterMiddleware(dstConfigService dstConfig.Config) gin.HandlerFunc {
	return func(c *gin.Context) {

		path := c.Request.URL.Path
		if isPublicPath(path) {
			c.Next()
			return
		}

		requested := strings.TrimSpace(c.GetHeader("Cluster"))
		if dstConfigService == nil {
			abortClusterMiddleware(c, http.StatusServiceUnavailable, apperrors.ERR_INTERNAL, "集群配置服务未初始化")
			return
		}
		config, err := dstConfigService.GetDstConfig("")
		if err != nil {
			abortClusterMiddleware(c, http.StatusServiceUnavailable, apperrors.ERR_INTERNAL, "集群配置读取失败: "+err.Error())
			return
		}
		cluster := strings.TrimSpace(config.Cluster)
		if requested != "" && requested != cluster {
			abortClusterMiddleware(c, http.StatusBadRequest, apperrors.ERR_INVALID_REQUEST, "仅支持当前配置的集群: "+cluster)
			return
		}
		c.Set(clusterNameKey, cluster)
		c.Request = c.Request.WithContext(dstConfig.WithCluster(c.Request.Context(), cluster))
		c.Set(dstConfigKey, config)
		c.Next()
	}
}
