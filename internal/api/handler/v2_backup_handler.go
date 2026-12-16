package handler

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/savehealth"

	"github.com/gin-gonic/gin"
)

// V2BackupHandler exposes v2 backup and save-health endpoints.
type V2BackupHandler struct {
	backupSvc     *backup.BackupService
	saveHealthSvc *savehealth.Service
	dstCfg        dstConfig.Config
	audits        *audit.Service
}

// NewV2BackupHandler constructs a V2BackupHandler. An optional audit service
// may be supplied to record dangerous backup operations.
func NewV2BackupHandler(backupSvc *backup.BackupService, saveHealthSvc *savehealth.Service, dstCfg dstConfig.Config, audits ...*audit.Service) *V2BackupHandler {
	h := &V2BackupHandler{
		backupSvc:     backupSvc,
		saveHealthSvc: saveHealthSvc,
		dstCfg:        dstCfg,
	}
	if len(audits) > 0 {
		h.audits = audits[0]
	}
	return h
}

// RegisterProtected mounts authenticated backup and save-health routes.
func (h *V2BackupHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/backups", h.List)
	p.POST("/backups", h.Create)
	p.DELETE("/backups", h.Delete)
	p.PUT("/backups", h.Rename)
	p.PUT("/backups/rename", h.Rename)
	p.POST("/backups/restore", h.Restore)
	p.GET("/backups/download", h.Download)
	p.POST("/backups/upload", h.Upload)
	p.GET("/backups/snapshot/setting", h.GetSnapshotSetting)
	p.PUT("/backups/snapshot/setting", h.SaveSnapshotSetting)
	p.GET("/backups/snapshots", h.SnapshotList)
	p.GET("/backups/snapshot/list", h.SnapshotList)
	p.GET("/save-health", h.SaveHealth)
}

func (h *V2BackupHandler) available(c *gin.Context) bool {
	if h == nil || h.backupSvc == nil {
		response.Fail(c, apperrors.Internal("备份服务未初始化", nil))
		return false
	}
	return true
}

func v2Audit(a *audit.Service, c *gin.Context, clusterName, action, target, detail string, resultErr error) {
	if a == nil {
		return
	}
	entry := audit.Entry{
		ClusterName: clusterName,
		Actor:       v2Actor(c),
		Action:      action,
		Target:      target,
		Detail:      detail,
		Result:      "success",
		RequestID:   v2RequestID(c),
	}
	if resultErr != nil {
		entry.Result = "failed"
		if appErr, ok := apperrors.As(resultErr); ok {
			entry.ErrorCode = appErr.ErrorCode
		} else {
			entry.ErrorCode = apperrors.ERR_INTERNAL
		}
		if entry.Detail == "" {
			entry.Detail = resultErr.Error()
		} else {
			entry.Detail += ": " + resultErr.Error()
		}
	}
	if err := a.Record(c.Request.Context(), entry); err != nil {
		slog.Error("audit record failed", "action", action, "error", err)
	}
}

func backupFail(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "请先停止") || strings.Contains(msg, "运行中"):
		response.Fail(c, apperrors.Conflict(apperrors.ERR_GAME_RUNNING, msg))
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "record not found"):
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, msg))
	case strings.Contains(msg, "只允许") || strings.Contains(msg, "非法") ||
		strings.Contains(msg, "无效") || strings.Contains(msg, "不能为空") ||
		strings.Contains(msg, "未配置") || strings.Contains(msg, "请先"):
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, msg))
	default:
		response.Fail(c, apperrors.Internal(msg, err))
	}
}

type v2BackupInfoDTO struct {
	FileName   string    `json:"fileName"`
	FileSize   int64     `json:"fileSize"`
	CreateTime time.Time `json:"createTime"`
	Time       int64     `json:"time"`
}

func toV2BackupDTO(info backup.BackupInfo) v2BackupInfoDTO {
	return v2BackupInfoDTO{
		FileName:   info.FileName,
		FileSize:   info.FileSize,
		CreateTime: info.CreateTime,
		Time:       info.Time,
	}
}

// List returns backups for the current cluster with optional filtering and
// pagination.
func (h *V2BackupHandler) List(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize, ok := parseV2Pagination(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	clusterName := v2ClusterName(c, h.dstCfg)
	list, err := h.backupSvc.GetBackupList(clusterName)
	if err != nil {
		backupFail(c, err)
		return
	}
	q := strings.ToLower(firstV2Query(c, "q", "search", "name"))
	snapshotOnly := false
	if raw := strings.TrimSpace(c.Query("snapshot")); raw != "" {
		snapshotOnly = strings.EqualFold(raw, "true") || raw == "1"
	}
	items := make([]v2BackupInfoDTO, 0, len(list))
	for _, info := range list {
		if snapshotOnly && !isSnapshotBackupName(info.FileName) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(info.FileName), q) {
			continue
		}
		items = append(items, toV2BackupDTO(info))
	}
	response.Paginated(c, v2SlicePage(items, page, pageSize), int64(len(items)), page, pageSize)
}

