package handler

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/response"
	"dst-admin-go/internal/service/autoCheck"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/schedule"

	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
)

// V2AutomationHandler exposes v2 scheduled task, auto-check and FL patch
// endpoints.
type V2AutomationHandler struct {
	scheduleSvc  *schedule.ScheduleService
	autoCheckSvc *autoCheck.Service
	patchSvc     *flpatch.Service
	jobsSvc      *jobs.Service
	dstCfg       dstConfig.Config
	audits       *audit.Service
}

// NewV2AutomationHandler constructs a V2AutomationHandler. dstCfg is the
// fallback source of the active cluster when no cluster middleware context is
// set; an optional audit service may be supplied to record write actions.
func NewV2AutomationHandler(
	scheduleSvc *schedule.ScheduleService,
	autoCheckSvc *autoCheck.Service,
	patchSvc *flpatch.Service,
	jobsSvc *jobs.Service,
	dstCfg dstConfig.Config,
	audits ...*audit.Service,
) *V2AutomationHandler {
	h := &V2AutomationHandler{
		scheduleSvc:  scheduleSvc,
		autoCheckSvc: autoCheckSvc,
		patchSvc:     patchSvc,
		jobsSvc:      jobsSvc,
		dstCfg:       dstCfg,
	}
	if len(audits) > 0 {
		h.audits = audits[0]
	}
	return h
}

// RegisterProtected mounts authenticated automation routes.
func (h *V2AutomationHandler) RegisterProtected(p *gin.RouterGroup) {
	p.GET("/tasks", h.ListTasks)
	p.POST("/tasks", h.CreateTask)
	p.DELETE("/tasks", h.DeleteTask)
	p.DELETE("/tasks/:jobId", h.DeleteTask)
	p.GET("/tasks/time", h.TaskTime)
	p.GET("/tasks/instruct", h.TaskInstruct)
	p.GET("/auto-check", h.ListAutoCheck)
	p.POST("/auto-check", h.SaveAutoCheck)
	p.DELETE("/auto-check", h.DisableAutoCheck)
	p.GET("/fl-patch", h.FLPatchStatus)
	p.PUT("/fl-patch/enabled", h.SetFLPatchEnabled)
	p.PUT("/fl-patch/config", h.SaveFLPatchConfig)
	p.POST("/fl-patch/install", h.InstallFLPatch)
}

func automationFail(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "未启动"):
		response.Fail(c, apperrors.New(http.StatusServiceUnavailable, apperrors.ERR_INTERNAL, msg))
	case strings.Contains(msg, "不能为空") || strings.Contains(msg, "无效") ||
		strings.Contains(msg, "非法") || strings.Contains(msg, "格式错误") ||
		strings.Contains(msg, "必须") || strings.Contains(msg, "只允许"):
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, msg))
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "record not found"):
		response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, msg))
	default:
		response.Fail(c, apperrors.Internal(msg, err))
	}
}

func flPatchFail(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if _, ok := apperrors.As(err); ok {
		response.Fail(c, err)
		return
	}
	response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, err.Error()))
}

type v2ScheduledTaskDTO struct {
	JobID        int        `json:"jobId"`
	ClusterName  string     `json:"clusterName"`
	LevelName    string     `json:"levelName"`
	UUID         string     `json:"uuid"`
	Cron         string     `json:"cron"`
	Category     string     `json:"category"`
	Comment      string     `json:"comment"`
	Announcement string     `json:"announcement"`
	Next         *time.Time `json:"next,omitempty"`
	Prev         *time.Time `json:"prev,omitempty"`
	Valid        bool       `json:"valid"`
}

func mapV2String(m map[string]any, key string) string {
	if value, ok := m[key].(string); ok {
		return value
	}
	return ""
}

func mapV2Int(m map[string]any, key string) int {
	switch value := m[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case uint:
		return int(value)
	case float64:
		return int(value)
	}
	return 0
}

func mapV2Bool(m map[string]any, key string) bool {
	if value, ok := m[key].(bool); ok {
		return value
	}
	return false
}

func mapV2Time(m map[string]any, key string) *time.Time {
	switch value := m[key].(type) {
	case time.Time:
		t := value
		return &t
	case *time.Time:
		return value
	}
	return nil
}

func toV2ScheduledTaskDTO(m map[string]any) v2ScheduledTaskDTO {
	return v2ScheduledTaskDTO{
		JobID:        mapV2Int(m, "jobId"),
		ClusterName:  mapV2String(m, "clusterName"),
		LevelName:    mapV2String(m, "levelName"),
		UUID:         mapV2String(m, "uuid"),
		Cron:         mapV2String(m, "cron"),
		Category:     mapV2String(m, "category"),
		Comment:      mapV2String(m, "comment"),
		Announcement: mapV2String(m, "announcement"),
		Next:         mapV2Time(m, "next"),
		Prev:         mapV2Time(m, "prev"),
		Valid:        mapV2Bool(m, "valid"),
	}
}

