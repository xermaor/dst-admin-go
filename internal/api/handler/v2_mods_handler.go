package handler

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"dst-admin-go/internal/model"
	pkgcontext "dst-admin-go/internal/pkg/context"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	platformauth "dst-admin-go/internal/platform/auth"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	platformvalidate "dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/mod"
	"dst-admin-go/internal/service/moddownload"

	"github.com/gin-gonic/gin"
)

// V2ModsHandler exposes the v2 mod management endpoints.
type V2ModsHandler struct {
	modSvc         *mod.ModService
	modDownloadSvc *moddownload.Service
	dstCfg         dstConfig.Config
}

// NewV2ModsHandler constructs a V2ModsHandler.
func NewV2ModsHandler(modSvc *mod.ModService, modDownloadSvc *moddownload.Service, dstCfg dstConfig.Config) *V2ModsHandler {
	return &V2ModsHandler{
		modSvc:         modSvc,
		modDownloadSvc: modDownloadSvc,
		dstCfg:         dstCfg,
	}
}

// RegisterProtected mounts authenticated mod routes.
func (h *V2ModsHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/mods", h.List)
	p.GET("/mods/search", h.Search)
	p.GET("/mods/catalog", h.Catalog)
	p.POST("/mods/catalog/:modId/install", h.InstallCatalogMod)
	p.GET("/mods/updates", h.CheckUpdates)
	p.GET("/mods/diagnostics", h.Diagnostics)
	p.GET("/mods/modinfo/:modId", h.GetModInfoFile)
	p.POST("/mods/modinfo", h.SaveModInfoFile)
	p.POST("/mods/modinfo/file", h.AddModInfoFile)
	p.PUT("/mods/modinfo", h.UpdateAllModInfos)
	p.PUT("/mods", h.UpdateAllModInfos)
	p.GET("/mods/ugc/acf", h.GetUgcAcf)
	p.DELETE("/mods/ugc", h.DeleteUgcModFile)
	p.DELETE("/mods/setup/workshop", h.DeleteSetupWorkshop)
	p.POST("/mods/repair-download", h.RepairDownload)
	p.POST("/mods/:modId", h.SubscribeMod)
	p.POST("/mods/:modId/install", h.SubscribeMod)
	p.GET("/mods/:modId", h.GetMod)
	p.GET("/mods/:modId/detail", h.GetModDetail)
	p.PUT("/mods/:modId", h.UpdateMod)
	p.DELETE("/mods/:modId", h.DeleteMod)
}

// requireV2IdempotencyKey enforces the Idempotency-Key contract shared by v2
// write handlers.
func requireV2IdempotencyKey(c *gin.Context) bool {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" || len(key) > 128 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "缺少或无效的 Idempotency-Key 请求头"))
		return false
	}
	return true
}

func v2Actor(c *gin.Context) string {
	if actor := strings.TrimSpace(platformauth.GetUser(c)); actor != "" {
		return actor
	}
	return "system"
}

func v2RequestID(c *gin.Context) string {
	if id := pkgcontext.GetRequestID(c); id != "" {
		return id
	}
	return c.GetString("request_id")
}

func v2ClusterName(c *gin.Context, cfg dstConfig.Config) string {
	if name := strings.TrimSpace(pkgcontext.GetClusterName(c)); name != "" {
		return name
	}
	if cfg != nil {
		if dstCfg, err := cfg.GetDstConfig(""); err == nil && strings.TrimSpace(dstCfg.Cluster) != "" {
			return strings.TrimSpace(dstCfg.Cluster)
		}
	}
	return "Cluster_1"
}

func firstV2Query(c *gin.Context, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(c.Query(name)); value != "" {
			return value
		}
	}
	return ""
}

func parseV2Pagination(c *gin.Context) (int, int, bool) {
	page, pageSize := 1, 20
	if raw := strings.TrimSpace(c.Query("page")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 page 参数"))
			return 0, 0, false
		}
		page = value
	}
	rawSize := strings.TrimSpace(c.Query("pageSize"))
	if rawSize == "" {
		rawSize = strings.TrimSpace(c.Query("size"))
	}
	if rawSize != "" {
		value, err := strconv.Atoi(rawSize)
		if err != nil || value < 0 {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 pageSize 参数"))
			return 0, 0, false
		}
		pageSize = value
	}
	page, pageSize = platformvalidate.Pagination(page, pageSize)
	return page, pageSize, true
}

