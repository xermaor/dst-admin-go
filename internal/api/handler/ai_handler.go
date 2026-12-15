package handler

import (
	"dst-admin-go/internal/aicontrol"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"encoding/json"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

type AIHandler struct {
	service *aicontrol.Service
}

func NewAIHandler(service *aicontrol.Service) *AIHandler {
	return &AIHandler{service: service}
}

func (h *AIHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/ai/tools", h.Tools)
	router.POST("/api/ai/call", h.Call)
	router.POST("/mcp", h.MCP)
}

// Tools 列出 AI 可用工具
// @Summary AI 工具列表
// @Description 返回可供 AI/MCP 调用的只读工具定义
// @Tags ai
// @Produce json
// @Success 200 {object} response.Response{data=[]aicontrol.Tool}
// @Router /api/ai/tools [get]
func (h *AIHandler) Tools(ctx *gin.Context) {
	response.OkWithData(h.service.ListTools(), ctx)
}

// Call 调用 AI 工具
// @Summary 调用 AI 工具
// @Description 调用一个只读控制工具并返回结果
// @Tags ai
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/ai/call [post]
func (h *AIHandler) Call(ctx *gin.Context) {
	var body struct {
		Name      string                 `json:"name"`
		Arguments map[string]interface{} `json:"arguments"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		response.FailWithCode(http.StatusBadRequest, "参数解析失败: "+err.Error(), ctx)
		return
	}
	result, err := h.service.Call(context.GetClusterName(ctx), body.Name, body.Arguments)
	if err != nil {
		response.FailWithMessage("调用工具失败: "+err.Error(), ctx)
		return
	}
	response.OkWithData(result, ctx)
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

// MCP 提供最小 MCP JSON-RPC 服务（initialize / tools/list / tools/call）
// @Summary MCP JSON-RPC
// @Description 支持 initialize、tools/list、tools/call 的最小 MCP 端点
// @Tags ai
// @Accept json
// @Produce json
// @Success 200 {object} object
// @Router /mcp [post]
func (h *AIHandler) MCP(ctx *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(ctx.Request.Body, 1<<20))
	if err != nil {
		ctx.JSON(http.StatusBadRequest, mcpResponse{JSONRPC: "2.0", Error: &mcpError{Code: -32700, Message: "parse error"}})
		return
	}
	var req mcpRequest
	if err := json.Unmarshal(body, &req); err != nil {
		ctx.JSON(http.StatusOK, mcpResponse{JSONRPC: "2.0", Error: &mcpError{Code: -32700, Message: "parse error"}})
		return
	}
	switch req.Method {
	case "initialize":
		ctx.JSON(http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
				"serverInfo":      map[string]interface{}{"name": "dst-admin-go", "version": "1.0.0"},
			},
		})
	case "notifications/initialized":
		ctx.Status(http.StatusAccepted)
	case "tools/list":
		ctx.JSON(http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]interface{}{"tools": h.service.ListTools()},
		})
	case "tools/call":
		var params struct {
			Name      string                 `json:"name"`
			Arguments map[string]interface{} `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			ctx.JSON(http.StatusOK, mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32602, Message: "invalid params"}})
			return
		}
		result, err := h.service.Call(context.GetClusterName(ctx), params.Name, params.Arguments)
		if err != nil {
			ctx.JSON(http.StatusOK, mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]interface{}{
					"content": []map[string]interface{}{{"type": "text", "text": err.Error()}},
					"isError": true,
				},
			})
			return
		}
		text, _ := json.Marshal(result)
		ctx.JSON(http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"content": []map[string]interface{}{{"type": "text", "text": string(text)}},
				"isError": false,
			},
		})
	default:
		ctx.JSON(http.StatusOK, mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: &mcpError{Code: -32601, Message: "method not found"}})
	}
}
