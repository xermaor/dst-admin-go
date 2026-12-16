package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dst-admin-go/internal/aicontrol"
	"dst-admin-go/internal/model"
	pkgcontext "dst-admin-go/internal/pkg/context"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/platform/audit"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/kv"
	"dst-admin-go/internal/service/webLink"

	"github.com/gin-gonic/gin"
)

const (
	v2MaxKVValueBytes       = 1 << 20
	v2MaxWebLinkTitleRunes  = 128
	v2MaxWebLinkURLBytes    = 2048
	v2MaxWebLinkDimension   = 64
	v2MaxLobbyResponseBytes = 4 << 20
	v2LobbyTimeout          = 15 * time.Second

	v2LobbyServerListURL   = "http://dst.liuyh.com/index/serverlist/getserverlist.html"
	v2LobbyServerDetailURL = "http://dst.liuyh.com/index/serverlist/getserverdetail.html"
	v2LobbyList2URL        = "https://api.dstserverlist.top/api/list"
	v2LobbyDetail2BaseURL  = "https://api.dstserverlist.top/api/details/"
)

// V2IntegrationsHandler exposes v2 web-link, KV, AI/MCP and lobby proxy routes.
type V2IntegrationsHandler struct {
	webLinks *webLink.Service
	kv       *kv.Service
	ai       *aicontrol.Service
	audit    *audit.Service
	client   *http.Client
}

// NewV2IntegrationsHandler constructs a V2IntegrationsHandler. auditSvc may be nil.
func NewV2IntegrationsHandler(webLinkSvc *webLink.Service, kvSvc *kv.Service, aiSvc *aicontrol.Service, auditSvc *audit.Service) *V2IntegrationsHandler {
	return &V2IntegrationsHandler{
		webLinks: webLinkSvc,
		kv:       kvSvc,
		ai:       aiSvc,
		audit:    auditSvc,
		client:   &http.Client{Timeout: v2LobbyTimeout},
	}
}

// RegisterProtected mounts authenticated integration routes.
func (h *V2IntegrationsHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/web-links", h.ListWebLinks)
	p.POST("/web-links", h.CreateWebLink)
	p.PUT("/web-links/:id", h.UpdateWebLink)
	p.DELETE("/web-links", h.DeleteWebLink)

	p.GET("/kv", h.GetKV)
	p.GET("/kv/:key", h.GetKV)
	p.PUT("/kv", h.SetKV)
	p.POST("/kv", h.SetKV)
	p.DELETE("/kv", h.DeleteKV)
	p.DELETE("/kv/:key", h.DeleteKV)

	p.GET("/ai/tools", h.AITools)
	p.POST("/ai/call", h.AICall)
	p.POST("/mcp", h.MCP)

	p.POST("/lobby/servers", h.LobbyServers)
	p.POST("/lobby/servers/detail", h.LobbyServerDetail)
	p.GET("/lobby/servers2", h.LobbyServers2)
	p.GET("/lobby/servers/detail2", h.LobbyServerDetail2)
}

func v2IntegrationsRequireIdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func v2IntegrationsActor(c *gin.Context) string {
	actor := platformauth.GetUser(c)
	if strings.TrimSpace(actor) == "" {
		return "system"
	}
	return actor
}

func (h *V2IntegrationsHandler) recordAudit(c *gin.Context, action, target, detail, result, errorCode string) {
	if h == nil || h.audit == nil {
		return
	}
	_ = h.audit.Record(c.Request.Context(), audit.Entry{
		ClusterName: pkgcontext.GetClusterName(c),
		Actor:       v2IntegrationsActor(c),
		Action:      action,
		Target:      target,
		Detail:      detail,
		Result:      result,
		ErrorCode:   errorCode,
		RequestID:   pkgcontext.GetRequestID(c),
	})
}

func v2IntegrationsStringValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

// --- Web links ---