func v2SlicePage[T any](items []T, page, pageSize int) []T {
	start := (page - 1) * pageSize
	if start >= len(items) {
		return []T{}
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

func modsFail(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "无效") || strings.Contains(msg, "非法") ||
		strings.Contains(msg, "不能为空") || strings.Contains(msg, "必须") ||
		strings.Contains(msg, "未配置") || strings.Contains(msg, "仅支持"):
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, msg))
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "record not found"):
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, msg))
	case strings.Contains(msg, "租约") || strings.Contains(msg, "正在处理") || strings.Contains(msg, "正在运行"):
		response.Fail(c, apperrors.Conflict(apperrors.ERR_LEASE_BUSY, msg))
	default:
		response.Fail(c, apperrors.Internal(msg, err))
	}
}

type v2ModInfoDTO struct {
	ID            uint           `json:"id,omitempty"`
	ModID         string         `json:"modId"`
	Name          string         `json:"name"`
	Auth          string         `json:"auth"`
	ConsumerAppid float64        `json:"consumerAppid"`
	CreatorAppid  float64        `json:"creatorAppid"`
	Description   string         `json:"description"`
	FileURL       string         `json:"fileUrl"`
	Img           string         `json:"img"`
	LastTime      float64        `json:"lastTime"`
	Version       string         `json:"version"`
	ModConfig     map[string]any `json:"modConfig"`
	Update        bool           `json:"update"`
}

func toV2ModInfoDTO(info *model.ModInfo) v2ModInfoDTO {
	if info == nil {
		return v2ModInfoDTO{ModConfig: map[string]any{}}
	}
	modConfig := map[string]any{}
	if strings.TrimSpace(info.ModConfig) != "" {
		_ = json.Unmarshal([]byte(info.ModConfig), &modConfig)
	}
	if modConfig == nil {
		modConfig = map[string]any{}
	}
	return v2ModInfoDTO{
		ID:            info.ID,
		ModID:         info.Modid,
		Name:          info.Name,
		Auth:          info.Auth,
		ConsumerAppid: info.ConsumerAppid,
		CreatorAppid:  info.CreatorAppid,
		Description:   info.Description,
		FileURL:       info.FileUrl,
		Img:           info.Img,
		LastTime:      info.LastTime,
		Version:       info.V,
		ModConfig:     modConfig,
		Update:        info.Update,
	}
}

type v2ModVoteDTO struct {
	Star int `json:"star"`
	Num  int `json:"num"`
}

type v2ModSearchItemDTO struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Author        string       `json:"author"`
	Description   string       `json:"description"`
	Time          int          `json:"time"`
	Subscriptions int          `json:"subscriptions"`
	Img           string       `json:"img"`
	FileURL       string       `json:"fileUrl"`
	Version       string       `json:"version"`
	LastTime      float64      `json:"lastTime"`
	ConsumerAppid float64      `json:"consumerAppid"`
	CreatorAppid  float64      `json:"creatorAppid"`
	Vote          v2ModVoteDTO `json:"vote"`
	Child         []string     `json:"child,omitempty"`
}

func toV2SearchItemDTO(item mod.ModInfo) v2ModSearchItemDTO {
	return v2ModSearchItemDTO{
		ID:            item.ID,
		Name:          item.Name,
		Author:        item.Author,
		Description:   item.Desc,
		Time:          item.Time,
		Subscriptions: item.Sub,
		Img:           item.Img,
		FileURL:       item.FileUrl,
		Version:       item.V,
		LastTime:      item.LastTime,
		ConsumerAppid: item.ConsumerAppid,
		CreatorAppid:  item.CreatorAppid,
		Vote:          v2ModVoteDTO{Star: item.Vote.Star, Num: item.Vote.Num},
		Child:         item.Child,
	}
}

func (h *V2ModsHandler) available(c *gin.Context) bool {
	if h == nil || h.modSvc == nil {
		response.Fail(c, apperrors.Internal("模组服务未初始化", nil))
		return false
	}
	return true
}

