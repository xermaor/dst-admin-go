package handler

import (
	"dst-admin-go/internal/config"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

type OpenAPIHandler struct {
	engine *gin.Engine
	def    []byte
}

func NewOpenAPIHandler(engine *gin.Engine) *OpenAPIHandler {
	return &OpenAPIHandler{engine: engine}
}

var ginParamPattern = regexp.MustCompile(`:([A-Za-z0-9_]+)`)
var ginWildcardPattern = regexp.MustCompile(`\*([A-Za-z0-9_]+)`)

func openAPIPath(path string) string {
	path = ginParamPattern.ReplaceAllString(path, `{$1}`)
	path = ginWildcardPattern.ReplaceAllString(path, `{$1}`)
	return path
}

func buildOpenAPISpec(routes gin.RoutesInfo) []byte {
	paths := map[string]map[string]interface{}{}
	for _, route := range routes {
		if strings.HasPrefix(route.Path, "/swagger") || strings.HasPrefix(route.Path, "/assets") ||
			strings.HasPrefix(route.Path, "/static") || strings.HasPrefix(route.Path, "/misc") {
			continue
		}
		method := strings.ToLower(route.Method)
		switch method {
		case "get", "post", "put", "delete", "patch":
		default:
			continue
		}
		p := openAPIPath(route.Path)
		if paths[p] == nil {
			paths[p] = map[string]interface{}{}
		}
		paths[p][method] = map[string]interface{}{
			"operationId": strings.ToLower(route.Method) + "_" + strings.NewReplacer("/", "_", "{", "", "}", "", "-", "_").Replace(p),
			"responses": map[string]interface{}{
				"200": map[string]interface{}{"description": "OK"},
			},
		}
	}
	spec := map[string]interface{}{
		"swagger": "2.0",
		"info": map[string]interface{}{
			"title":   "DST Admin Go API",
			"version": "2.0",
		},
		"basePath": "/",
		"securityDefinitions": map[string]interface{}{
			"sessionCookie": map[string]interface{}{
				"type": "apiKey",
				"name": "token",
				"in":   "cookie",
			},
		},
		"security": []map[string]interface{}{{"sessionCookie": []string{}}},
		"paths":    paths,
	}
	data, _ := json.MarshalIndent(spec, "", "  ")
	return data
}

// Spec 返回 OpenAPI 2.0 规范
// @Summary OpenAPI 规范
// @Description 根据已注册路由生成 OpenAPI 2.0 JSON
// @Tags system
// @Produce json
// @Success 200 {object} object
// @Router /api/openapi.json [get]
func (h *OpenAPIHandler) Spec(ctx *gin.Context) {
	if h.def == nil {
		h.def = buildOpenAPISpec(h.engine.Routes())
	}
	ctx.Data(http.StatusOK, "application/json; charset=utf-8", h.def)
}

func (h *OpenAPIHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/openapi.json", h.Spec)
}

var _ = config.DefaultPort