type v2WebLinkDTO struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Width     string    `json:"width"`
	Height    string    `json:"height"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func v2WebLinkToDTO(link *model.WebLink) v2WebLinkDTO {
	if link == nil {
		return v2WebLinkDTO{}
	}
	return v2WebLinkDTO{
		ID:        link.ID,
		Title:     link.Title,
		URL:       link.Url,
		Width:     link.Width,
		Height:    link.Height,
		CreatedAt: link.CreatedAt,
		UpdatedAt: link.UpdatedAt,
	}
}

type v2WebLinkRequest struct {
	Title  string `json:"title"`
	URL    string `json:"url"`
	Width  any    `json:"width"`
	Height any    `json:"height"`
}

func v2ValidateWebLink(req v2WebLinkRequest) (title, rawURL, width, height string, appErr *apperrors.AppError) {
	title = strings.TrimSpace(req.Title)
	if title == "" || utf8.RuneCountInString(title) > v2MaxWebLinkTitleRunes || strings.ContainsAny(title, "\x00\r\n") {
		return "", "", "", "", apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "title 不能为空且长度不能超过 128")
	}
	rawURL = strings.TrimSpace(req.URL)
	if rawURL == "" || len(rawURL) > v2MaxWebLinkURLBytes || strings.ContainsAny(rawURL, "\x00\r\n") {
		return "", "", "", "", apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "url 不能为空且长度不能超过 2048")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", "", "", "", apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "url 必须是有效的 http/https 地址")
	}
	width = strings.TrimSpace(v2IntegrationsStringValue(req.Width))
	height = strings.TrimSpace(v2IntegrationsStringValue(req.Height))
	if utf8.RuneCountInString(width) > v2MaxWebLinkDimension || utf8.RuneCountInString(height) > v2MaxWebLinkDimension {
		return "", "", "", "", apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "width 和 height 长度不能超过 64")
	}
	return title, rawURL, width, height, nil
}

func v2IntegrationsServiceFail(c *gin.Context, message string, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	response.Fail(c, apperrors.Internal(message, err))
}

func (h *V2IntegrationsHandler) ListWebLinks(c *gin.Context) {
	if h == nil || h.webLinks == nil {
		response.Fail(c, apperrors.Internal("外链服务未初始化", nil))
		return
	}
	links, err := h.webLinks.List()
	if err != nil {
		v2IntegrationsServiceFail(c, "获取外链列表失败", err)
		return
	}
	items := make([]v2WebLinkDTO, 0, len(links))
	for i := range links {
		items = append(items, v2WebLinkToDTO(&links[i]))
	}
	response.OK(c, gin.H{"items": items, "total": len(items)})
}

func (h *V2IntegrationsHandler) CreateWebLink(c *gin.Context) {
	if h == nil || h.webLinks == nil {
		response.Fail(c, apperrors.Internal("外链服务未初始化", nil))
		return
	}
	if !v2IntegrationsRequireIdempotencyKey(c) {
		return
	}
	var req v2WebLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	title, rawURL, width, height, appErr := v2ValidateWebLink(req)
	if appErr != nil {
		response.Fail(c, appErr)
		return
	}
	link, err := h.webLinks.Create(title, rawURL, width, height)
	if err != nil {
		h.recordAudit(c, "web-link.create", "", "", "failure", apperrors.ERR_INTERNAL)
		v2IntegrationsServiceFail(c, "保存外链失败", err)
		return
	}
	dto := v2WebLinkToDTO(link)
	h.recordAudit(c, "web-link.create", strconv.FormatUint(uint64(dto.ID), 10), "", "success", "")
	response.Created(c, dto)
}

func (h *V2IntegrationsHandler) UpdateWebLink(c *gin.Context) {
	if h == nil || h.webLinks == nil {
		response.Fail(c, apperrors.Internal("外链服务未初始化", nil))
		return
	}
	if !v2IntegrationsRequireIdempotencyKey(c) {
		return
	}
	id, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id == 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的外链 ID"))
		return
	}
	var req v2WebLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	title, rawURL, width, height, appErr := v2ValidateWebLink(req)
	if appErr != nil {
		response.Fail(c, appErr)
		return
	}
	links, err := h.webLinks.List()
	if err != nil {
		v2IntegrationsServiceFail(c, "查询外链失败", err)
		return
	}
	var existing *model.WebLink
	for i := range links {
		if links[i].ID == uint(id) {
			existing = &links[i]
			break
		}
	}
	if existing == nil {
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "外链不存在"))
		return
	}
	// webLink.Service currently exposes List/Create/Delete only. Replace the
	// record and restore the old one if creation fails.
	oldTitle, oldURL, oldWidth, oldHeight := existing.Title, existing.Url, existing.Width, existing.Height
	if err := h.webLinks.Delete(uint(id)); err != nil {
		v2IntegrationsServiceFail(c, "更新外链失败", err)
		return
	}
	link, err := h.webLinks.Create(title, rawURL, width, height)
	if err != nil {
		_, _ = h.webLinks.Create(oldTitle, oldURL, oldWidth, oldHeight)
		h.recordAudit(c, "web-link.update", strconv.FormatUint(id, 10), "", "failure", apperrors.ERR_INTERNAL)
		v2IntegrationsServiceFail(c, "更新外链失败", err)
		return
	}
	dto := v2WebLinkToDTO(link)
	h.recordAudit(c, "web-link.update", strconv.FormatUint(id, 10), "", "success", "")
	response.OK(c, dto)
}

func (h *V2IntegrationsHandler) DeleteWebLink(c *gin.Context) {
	if h == nil || h.webLinks == nil {
		response.Fail(c, apperrors.Internal("外链服务未初始化", nil))
		return
	}
	if !v2IntegrationsRequireIdempotencyKey(c) {
		return
	}
	rawID := strings.TrimSpace(c.Query("id"))
	if rawID == "" {
		rawID = strings.TrimSpace(c.Query("ID"))
	}
	id, err := strconv.ParseUint(rawID, 10, 64)
	if err != nil || id == 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的外链 ID"))
		return
	}
	if err := h.webLinks.Delete(uint(id)); err != nil {
		h.recordAudit(c, "web-link.delete", rawID, "", "failure", apperrors.ERR_INTERNAL)
		v2IntegrationsServiceFail(c, "删除外链失败", err)
		return
	}
	h.recordAudit(c, "web-link.delete", rawID, "", "success", "")
	response.OK(c, gin.H{"id": uint(id), "deleted": true})
}

// --- KV ---

func v2ValidateKVKey(key string) *apperrors.AppError {
	if key == "" || len(key) > 128 || !pkgvalidate.SafeName(key) {
		return apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 key")
	}
	return nil
}

func v2KVFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	msg := strings.TrimSpace(err.Error())
	if strings.Contains(msg, "无效") || strings.Contains(msg, "非法") || strings.Contains(msg, "过大") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, msg))
		return
	}
	response.Fail(c, apperrors.Internal("KV 操作失败", err))
}

func v2KVKeyFromRequest(c *gin.Context, allowBody bool) (string, bool) {
	key := strings.TrimSpace(c.Param("key"))
	if key == "" {
		key = strings.TrimSpace(c.Query("key"))
	}
	if key == "" && allowBody && c.Request.ContentLength > 0 {
		var body struct {
			Key string `json:"key"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
			return "", false
		}
		key = strings.TrimSpace(body.Key)
	}
	if key == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少 key 参数"))
		return "", false
	}
	if appErr := v2ValidateKVKey(key); appErr != nil {
		response.Fail(c, appErr)
		return "", false
	}
	return key, true
}