func isSnapshotBackupName(name string) bool {
	return strings.HasPrefix(name, "(snapshot)")
}

// SnapshotList returns snapshot backups for the current cluster.
func (h *V2BackupHandler) SnapshotList(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize, ok := parseV2Pagination(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	clusterName := v2ClusterName(c, h.dstCfg)
	list, err := h.backupSvc.GetBackupList(clusterName)
	if err != nil {
		backupFail(c, err)
		return
	}
	items := make([]v2BackupInfoDTO, 0)
	for _, info := range list {
		if isSnapshotBackupName(info.FileName) && strings.Contains(info.FileName, clusterName) {
			items = append(items, toV2BackupDTO(info))
		}
	}
	response.Paginated(c, v2SlicePage(items, page, pageSize), int64(len(items)), page, pageSize)
}

// Create creates a backup archive.
func (h *V2BackupHandler) Create(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body struct {
		BackupName string `json:"backupName"`
	}
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	backupName := strings.TrimSpace(body.BackupName)
	if backupName == "" {
		backupName = strings.TrimSpace(firstV2Query(c, "backupName", "name"))
	}
	if backupName == "" {
		backupName = h.backupSvc.GenGameBackUpName(clusterName)
	}
	err := h.backupSvc.CreateBackup(clusterName, backupName)
	v2Audit(h.audits, c, clusterName, "backup.create", backupName, "", err)
	if err != nil {
		backupFail(c, err)
		return
	}
	response.Created(c, gin.H{"backupName": backupName})
}

// Delete removes one or more backup archives.
func (h *V2BackupHandler) Delete(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body struct {
		FileNames []string `json:"fileNames"`
		Names     []string `json:"names"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "参数解析失败"))
		return
	}
	fileNames := body.FileNames
	if len(fileNames) == 0 {
		fileNames = body.Names
	}
	if len(fileNames) == 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "fileNames 不能为空"))
		return
	}
	for i := range fileNames {
		fileNames[i] = strings.TrimSpace(fileNames[i])
		if !pkgvalidate.BackupZipName(fileNames[i]) {
			response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "非法备份文件名: "+fileNames[i]))
			return
		}
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	err := h.backupSvc.DeleteBackup(clusterName, fileNames)
	v2Audit(h.audits, c, clusterName, "backup.delete", strings.Join(fileNames, ","), "", err)
	if err != nil {
		backupFail(c, err)
		return
	}
	response.OK(c, gin.H{"deleted": fileNames})
}

// Rename renames a backup archive.
func (h *V2BackupHandler) Rename(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body struct {
		FileName string `json:"fileName"`
		NewName  string `json:"newName"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "参数解析失败"))
		return
	}
	fileName := strings.TrimSpace(body.FileName)
	newName := strings.TrimSpace(body.NewName)
	if fileName == "" || newName == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "fileName 和 newName 不能为空"))
		return
	}
	if !pkgvalidate.BackupZipName(fileName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "非法备份文件名"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	err := h.backupSvc.RenameBackup(clusterName, fileName, newName)
	v2Audit(h.audits, c, clusterName, "backup.rename", fileName+" -> "+newName, "", err)
	if err != nil {
		backupFail(c, err)
		return
	}
	response.OK(c, gin.H{"fileName": newName})
}

