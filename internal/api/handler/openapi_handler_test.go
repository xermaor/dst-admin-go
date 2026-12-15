package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestOpenAPISpecContainsRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/api/example/:id", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })
	o := NewOpenAPIHandler(engine)
	o.RegisterRoute(engine.Group(""))
	req := httptest.NewRequest(http.MethodGet, "/api/openapi.json", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var spec map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec["swagger"] != "2.0" {
		t.Fatalf("swagger = %v", spec["swagger"])
	}
	paths, _ := spec["paths"].(map[string]interface{})
	if _, ok := paths["/api/example/{id}"]; !ok {
		t.Fatalf("paths = %+v", paths)
	}
}