func (h *V2IntegrationsHandler) GetKV(c *gin.Context) {
	if h == nil || h.kv == nil {
		response.Fail(c, apperrors.Internal("KV 服务未初始化", nil))
		return
	}
	key, ok := v2KVKeyFromRequest(c, false)
	if !ok {
		return
	}
	value, err := h.kv.Get(key)
	if err != nil {
		v2KVFail(c, err)
		return
	}
	response.OK(c, gin.H{"key": key, "value": value})
}

func (h *V2IntegrationsHandler) SetKV(c *gin.Context) {
	if h == nil || h.kv == nil {
		response.Fail(c, apperrors.Internal("KV 服务未初始化", nil))
		return
	}
	if !v2IntegrationsRequireIdempotencyKey(c) {
		return
	}
	var body struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	key := strings.TrimSpace(body.Key)
	if appErr := v2ValidateKVKey(key); appErr != nil {
		response.Fail(c, appErr)
		return
	}
	if !utf8.ValidString(body.Value) || len(body.Value) > v2MaxKVValueBytes {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "value 非法或过大"))
		return
	}
	if err := h.kv.Set(key, body.Value); err != nil {
		h.recordAudit(c, "kv.set", key, "", "failure", apperrors.ERR_INTERNAL)
		v2KVFail(c, err)
		return
	}
	h.recordAudit(c, "kv.set", key, "", "success", "")
	response.OK(c, gin.H{"key": key, "value": body.Value})
}

