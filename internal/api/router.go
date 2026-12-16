package api

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/platform/version"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const panelVersion = version.PanelVersion
const versionPath = "/api/version"

// File-serving errors can clear Cache-Control before writing their status.
type noStoreWriter struct {
	gin.ResponseWriter
}

func (w noStoreWriter) WriteHeader(status int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (w noStoreWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// NewRoute returns the configured Gin engine without starting background
// services. Use NewApp + Start for the full server lifecycle.
func NewRoute(cfg *config.Config, db *gorm.DB) *gin.Engine {
	return NewApp(cfg, db).Engine
}

func RegisterStaticFile(app *gin.Engine) {
	defer func() {
		if r := recover(); r != nil {
		}
	}()
	app.LoadHTMLGlob("dist/index.html")
	assets := app.Group("/assets", func(ctx *gin.Context) {
		ctx.Header("Cache-Control", "public, max-age=30672000")
	})
	assets.Static("", "./dist/assets")
	app.Static("/misc", "./dist/misc")
	app.Static("/static/js", "./dist/static/js")
	app.Static("/static/css", "./dist/static/css")
	app.Static("/static/img", "./dist/static/img")
	app.Static("/static/fonts", "./dist/static/fonts")
	app.Static("/static/media", "./dist/static/media")
	app.StaticFile("/favicon.ico", "./dist/favicon.ico")
	app.StaticFile("/asset-manifest.json", "./dist/asset-manifest.json")
	app.StaticFile("/", "./dist/index.html")
}