type v2TaskInstructDTO struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// ListTasks returns scheduled tasks registered in the scheduler.
func (h *V2AutomationHandler) ListTasks(c *gin.Context) {
	if h == nil || h.scheduleSvc == nil {
		response.Fail(c, apperrors.Internal("调度服务未初始化", nil))
		return
	}
	raw := h.scheduleSvc.GetJobs()
	items := make([]v2ScheduledTaskDTO, 0, len(raw))
	for _, entry := range raw {
		items = append(items, toV2ScheduledTaskDTO(entry))
	}
	response.OK(c, gin.H{"items": items})
}

// TaskInstruct returns available task instruction/category metadata.
func (h *V2AutomationHandler) TaskInstruct(c *gin.Context) {
	if h == nil || h.scheduleSvc == nil {
		response.Fail(c, apperrors.Internal("调度服务未初始化", nil))
		return
	}
	raw := h.scheduleSvc.GetInstructList()
	items := make([]v2TaskInstructDTO, 0, len(raw))
	for _, entry := range raw {
		for key, label := range entry {
			items = append(items, v2TaskInstructDTO{Key: key, Label: label})
		}
	}
	response.OK(c, gin.H{"items": items})
}

// TaskTime returns the current server unix time in milliseconds.
func (h *V2AutomationHandler) TaskTime(c *gin.Context) {
	response.OK(c, gin.H{"unixMs": time.Now().UnixMilli()})
}

type v2JobTaskInput struct {
	LevelName    string `json:"levelName"`
	UUID         string `json:"uuid"`
	Cron         string `json:"cron"`
	Category     string `json:"category"`
	Comment      string `json:"comment"`
	Announcement string `json:"announcement"`
	Sleep        int    `json:"sleep"`
	Times        int    `json:"times"`
	Script       int    `json:"script"`
}

// CreateTask creates a scheduled task. The cluster always comes from the
// authenticated request context, never from the request body.
func (h *V2AutomationHandler) CreateTask(c *gin.Context) {
	if h == nil || h.scheduleSvc == nil {
		response.Fail(c, apperrors.Internal("调度服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var body v2JobTaskInput
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "请求参数错误"))
		return
	}
	levelName := strings.TrimSpace(body.LevelName)
	if levelName != "" && !pkgvalidate.DisplayName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "levelName 不能为空，且不能包含路径分隔符或 .."))
		return
	}
	uuid := strings.TrimSpace(body.UUID)
	if uuid != "" && !pkgvalidate.SafeName(uuid) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "uuid 无效"))
		return
	}
	cronExpr := schedule.TaskCron(strings.TrimSpace(body.Cron))
	if cronExpr == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "cron 表达式不能为空"))
		return
	}
	if _, err := cron.ParseStandard(cronExpr); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "cron 表达式格式错误: "+err.Error()))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	task := &model.JobTask{
		ClusterName:  clusterName,
		LevelName:    levelName,
		Uuid:         uuid,
		Cron:         cronExpr,
		Category:     strings.TrimSpace(body.Category),
		Comment:      body.Comment,
		Announcement: body.Announcement,
		Sleep:        body.Sleep,
		Times:        body.Times,
		Script:       body.Script,
	}
	if err := h.scheduleSvc.CreateJobTask(task); err != nil {
		v2Audit(h.audits, c, clusterName, "task.create", task.Uuid, "", err)
		automationFail(c, err)
		return
	}
	jobID := int(task.ID)
	var jobDTO any = v2ScheduledTaskDTO{
		JobID:        jobID,
		ClusterName:  task.ClusterName,
		LevelName:    task.LevelName,
		UUID:         task.Uuid,
		Cron:         task.Cron,
		Category:     task.Category,
		Comment:      task.Comment,
		Announcement: task.Announcement,
		Valid:        true,
	}
	for _, entry := range h.scheduleSvc.GetJobs() {
		if mapV2String(entry, "clusterName") == task.ClusterName &&
			mapV2String(entry, "uuid") == task.Uuid &&
			mapV2String(entry, "cron") == task.Cron &&
			mapV2String(entry, "category") == task.Category &&
			mapV2String(entry, "comment") == task.Comment {
			if id := mapV2Int(entry, "jobId"); id > 0 {
				jobID = id
				jobDTO = toV2ScheduledTaskDTO(entry)
			}
			break
		}
	}
	v2Audit(h.audits, c, clusterName, "task.create", task.Uuid, "cron="+task.Cron, nil)
	response.Accepted(c, gin.H{"jobId": jobID, "job": jobDTO})
}