func (h *V2IntegrationsHandler) DeleteKV(c *gin.Context) {
	if h == nil || h.kv == nil {
		response.Fail(c, apperrors.Internal("KV 服务未初始化", nil))
		return
	}
	if !v2IntegrationsRequireIdempotencyKey(c) {
		return
	}
	key, ok := v2KVKeyFromRequest(c, true)
	if !ok {
		return
	}
	// kv.Service exposes Get/Set only; clearing the value makes Get return ""
	// exactly like a missing key.
	if err := h.kv.Set(key, ""); err != nil {
		h.recordAudit(c, "kv.delete", key, "", "failure", apperrors.ERR_INTERNAL)
		v2KVFail(c, err)
		return
	}
	h.recordAudit(c, "kv.delete", key, "", "success", "")
	response.OK(c, gin.H{"key": key, "deleted": true})
}

// --- AI / MCP ---

func (h *V2IntegrationsHandler) AITools(c *gin.Context) {
	if h == nil || h.ai == nil {
		response.Fail(c, apperrors.Internal("AI 服务未初始化", nil))
		return
	}
	tools := h.ai.ListTools()
	if tools == nil {
		tools = []aicontrol.Tool{}
	}
	response.OK(c, gin.H{"items": tools, "total": len(tools)})
}

func v2AIFail(c *gin.Context, err error) {
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	msg := strings.TrimSpace(err.Error())
	if strings.HasPrefix(msg, "未知工具") || strings.HasPrefix(msg, "无效的") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, msg))
		return
	}
	response.Fail(c, apperrors.Internal("调用 AI 工具失败", err))
}