// List returns subscribed mods, or Steam search results when a search query is
// supplied.
func (h *V2ModsHandler) List(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize, ok := parseV2Pagination(c)
	if !ok {
		return
	}
	text := firstV2Query(c, "text", "q", "search", "keyword")
	if text != "" {
		h.search(c, text, page, pageSize)
		return
	}
	modInfos, err := h.modSvc.GetMyModList()
	if err != nil {
		modsFail(c, err)
		return
	}
	filter := strings.ToLower(firstV2Query(c, "modId", "filter", "name"))
	onlyUpdatable := strings.EqualFold(strings.TrimSpace(c.Query("updatable")), "true") || c.Query("updatable") == "1"
	items := make([]v2ModInfoDTO, 0, len(modInfos))
	for _, info := range modInfos {
		if filter != "" &&
			!strings.Contains(strings.ToLower(info.Modid), filter) &&
			!strings.Contains(strings.ToLower(info.Name), filter) {
			continue
		}
		if onlyUpdatable && !info.Update {
			continue
		}
		items = append(items, toV2ModInfoDTO(&info))
	}
	response.Paginated(c, v2SlicePage(items, page, pageSize), int64(len(items)), page, pageSize)
}

// Search searches Steam Workshop mods.
func (h *V2ModsHandler) Search(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize, ok := parseV2Pagination(c)
	if !ok {
		return
	}
	text := firstV2Query(c, "text", "q", "search", "keyword")
	h.search(c, text, page, pageSize)
}

func (h *V2ModsHandler) search(c *gin.Context, text string, page, pageSize int) {
	lang := c.DefaultQuery("lang", "zh")
	sortBy := c.DefaultQuery("sort", "hot")
	result, err := h.modSvc.SearchModList(text, page, pageSize, lang, sortBy)
	if err != nil {
		modsFail(c, err)
		return
	}
	items := make([]v2ModSearchItemDTO, 0, len(result.Data))
	for _, item := range result.Data {
		items = append(items, toV2SearchItemDTO(item))
	}
	effPage, effSize := result.Page, result.Size
	if effPage < 1 {
		effPage = page
	}
	if effSize < 1 {
		effSize = pageSize
	}
	response.Paginated(c, items, int64(result.Total), effPage, effSize)
}

// Catalog returns the built-in/remote catalog, optionally filtered or narrowed
// to a single mod via modId.
func (h *V2ModsHandler) Catalog(c *gin.Context) {
	if !h.available(c) {
		return
	}
	refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "true") || c.Query("refresh") == "1"
	result, err := h.modSvc.ListCatalog(c.Request.Context(), refresh)
	if err != nil {
		modsFail(c, err)
		return
	}
	if modID := strings.TrimSpace(strings.TrimPrefix(firstV2Query(c, "modId", "id"), "workshop-")); modID != "" {
		for i := range result.Entries {
			if strings.EqualFold(result.Entries[i].ModID, modID) {
				response.OK(c, result.Entries[i])
				return
			}
		}
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "模组不在目录中: "+modID))
		return
	}
	q := strings.ToLower(strings.TrimSpace(firstV2Query(c, "q", "search", "text")))
	category := strings.ToLower(strings.TrimSpace(c.Query("category")))
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	installedFilter, hasInstalled := parseOptionalBoolQuery(c.Query("installed"))
	updateFilter, hasUpdate := parseOptionalBoolQuery(c.Query("updateAvailable"))

	entries := make([]mod.CatalogEntry, 0, len(result.Entries))
	for _, entry := range result.Entries {
		if q != "" && !catalogEntryMatches(entry, q) {
			continue
		}
		if category != "" && !strings.EqualFold(entry.Category, category) {
			continue
		}
		if source != "" && !strings.EqualFold(entry.Source, source) {
			continue
		}
		if hasInstalled && entry.Installed != installedFilter {
			continue
		}
		if hasUpdate && entry.UpdateAvailable != updateFilter {
			continue
		}
		if entry.Tags == nil {
			entry.Tags = []string{}
		}
		entries = append(entries, entry)
	}
	filtered := mod.CatalogResult{
		Entries:     entries,
		Warnings:    result.Warnings,
		GeneratedAt: result.GeneratedAt,
	}
	if filtered.Warnings == nil {
		filtered.Warnings = []string{}
	}
	response.OK(c, filtered)
}

func parseOptionalBoolQuery(raw string) (bool, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, false
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return value, true
}