// DeleteTask deletes a scheduled task by scheduler job id.
func (h *V2AutomationHandler) DeleteTask(c *gin.Context) {
	if h == nil || h.scheduleSvc == nil {
		response.Fail(c, apperrors.Internal("调度服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	rawID := strings.TrimSpace(c.Param("jobId"))
	if rawID == "" {
		rawID = strings.TrimSpace(c.Query("jobId"))
	}
	jobID, err := strconv.Atoi(rawID)
	if err != nil || jobID <= 0 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "jobId 必须是正整数"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	if err := h.scheduleSvc.DeleteJob(jobID); err != nil {
		v2Audit(h.audits, c, clusterName, "task.delete", strconv.Itoa(jobID), "", err)
		automationFail(c, err)
		return
	}
	v2Audit(h.audits, c, clusterName, "task.delete", strconv.Itoa(jobID), "", nil)
	response.OK(c, gin.H{"jobId": jobID, "deleted": true})
}

type v2AutoCheckDTO struct {
	ID           uint   `json:"id"`
	Name         string `json:"name"`
	ClusterName  string `json:"clusterName"`
	LevelName    string `json:"levelName"`
	UUID         string `json:"uuid"`
	Enable       int    `json:"enable"`
	Announcement string `json:"announcement"`
	Times        int    `json:"times"`
	Sleep        int    `json:"sleep"`
	Interval     int    `json:"interval"`
	CheckType    string `json:"checkType"`
}

func toV2AutoCheckDTO(record *model.AutoCheck) v2AutoCheckDTO {
	if record == nil {
		return v2AutoCheckDTO{}
	}
	return v2AutoCheckDTO{
		ID:           record.ID,
		Name:         record.Name,
		ClusterName:  record.ClusterName,
		LevelName:    record.LevelName,
		UUID:         record.Uuid,
		Enable:       record.Enable,
		Announcement: record.Announcement,
		Times:        record.Times,
		Sleep:        record.Sleep,
		Interval:     record.Interval,
		CheckType:    record.CheckType,
	}
}

// ListAutoCheck returns auto maintenance rules for a check type.
func (h *V2AutomationHandler) ListAutoCheck(c *gin.Context) {
	if h == nil || h.autoCheckSvc == nil {
		response.Fail(c, apperrors.Internal("自动维护服务未初始化", nil))
		return
	}
	checkType := strings.TrimSpace(firstV2Query(c, "checkType", "type"))
	if checkType == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "checkType 不能为空"))
		return
	}
	list, err := h.autoCheckSvc.List(v2ClusterName(c, h.dstCfg), checkType)
	if err != nil {
		automationFail(c, err)
		return
	}
	items := make([]v2AutoCheckDTO, 0, len(list))
	for i := range list {
		items = append(items, toV2AutoCheckDTO(&list[i]))
	}
	response.OK(c, gin.H{"items": items})
}

type v2AutoCheckInput struct {
	CheckType    string          `json:"checkType"`
	LevelName    string          `json:"levelName"`
	UUID         string          `json:"uuid"`
	Enable       json.RawMessage `json:"enable"`
	Interval     int             `json:"interval"`
	Announcement string          `json:"announcement"`
	Sleep        int             `json:"sleep"`
	Times        int             `json:"times"`
}

// SaveAutoCheck upserts an auto maintenance rule.
func (h *V2AutomationHandler) SaveAutoCheck(c *gin.Context) {
	if h == nil || h.autoCheckSvc == nil {
		response.Fail(c, apperrors.Internal("自动维护服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	var payload v2AutoCheckInput
	if err := c.ShouldBindJSON(&payload); err != nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "参数解析失败"))
		return
	}
	uuid := strings.TrimSpace(payload.UUID)
	if uuid == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "uuid 不能为空"))
		return
	}
	if !pkgvalidate.SafeName(uuid) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "uuid 无效"))
		return
	}
	if levelName := strings.TrimSpace(payload.LevelName); levelName != "" && !pkgvalidate.DisplayName(levelName) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "levelName 无效"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	saved, err := h.autoCheckSvc.Save(clusterName, autoCheck.UpdateInput{
		CheckType:    strings.TrimSpace(payload.CheckType),
		LevelName:    strings.TrimSpace(payload.LevelName),
		Uuid:         uuid,
		Enable:       parseBoolInt(payload.Enable),
		Interval:     payload.Interval,
		Announcement: payload.Announcement,
		Sleep:        payload.Sleep,
		Times:        payload.Times,
	})
	v2Audit(h.audits, c, clusterName, "autoCheck.save", uuid, "checkType="+strings.TrimSpace(payload.CheckType), err)
	if err != nil {
		automationFail(c, err)
		return
	}
	response.OK(c, toV2AutoCheckDTO(saved))
}