func (h *V2IntegrationsHandler) AICall(c *gin.Context) {
	if h == nil || h.ai == nil {
		response.Fail(c, apperrors.Internal("AI 服务未初始化", nil))
		return
	}
	if !v2IntegrationsRequireIdempotencyKey(c) {
		return
	}
	var body struct {
		Name      string                 `json:"name"`
		Arguments map[string]interface{} `json:"arguments"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "name 不能为空"))
		return
	}
	result, err := h.ai.Call(pkgcontext.GetClusterName(c), name, body.Arguments)
	if err != nil {
		v2AIFail(c, err)
		return
	}
	response.OK(c, result)
}

type v2MCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type v2MCPError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type v2MCPResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *v2MCPError     `json:"error,omitempty"`
}

func (h *V2IntegrationsHandler) MCP(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, v2MCPResponse{JSONRPC: "2.0", Error: &v2MCPError{Code: -32700, Message: "parse error"}})
		return
	}
	var req v2MCPRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusOK, v2MCPResponse{JSONRPC: "2.0", Error: &v2MCPError{Code: -32700, Message: "parse error"}})
		return
	}
	switch req.Method {
	case "initialize":
		c.JSON(http.StatusOK, v2MCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
				"serverInfo":      map[string]interface{}{"name": "dst-admin-go", "version": "1.0.0"},
			},
		})
	case "notifications/initialized":
		c.Status(http.StatusAccepted)
	case "tools/list":
		if h == nil || h.ai == nil {
			c.JSON(http.StatusOK, v2MCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &v2MCPError{Code: -32603, Message: "service unavailable"}})
			return
		}
		c.JSON(http.StatusOK, v2MCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]interface{}{"tools": h.ai.ListTools()},
		})
	case "tools/call":
		if h == nil || h.ai == nil {
			c.JSON(http.StatusOK, v2MCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &v2MCPError{Code: -32603, Message: "service unavailable"}})
			return
		}
		var params struct {
			Name      string                 `json:"name"`
			Arguments map[string]interface{} `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			c.JSON(http.StatusOK, v2MCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &v2MCPError{Code: -32602, Message: "invalid params"}})
			return
		}
		result, err := h.ai.Call(pkgcontext.GetClusterName(c), params.Name, params.Arguments)
		if err != nil {
			c.JSON(http.StatusOK, v2MCPResponse{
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
		c.JSON(http.StatusOK, v2MCPResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"content": []map[string]interface{}{{"type": "text", "text": string(text)}},
				"isError": false,
			},
		})
	default:
		c.JSON(http.StatusOK, v2MCPResponse{JSONRPC: "2.0", ID: req.ID, Error: &v2MCPError{Code: -32601, Message: "method not found"}})
	}
}

// --- Lobby proxy ---

func (h *V2IntegrationsHandler) lobbyJSON(c *gin.Context, method, target string, payload any) (json.RawMessage, *apperrors.AppError) {
	var reader io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求参数序列化失败")
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), method, target, reader)
	if err != nil {
		return nil, apperrors.New(http.StatusBadGateway, "ERR_LOBBY_UPSTREAM", "大厅服务地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	client := h.client
	if client == nil {
		client = &http.Client{Timeout: v2LobbyTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, apperrors.New(http.StatusBadGateway, "ERR_LOBBY_UPSTREAM", "请求大厅服务失败: "+err.Error())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apperrors.New(http.StatusBadGateway, "ERR_LOBBY_UPSTREAM", "大厅服务返回状态码 "+strconv.Itoa(resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, v2MaxLobbyResponseBytes+1))
	if err != nil {
		return nil, apperrors.New(http.StatusBadGateway, "ERR_LOBBY_UPSTREAM", "读取大厅服务响应失败")
	}
	if len(body) > v2MaxLobbyResponseBytes {
		return nil, apperrors.New(http.StatusBadGateway, "ERR_LOBBY_UPSTREAM", "大厅服务响应过大")
	}
	if !json.Valid(body) {
		return nil, apperrors.New(http.StatusBadGateway, "ERR_LOBBY_UPSTREAM", "大厅服务响应格式错误")
	}
	return json.RawMessage(body), nil
}

type v2LobbyServersRequest struct {
	Page          int    `json:"page"`
	Paginate      int    `json:"paginate"`
	SortType      string `json:"sortType"`
	SortWay       int    `json:"sortWay"`
	SearchType    int    `json:"searchType"`
	SearchContent string `json:"searchContent"`
	Mode          string `json:"mode"`
	Mod           *int   `json:"mod"`
	Season        string `json:"season"`
	Pvp           *int   `json:"pvp"`
	Password      *int   `json:"password"`
	World         *int   `json:"world"`
	PlayerPercent string `json:"playerPercent"`
}

func (h *V2IntegrationsHandler) LobbyServers(c *gin.Context) {
	var body v2LobbyServersRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	if body.Page < 0 || body.Paginate < 0 || body.Paginate > 100 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的分页参数"))
		return
	}
	if len(body.SortType) > 64 || len(body.SearchContent) > 128 || len(body.Mode) > 64 ||
		len(body.Season) > 64 || len(body.PlayerPercent) > 64 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "查询参数过长"))
		return
	}
	query := map[string]any{
		"page":        body.Page,
		"paginate":    body.Paginate,
		"sort_type":   body.SortType,
		"sort_way":    body.SortWay,
		"search_type": body.SearchType,
	}
	if body.SearchContent != "" {
		query["search_content"] = body.SearchContent
	}
	if body.Mode != "" {
		query["mode"] = body.Mode
	}
	if body.Season != "" {
		query["season"] = body.Season
	}
	if body.PlayerPercent != "" {
		query["playerpercent"] = body.PlayerPercent
	}
	if body.Mod != nil && *body.Mod != -1 {
		query["mod"] = *body.Mod
	}
	if body.Pvp != nil && *body.Pvp != -1 {
		query["pvp"] = *body.Pvp
	}
	if body.Password != nil && *body.Password != -1 {
		query["password"] = *body.Password
	}
	if body.World != nil && *body.World != -1 {
		query["world"] = *body.World
	}
	data, appErr := h.lobbyJSON(c, http.MethodPost, v2LobbyServerListURL, query)
	if appErr != nil {
		response.Fail(c, appErr)
		return
	}
	response.OK(c, data)
}