func catalogEntryMatches(entry mod.CatalogEntry, q string) bool {
	if strings.Contains(strings.ToLower(entry.ModID), q) ||
		strings.Contains(strings.ToLower(entry.Name), q) ||
		strings.Contains(strings.ToLower(entry.Description), q) ||
		strings.Contains(strings.ToLower(entry.Author), q) ||
		strings.Contains(strings.ToLower(entry.Category), q) {
		return true
	}
	for _, tag := range entry.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

// InstallCatalogMod installs a mod listed in the catalog.
func (h *V2ModsHandler) InstallCatalogMod(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	lang := c.DefaultQuery("lang", "zh")
	result, err := h.modSvc.InstallCatalogMod(c.Request.Context(), clusterName, lang, c.Param("modId"))
	if err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, result)
}

// CheckUpdates compares subscribed mods against Steam metadata.
func (h *V2ModsHandler) CheckUpdates(c *gin.Context) {
	if !h.available(c) {
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	lang := c.DefaultQuery("lang", "zh")
	result, err := h.modSvc.CheckModUpdates(clusterName, lang)
	if err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, result)
}

// Diagnostics checks modoverrides.lua for one world.
func (h *V2ModsHandler) Diagnostics(c *gin.Context) {
	if !h.available(c) {
		return
	}
	levelName := firstV2Query(c, "levelName", "uuid")
	if !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName 参数"))
		return
	}
	report, err := h.modSvc.Diagnose(v2ClusterName(c, h.dstCfg), levelName)
	if err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, report)
}

// SubscribeMod installs/refreshes a mod by Workshop ID (legacy POST
// /api/mod/:modId).
func (h *V2ModsHandler) SubscribeMod(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	modID := strings.TrimSpace(c.Param("modId"))
	if modID == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "modId 不能为空"))
		return
	}
	lang := c.DefaultQuery("lang", "zh")
	info, err := h.modSvc.SubscribeModByModId(v2ClusterName(c, h.dstCfg), modID, lang)
	if err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, toV2ModInfoDTO(info))
}

// GetMod returns a locally recorded mod.
func (h *V2ModsHandler) GetMod(c *gin.Context) {
	h.getModDetail(c)
}

// GetModDetail returns a locally recorded mod.
func (h *V2ModsHandler) GetModDetail(c *gin.Context) {
	h.getModDetail(c)
}

func (h *V2ModsHandler) getModDetail(c *gin.Context) {
	if !h.available(c) {
		return
	}
	modID := strings.TrimSpace(c.Param("modId"))
	if modID == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "modId 不能为空"))
		return
	}
	info, err := h.modSvc.GetModByModId(modID)
	if err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, toV2ModInfoDTO(info))
}

// UpdateMod forces a mod update/download.
func (h *V2ModsHandler) UpdateMod(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	modID := strings.TrimSpace(c.Param("modId"))
	if modID == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "modId 不能为空"))
		return
	}
	lang := c.DefaultQuery("lang", "zh")
	info, err := h.modSvc.UpdateMod(v2ClusterName(c, h.dstCfg), modID, lang)
	if err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, toV2ModInfoDTO(info))
}

// DeleteMod removes a mod record and its local files.
func (h *V2ModsHandler) DeleteMod(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	modID := strings.TrimSpace(c.Param("modId"))
	if modID == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "modId 不能为空"))
		return
	}
	if err := h.modSvc.DeleteMod(v2ClusterName(c, h.dstCfg), modID); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, gin.H{"modId": modID, "deleted": true})
}

// UpdateAllModInfos refreshes metadata for all subscribed mods.
func (h *V2ModsHandler) UpdateAllModInfos(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	lang := c.DefaultQuery("lang", "zh")
	if err := h.modSvc.UpdateAllModInfos(v2ClusterName(c, h.dstCfg), lang); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, gin.H{"updated": true})
}

// GetModInfoFile returns the stored mod info record.
func (h *V2ModsHandler) GetModInfoFile(c *gin.Context) {
	h.getModDetail(c)
}