// DisableAutoCheck disables an auto maintenance rule by setting enable=0.
func (h *V2AutomationHandler) DisableAutoCheck(c *gin.Context) {
	if h == nil || h.autoCheckSvc == nil {
		response.Fail(c, apperrors.Internal("自动维护服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	uuid := strings.TrimSpace(c.Query("uuid"))
	if uuid == "" {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "uuid 不能为空"))
		return
	}
	if !pkgvalidate.SafeName(uuid) {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "uuid 无效"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	types := []string{"LEVEL_DOWN", "UPDATE_GAME", "LEVEL_MOD"}
	if checkType := strings.TrimSpace(firstV2Query(c, "checkType", "type")); checkType != "" {
		types = []string{checkType}
	}
	for _, checkType := range types {
		list, err := h.autoCheckSvc.List(clusterName, checkType)
		if err != nil {
			automationFail(c, err)
			return
		}
		for i := range list {
			record := list[i]
			if record.Uuid != uuid {
				continue
			}
			saved, err := h.autoCheckSvc.Save(clusterName, autoCheck.UpdateInput{
				CheckType:    record.CheckType,
				LevelName:    record.LevelName,
				Uuid:         record.Uuid,
				Enable:       0,
				Interval:     record.Interval,
				Announcement: record.Announcement,
				Sleep:        record.Sleep,
				Times:        record.Times,
			})
			v2Audit(h.audits, c, clusterName, "autoCheck.disable", uuid, "checkType="+record.CheckType, err)
			if err != nil {
				automationFail(c, err)
				return
			}
			response.OK(c, toV2AutoCheckDTO(saved))
			return
		}
	}
	response.Fail(c, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "自动维护配置不存在"))
}

type v2FLPatchFieldDTO struct {
	Key         string           `json:"key"`
	Group       string           `json:"group"`
	Type        string           `json:"type"`
	Label       string           `json:"label"`
	Default     string           `json:"default"`
	Description string           `json:"description,omitempty"`
	Category    string           `json:"category,omitempty"`
	Recommended *bool            `json:"recommended,omitempty"`
	Placement   string           `json:"placement,omitempty"`
	Min         *uint32          `json:"min,omitempty"`
	Max         *uint32          `json:"max,omitempty"`
	Options     []flpatch.Option `json:"options,omitempty"`
	Readonly    bool             `json:"readonly,omitempty"`
	Secret      bool             `json:"secret,omitempty"`
	OmitIfEmpty bool             `json:"omitIfEmpty,omitempty"`
}

type v2FLPatchStatusDTO struct {
	Supported      bool                `json:"supported"`
	Reason         string              `json:"reason"`
	Installed      bool                `json:"installed"`
	Enabled        bool                `json:"enabled"`
	Managed        bool                `json:"managed"`
	Version        string              `json:"version"`
	Directory      string              `json:"directory"`
	Arch           int                 `json:"arch"`
	Bin            int                 `json:"bin"`
	Config         string              `json:"config"`
	DefaultConfig  string              `json:"defaultConfig"`
	DefaultVersion string              `json:"defaultVersion"`
	MetadataSource string              `json:"metadataSource"`
	Aliases        map[string]string   `json:"aliases"`
	CPUConfig      string              `json:"cpuConfig"`
	ConfigError    string              `json:"configError"`
	Schema         []v2FLPatchFieldDTO `json:"schema"`
	Processes      []flpatch.Process   `json:"processes"`
	ProcessError   string              `json:"processError"`
	ConfigExists   bool                `json:"configExists"`
}

func toV2FLPatchStatusDTO(status flpatch.Status) v2FLPatchStatusDTO {
	schema := make([]v2FLPatchFieldDTO, 0, len(status.Schema))
	for _, field := range status.Schema {
		schema = append(schema, v2FLPatchFieldDTO{
			Key:         field.Key,
			Group:       field.Group,
			Type:        field.Type,
			Label:       field.Label,
			Default:     field.Default,
			Description: field.Description,
			Category:    field.Category,
			Recommended: field.Recommended,
			Placement:   field.Placement,
			Min:         field.Min,
			Max:         field.Max,
			Options:     field.Options,
			Readonly:    field.Readonly,
			Secret:      field.Secret,
			OmitIfEmpty: field.OmitIfEmpty,
		})
	}
	processes := status.Processes
	if processes == nil {
		processes = []flpatch.Process{}
	}
	return v2FLPatchStatusDTO{
		Supported:      status.Supported,
		Reason:         status.Reason,
		Installed:      status.Installed,
		Enabled:        status.Enabled,
		Managed:        status.Managed,
		Version:        status.Version,
		Directory:      status.Directory,
		Arch:           status.Arch,
		Bin:            status.Bin,
		Config:         status.Config,
		DefaultConfig:  status.DefaultConfig,
		DefaultVersion: status.DefaultVersion,
		MetadataSource: status.MetadataSource,
		Aliases:        status.Aliases,
		CPUConfig:      status.CPUConfig,
		ConfigError:    status.ConfigError,
		Schema:         schema,
		Processes:      processes,
		ProcessError:   status.ProcessError,
		ConfigExists:   status.ConfigExists,
	}
}

// FLPatchStatus returns FL patch installation/config status.
func (h *V2AutomationHandler) FLPatchStatus(c *gin.Context) {
	if h == nil || h.patchSvc == nil {
		response.Fail(c, apperrors.Internal("FL 补丁服务未初始化", nil))
		return
	}
	status, err := h.patchSvc.Get(v2ClusterName(c, h.dstCfg))
	if err != nil {
		flPatchFail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.OK(c, toV2FLPatchStatusDTO(status))
}

// SetFLPatchEnabled enables or disables the FL patch startup mode.
func (h *V2AutomationHandler) SetFLPatchEnabled(c *gin.Context) {
	if h == nil || h.patchSvc == nil {
		response.Fail(c, apperrors.Internal("FL 补丁服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Enabled == nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "enabled 必须是布尔值"))
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	err := h.patchSvc.SetEnabled(clusterName, *body.Enabled)
	v2Audit(h.audits, c, clusterName, "flPatch.enable", strconv.FormatBool(*body.Enabled), "", err)
	if err != nil {
		flPatchFail(c, err)
		return
	}
	response.OK(c, gin.H{"enabled": *body.Enabled})
}

// SaveFLPatchConfig saves the patch main and optional CPU config.
func (h *V2AutomationHandler) SaveFLPatchConfig(c *gin.Context) {
	if h == nil || h.patchSvc == nil {
		response.Fail(c, apperrors.Internal("FL 补丁服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	var body struct {
		Config    *string `json:"config"`
		CPUConfig *string `json:"cpuConfig"`
		CPULegacy *string `json:"cpu_config"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Config == nil {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "config 必须是文本"))
		return
	}
	cpuConfig := body.CPUConfig
	if cpuConfig == nil {
		cpuConfig = body.CPULegacy
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	err := h.patchSvc.SaveConfig(clusterName, *body.Config, cpuConfig)
	v2Audit(h.audits, c, clusterName, "flPatch.config", clusterName, "", err)
	if err != nil {
		flPatchFail(c, err)
		return
	}
	response.OK(c, gin.H{"saved": true})
}

// InstallFLPatch installs a single ZIP patch package via multipart upload.
func (h *V2AutomationHandler) InstallFLPatch(c *gin.Context) {
	if h == nil || h.patchSvc == nil {
		response.Fail(c, apperrors.Internal("FL 补丁服务未初始化", nil))
		return
	}
	if !requireV2IdempotencyKey(c) {
		return
	}
	clusterName := v2ClusterName(c, h.dstCfg)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, flpatch.MaxUpload+(1<<20))
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		if c.Request.MultipartForm != nil {
			defer c.Request.MultipartForm.RemoveAll()
		}
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "无法读取上传文件，ZIP 包不能超过 64 MiB"))
		return
	}
	defer c.Request.MultipartForm.RemoveAll()
	files := c.Request.MultipartForm.File["file"]
	if len(files) != 1 || len(c.Request.MultipartForm.File) != 1 {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "只允许上传一个 ZIP 文件"))
		return
	}
	file := files[0]
	if strings.Contains(file.Filename, "..") || strings.ContainsAny(file.Filename, "/\\:") || !strings.EqualFold(filepath.Ext(file.Filename), ".zip") {
		response.Fail(c, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "只允许 ZIP 文件"))
		return
	}
	f, err := file.Open()
	if err != nil {
		flPatchFail(c, err)
		return
	}
	defer f.Close()
	version, err := h.patchSvc.Install(clusterName, f, file.Size)
	v2Audit(h.audits, c, clusterName, "flPatch.install", file.Filename, "version="+version, err)
	if err != nil {
		flPatchFail(c, err)
		return
	}
	response.OK(c, gin.H{"version": version})
}