func (h *V2IntegrationsHandler) LobbyServerDetail(c *gin.Context) {
	var body struct {
		RowID  string `json:"rowId"`
		Region string `json:"region"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "invalid request body"))
		return
	}
	rowID := strings.TrimSpace(body.RowID)
	region := strings.TrimSpace(body.Region)
	if rowID == "" || len(rowID) > 128 || strings.ContainsAny(rowID, "\x00\r\n") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 rowId"))
		return
	}
	if len(region) > 64 || strings.ContainsAny(region, "\x00\r\n") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 region"))
		return
	}
	data, appErr := h.lobbyJSON(c, http.MethodPost, v2LobbyServerDetailURL, map[string]string{
		"rowId":  rowID,
		"region": region,
	})
	if appErr != nil {
		response.Fail(c, appErr)
		return
	}
	response.OK(c, data)
}

func (h *V2IntegrationsHandler) LobbyServers2(c *gin.Context) {
	page, err := strconv.Atoi(strings.TrimSpace(c.DefaultQuery("current", "1")))
	if err != nil || page < 1 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 current 参数"))
		return
	}
	pageSize, err := strconv.Atoi(strings.TrimSpace(c.DefaultQuery("pageSize", "10")))
	if err != nil || pageSize < 1 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 pageSize 参数"))
		return
	}
	if pageSize > 100 {
		pageSize = 100
	}
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		name = strings.TrimSpace(c.Query("Name"))
	}
	if len(name) > 128 || strings.ContainsAny(name, "\x00\r\n") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 name 参数"))
		return
	}
	u, err := url.Parse(v2LobbyList2URL)
	if err != nil {
		response.Fail(c, apperrors.Internal("大厅服务地址解析失败", err))
		return
	}
	q := u.Query()
	q.Set("page", strconv.Itoa(page))
	q.Set("pageCount", strconv.Itoa(pageSize))
	q.Set("name", name)
	u.RawQuery = q.Encode()
	data, appErr := h.lobbyJSON(c, http.MethodPost, u.String(), nil)
	if appErr != nil {
		response.Fail(c, appErr)
		return
	}
	response.OK(c, data)
}

func (h *V2IntegrationsHandler) LobbyServerDetail2(c *gin.Context) {
	rowID := strings.TrimSpace(c.Query("rowId"))
	if rowID == "" {
		rowID = strings.TrimSpace(c.Query("RowId"))
	}
	if rowID == "" || len(rowID) > 128 || strings.ContainsAny(rowID, "\x00\r\n") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 rowId"))
		return
	}
	data, appErr := h.lobbyJSON(c, http.MethodPost, v2LobbyDetail2BaseURL+url.PathEscape(rowID), nil)
	if appErr != nil {
		response.Fail(c, appErr)
		return
	}
	response.OK(c, data)
}