type v2ModInfoInput struct {
	ModID         string          `json:"modId"`
	Name          string          `json:"name"`
	Auth          string          `json:"auth"`
	ConsumerAppid float64         `json:"consumerAppid"`
	CreatorAppid  float64         `json:"creatorAppid"`
	Description   string          `json:"description"`
	FileURL       string          `json:"fileUrl"`
	Img           string          `json:"img"`
	LastTime      float64         `json:"lastTime"`
	Version       string          `json:"version"`
	ModConfig     json.RawMessage `json:"modConfig"`
	Update        bool            `json:"update"`
}

func decodeModConfigRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err == nil {
			return text
		}
	}
	return string(trimmed)
}

// SaveModInfoFile upserts a mod info record.
func (h *V2ModsHandler) SaveModInfoFile(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body v2ModInfoInput
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	if strings.TrimSpace(body.ModID) == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "modId 不能为空"))
		return
	}
	record := &model.ModInfo{
		Modid:         strings.TrimSpace(body.ModID),
		Name:          body.Name,
		Auth:          body.Auth,
		ConsumerAppid: body.ConsumerAppid,
		CreatorAppid:  body.CreatorAppid,
		Description:   body.Description,
		FileUrl:       body.FileURL,
		Img:           body.Img,
		LastTime:      body.LastTime,
		V:             body.Version,
		ModConfig:     decodeModConfigRaw(body.ModConfig),
		Update:        body.Update,
	}
	if err := h.modSvc.SaveModInfo(record); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, toV2ModInfoDTO(record))
}

// AddModInfoFile creates a mod directory/modinfo.lua and DB record manually.
func (h *V2ModsHandler) AddModInfoFile(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var payload struct {
		WorkshopID string `json:"workshopId"`
		Modinfo    string `json:"modinfo"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "参数解析失败"))
		return
	}
	workshopID := strings.TrimSpace(payload.WorkshopID)
	if workshopID == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "workshopId 不能为空"))
		return
	}
	if !pkgvalidate.WorkshopID(workshopID) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "workshopId 无效"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	if h.dstCfg == nil {
		response.Fail(c, apperrors.Internal("配置服务未初始化", nil))
		return
	}
	config, err := h.dstCfg.GetDstConfig(clusterName)
	if err != nil {
		modsFail(c, err)
		return
	}
	lang := c.DefaultQuery("lang", "zh")
	if err := h.modSvc.AddModInfo(clusterName, lang, workshopID, payload.Modinfo, config.Mod_download_path); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, gin.H{"workshopId": workshopID, "added": true})
}

// GetUgcAcf returns UGC mod ACF entries for a world.
func (h *V2ModsHandler) GetUgcAcf(c *gin.Context) {
	if !h.available(c) {
		return
	}
	levelName := strings.TrimSpace(c.Query("levelName"))
	if !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName 参数"))
		return
	}
	items, err := h.modSvc.GetUgcModInfo(v2ClusterName(c, h.dstCfg), levelName)
	if err != nil {
		modsFail(c, err)
		return
	}
	if items == nil {
		items = []mod.WorkshopItemDetail{}
	}
	response.OK(c, gin.H{"items": items})
}

// DeleteUgcModFile removes a downloaded UGC mod file.
func (h *V2ModsHandler) DeleteUgcModFile(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	levelName := strings.TrimSpace(c.Query("levelName"))
	if !pkgvalidate.SafeName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 levelName 参数"))
		return
	}
	workshopID := strings.TrimSpace(c.Query("workshopId"))
	if !pkgvalidate.WorkshopID(workshopID) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无效的 workshopId 参数"))
		return
	}
	if err := h.modSvc.DeleteUgcModFile(v2ClusterName(c, h.dstCfg), levelName, workshopID); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, gin.H{"workshopId": workshopID, "deleted": true})
}

// DeleteSetupWorkshop removes all workshop mod files.
func (h *V2ModsHandler) DeleteSetupWorkshop(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	if err := h.modSvc.DeleteSetupWorkshop(v2ClusterName(c, h.dstCfg)); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, gin.H{"deleted": true})
}

// RepairDownload repairs DST mod download libraries from SteamCMD.
func (h *V2ModsHandler) RepairDownload(c *gin.Context) {
	if h == nil || h.modDownloadSvc == nil {
		response.Fail(c, apperrors.Internal("模组下载修复服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	if err := h.modDownloadSvc.Repair(v2ClusterName(c, h.dstCfg)); err != nil {
		modsFail(c, err)
		return
	}
	response.OK(c, gin.H{"repaired": true})
}