// Restore restores a backup archive after explicit confirmation.
func (h *V2BackupHandler) Restore(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body struct {
		BackupName string `json:"backupName"`
		FileName   string `json:"fileName"`
		Confirm    bool   `json:"confirm"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求体格式错误"))
		return
	}
	if !body.Confirm {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_CONFIRM_REQUIRED, "恢复备份需要 confirm=true 确认"))
		return
	}
	backupName := strings.TrimSpace(body.BackupName)
	if backupName == "" {
		backupName = strings.TrimSpace(body.FileName)
	}
	if backupName == "" {
		backupName = strings.TrimSpace(firstV2Query(c, "backupName", "fileName"))
	}
	if backupName == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "backupName 不能为空"))
		return
	}
	if !pkgvalidate.BackupZipName(backupName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "只允许恢复 .zip 备份文件"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	err := h.backupSvc.RestoreBackup(clusterName, backupName)
	v2Audit(h.audits, c, clusterName, "backup.restore", backupName, "", err)
	if err != nil {
		backupFail(c, err)
		return
	}
	response.OK(c, gin.H{"restored": backupName})
}

// Download streams a backup archive (binary response, no envelope).
func (h *V2BackupHandler) Download(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if strings.TrimSpace(c.Query("fileName")) == "" {
		if fallback := strings.TrimSpace(firstV2Query(c, "backupName", "name")); fallback != "" {
			query := c.Request.URL.Query()
			query.Set("fileName", fallback)
			c.Request.URL.RawQuery = query.Encode()
		}
	}
	c.Set("cluster_name", v2ClusterName(c, h.dstCfg))
	h.backupSvc.DownloadBackup(c)
}

// Upload accepts a multipart ZIP backup.
func (h *V2BackupHandler) Upload(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	c.Set("cluster_name", clusterName)
	if !h.backupSvc.UploadBackup(c) {
		return
	}
	fileName := ""
	if c.Request.MultipartForm != nil {
		if files := c.Request.MultipartForm.File["file"]; len(files) > 0 {
			fileName = files[0].Filename
		}
	}
	v2Audit(h.audits, c, clusterName, "backup.upload", fileName, "", nil)
	response.Created(c, gin.H{"fileName": fileName, "uploaded": true})
}

type v2SnapshotSettingDTO struct {
	ID           uint   `json:"id,omitempty"`
	Name         string `json:"name"`
	Enable       int    `json:"enable"`
	Interval     int    `json:"interval"`
	MaxSnapshots int    `json:"maxSnapshots"`
	IsCSave      int    `json:"isCSave"`
}

// GetSnapshotSetting returns auto snapshot settings.
func (h *V2BackupHandler) GetSnapshotSetting(c *gin.Context) {
	if !h.available(c) {
		return
	}
	setting, err := h.backupSvc.GetSnapshotSetting()
	if err != nil {
		backupFail(c, err)
		return
	}
	response.OK(c, v2SnapshotSettingDTO{
		ID:           setting.ID,
		Name:         setting.Name,
		Enable:       setting.Enable,
		Interval:     setting.Interval,
		MaxSnapshots: setting.MaxSnapshots,
		IsCSave:      setting.IsCSave,
	})
}

// SaveSnapshotSetting updates auto snapshot settings.
func (h *V2BackupHandler) SaveSnapshotSetting(c *gin.Context) {
	if !h.available(c) {
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body v2SnapshotSettingDTO
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "参数错误"))
		return
	}
	saved, err := h.backupSvc.SaveSnapshotSetting(model.BackupSnapshot{
		Name:         body.Name,
		Enable:       body.Enable,
		Interval:     body.Interval,
		MaxSnapshots: body.MaxSnapshots,
		IsCSave:      body.IsCSave,
	})
	if err != nil {
		backupFail(c, err)
		return
	}
	response.OK(c, v2SnapshotSettingDTO{
		ID:           saved.ID,
		Name:         saved.Name,
		Enable:       saved.Enable,
		Interval:     saved.Interval,
		MaxSnapshots: saved.MaxSnapshots,
		IsCSave:      saved.IsCSave,
	})
}

type v2SaveHealthDTO struct {
	Status        string                   `json:"status"`
	Healthy       bool                     `json:"healthy"`
	ClusterName   string                   `json:"clusterName"`
	ClusterDir    string                   `json:"clusterDir"`
	CheckedAt     time.Time                `json:"checkedAt"`
	HasClusterIni bool                     `json:"hasClusterIni"`
	HasToken      bool                     `json:"hasToken"`
	HasLevelJSON  bool                     `json:"hasLevelJSON"`
	HasModSetup   bool                     `json:"hasModSetup"`
	Levels        []savehealth.LevelReport `json:"levels"`
	Issues        []string                 `json:"issues"`
	Warnings      []string                 `json:"warnings"`
}

// SaveHealth checks the current cluster's save health.
func (h *V2BackupHandler) SaveHealth(c *gin.Context) {
	if h == nil || h.saveHealthSvc == nil {
		response.Fail(c, apperrors.Internal("存档健康检查服务未初始化", nil))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	report, err := h.saveHealthSvc.Check(clusterName)
	if err != nil {
		backupFail(c, err)
		return
	}
	status := "unhealthy"
	if report.Healthy {
		status = "healthy"
	}
	levels := report.Levels
	if levels == nil {
		levels = []savehealth.LevelReport{}
	}
	issues := report.Issues
	if issues == nil {
		issues = []string{}
	}
	warnings := report.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	response.OK(c, v2SaveHealthDTO{
		Status:        status,
		Healthy:       report.Healthy,
		ClusterName:   report.ClusterName,
		ClusterDir:    report.ClusterDir,
		CheckedAt:     report.CheckedAt,
		HasClusterIni: report.HasClusterIni,
		HasToken:      report.HasToken,
		HasLevelJSON:  report.HasLevelJSON,
		HasModSetup:   report.HasModSetup,
		Levels:        levels,
		Issues:        issues,
		Warnings:      warnings,
	})
}
