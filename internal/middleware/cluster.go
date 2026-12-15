package middleware

import (
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/dstConfig"
	"net/http"

	"github.com/gin-gonic/gin"
)

const (
	clusterNameKey = "cluster_name"
	dstConfigKey   = "dst_config"
)

// ClusterMiddleware loads the configured single cluster and injects it into the
// gin context. A Cluster header is optional; when provided it must match the
// configured cluster. This deliberately simplifies the previous fake
// multi-cluster behaviour where any header was accepted.
func ClusterMiddleware(dstConfigService dstConfig.Config) gin.HandlerFunc {
	return func(c *gin.Context) {

		path := c.Request.URL.Path
		if isPublicPath(path) {
			c.Next()
			return
		}

		requested := c.GetHeader("Cluster")
		config, err := dstConfigService.GetDstConfig("")
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, response.Response{
				Code: 503,
				Msg:  "集群配置读取失败: " + err.Error(),
			})
			return
		}
		if requested != "" && requested != config.Cluster {
			c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
				Code: 400,
				Msg:  "仅支持当前配置的集群: " + config.Cluster,
			})
			return
		}
		c.Set(clusterNameKey, config.Cluster)
		c.Set(dstConfigKey, config)
		c.Next()
	}
}
