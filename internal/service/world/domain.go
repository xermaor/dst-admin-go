package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dst-admin-go/internal/luajit"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/fsutil"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/worker"

	lua "github.com/yuin/gopher-lua"
	"gopkg.in/ini.v1"
)

const (
	defaultClusterName = "Cluster_1"
	maxConfigSize      = 1 << 20 // 1 MiB
	errAlreadyExists   = "ERR_ALREADY_EXISTS"
)

// WorldDTO is the API representation of a world (level).
type WorldDTO struct {
	Uuid          string `json:"uuid"`
	Name          string `json:"name"`
	IsMaster      bool   `json:"isMaster"`
	Running       bool   `json:"running"`
	Status        string `json:"status"`
	Port          uint   `json:"port"`
	PlayersOnline int    `json:"playersOnline"`
	ModsEnabled   int    `json:"modsEnabled"`
	RuntimeMode   string `json:"runtimeMode"`
	Exists        bool   `json:"exists"`
}

// WorldConfigDTO carries raw world config files plus their content version.
type WorldConfigDTO struct {
	ETag              string `json:"etag"`
	ServerIni         string `json:"serverIni"`
	LevelDataOverride string `json:"levelDataOverride"`
	ModOverrides      string `json:"modOverrides"`
}

// WorldConfigUpdate is a partial update of the world config files.
type WorldConfigUpdate struct {
	ServerIni         *string `json:"serverIni"`
	LevelDataOverride *string `json:"levelDataOverride"`
	ModOverrides      *string `json:"modOverrides"`
}

// Issue describes a preflight blocker or warning.
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// PreflightDTO is the result of a pre-operation check.
type PreflightDTO struct {
	World             WorldDTO `json:"world"`
	Action            string   `json:"action"`
	Running           bool     `json:"running"`
	CanProceed        bool     `json:"canProceed"`
	BackupRecommended bool     `json:"backupRecommended"`
	Blockers          []Issue  `json:"blockers"`
	Warnings          []Issue  `json:"warnings"`
}

// CreateWorldRequest describes a new world.
type CreateWorldRequest struct {
	Name     string `json:"name"`
	Uuid     string `json:"uuid"`
	IsMaster bool   `json:"isMaster"`
	Port     uint   `json:"port"`
	Template string `json:"template,omitempty"`
}

// TemplateDTO describes a preinstall template directory.
type TemplateDTO struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsMaster    bool   `json:"isMaster"`
	Description string `json:"description"`
}

// SaveSummaryDTO summarizes a world save directory.
type SaveSummaryDTO struct {
	WorldUuid string `json:"worldUuid"`
	DirExists bool   `json:"dirExists"`
	SaveFiles int    `json:"saveFiles"`
	Backups   int    `json:"backups"`
	SizeBytes int64  `json:"sizeBytes"`
}

// DomainService implements the v2 world domain: listing, config editing,
// preflight checks, and job-backed lifecycle operations.
type DomainService struct {
	cfg      *config.Config
	dstCfg   dstConfig.Config
	levelSvc *level.LevelService
	gameProc game.Process
	resolver *archive.PathResolver
	audits   *audit.Service
	jobs     *jobs.Service
	runner   *worker.Runner

	configMu sync.Mutex
}

// NewDomainService constructs a DomainService. Dependencies are nil-safe where
// possible so the service can be partially wired in tests.
func NewDomainService(cfg *config.Config, dstCfg dstConfig.Config, levelSvc *level.LevelService, gameProc game.Process, resolver *archive.PathResolver, audits *audit.Service, jobsSvc *jobs.Service, runner *worker.Runner) *DomainService {
	return &DomainService{
		cfg:      cfg,
		dstCfg:   dstCfg,
		levelSvc: levelSvc,
		gameProc: gameProc,
		resolver: resolver,
		audits:   audits,
		jobs:     jobsSvc,
		runner:   runner,
	}
}

func (s *DomainService) clusterName() string {
	if s.dstCfg != nil {
		if c, err := s.dstCfg.GetDstConfig(""); err == nil && strings.TrimSpace(c.Cluster) != "" {
			return c.Cluster
		}
	}
	return defaultClusterName
}

func (s *DomainService) dataDir() string {
	if s.cfg != nil && strings.TrimSpace(s.cfg.DataDir) != "" {
		return s.cfg.DataDir
	}
	return "."
}

func (s *DomainService) levelList() []levelConfig.LevelInfo {
	if s.levelSvc == nil {
		return nil
	}
	return s.levelSvc.GetLevelList(s.clusterName())
}

func (s *DomainService) resolveLevel(id string) (string, levelConfig.LevelInfo, error) {
	cluster := s.clusterName()
	if strings.TrimSpace(id) == "" {
		return cluster, levelConfig.LevelInfo{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在")
	}
	for _, lv := range s.levelList() {
		if !validate.SafeName(lv.Uuid) {
			continue
		}
		if lv.Uuid == id || (lv.LevelName != "" && lv.LevelName == id) {
			return cluster, lv, nil
		}
	}
	return cluster, levelConfig.LevelInfo{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在: "+id)
}

func (s *DomainService) isRunning(cluster string, lv levelConfig.LevelInfo) bool {
	if s.gameProc == nil || !validate.SafeName(lv.Uuid) {
		return false
	}
	running, err := s.gameProc.Status(cluster, lv.Uuid)
	if err != nil {
		return false
	}
	return running
}

func (s *DomainService) toDTO(cluster string, lv levelConfig.LevelInfo) WorldDTO {
	running := s.isRunning(cluster, lv)
	status := "stopped"
	if running {
		status = "running"
	}
	return WorldDTO{
		Uuid:          lv.Uuid,
		Name:          lv.LevelName,
		IsMaster:      lv.IsMaster || lv.Uuid == "Master",
		Running:       running,
		Status:        status,
		Port:          lv.ServerIni.ServerPort,
		PlayersOnline: 0,
		ModsEnabled:   0,
		RuntimeMode:   "game",
		Exists:        true,
	}
}

// List returns all configured worlds with runtime status.
func (s *DomainService) List(ctx context.Context) ([]WorldDTO, error) {
	cluster := s.clusterName()
	levels := s.levelList()
	out := make([]WorldDTO, 0, len(levels))
	for _, lv := range levels {
		if !validate.SafeName(lv.Uuid) {
			continue
		}
		out = append(out, s.toDTO(cluster, lv))
	}
	return out, nil
}

// Get returns a single world matched by uuid or name.
func (s *DomainService) Get(ctx context.Context, uuid string) (WorldDTO, error) {
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return WorldDTO{}, err
	}
	return s.toDTO(cluster, lv), nil
}

func readOptionalFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(b), nil
}

func computeConfigETag(serverIni, levelData, modOverrides string) string {
	h := sha256.New()
	h.Write([]byte(serverIni))
	h.Write([]byte{0})
	h.Write([]byte(levelData))
	h.Write([]byte{0})
	h.Write([]byte(modOverrides))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *DomainService) configPaths(cluster string, lv levelConfig.LevelInfo) (iniPath, levelPath, modPath string) {
	return s.resolver.ServerIniPath(cluster, lv.Uuid),
		s.resolver.LeveldataoverridePath(cluster, lv.Uuid),
		s.resolver.ModoverridesPath(cluster, lv.Uuid)
}

func (s *DomainService) readConfig(cluster string, lv levelConfig.LevelInfo) (WorldConfigDTO, error) {
	if s.resolver == nil {
		return WorldConfigDTO{}, apperrors.Internal("路径解析服务未初始化", nil)
	}
	iniPath, levelPath, modPath := s.configPaths(cluster, lv)
	serverIni, err := readOptionalFile(iniPath)
	if err != nil {
		return WorldConfigDTO{}, apperrors.Internal("读取 server.ini 失败", err)
	}
	levelData, err := readOptionalFile(levelPath)
	if err != nil {
		return WorldConfigDTO{}, apperrors.Internal("读取 leveldataoverride.lua 失败", err)
	}
	modOverrides, err := readOptionalFile(modPath)
	if err != nil {
		return WorldConfigDTO{}, apperrors.Internal("读取 modoverrides.lua 失败", err)
	}
	etag := computeConfigETag(serverIni, levelData, modOverrides)
	return WorldConfigDTO{
		ETag:              etag,
		ServerIni:         serverIni,
		LevelDataOverride: levelData,
		ModOverrides:      modOverrides,
	}, nil
}

// GetConfig returns raw config files and their ETag.
func (s *DomainService) GetConfig(ctx context.Context, uuid string) (WorldConfigDTO, string, error) {
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return WorldConfigDTO{}, "", err
	}
	dto, err := s.readConfig(cluster, lv)
	if err != nil {
		return WorldConfigDTO{}, "", err
	}
	return dto, dto.ETag, nil
}

func normalizeETag(etag string) string {
	e := strings.TrimSpace(etag)
	if e == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(e), "w/") {
		e = strings.TrimSpace(e[2:])
	}
	e = strings.Trim(e, `"`)
	return strings.TrimSpace(e)
}

func validateLuaContent(content string) error {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	L := lua.NewState()
	defer L.Close()
	_, err := L.LoadString(content)
	return err
}

func validateIniContent(content string) error {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	_, err := ini.Load([]byte(content))
	return err
}

func backupTimestamp() string {
	now := time.Now().UTC()
	return fmt.Sprintf("%s-%09d", now.Format("20060102-150405"), now.Nanosecond())
}

// UpdateConfig validates and atomically updates the supplied config files after
// an optimistic-concurrency ETag check. It returns the updated config, the new
// ETag, and the names of changed fields.
func (s *DomainService) UpdateConfig(ctx context.Context, uuid, expectedETag string, req WorldConfigUpdate, actor, requestID string) (WorldConfigDTO, string, []string, error) {
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return WorldConfigDTO{}, "", nil, err
	}
	expected := normalizeETag(expectedETag)
	if expected == "" {
		return WorldConfigDTO{}, "", nil, apperrors.New(428, apperrors.ERR_PRECONDITION_REQUIRED, "缺少 If-Match 版本条件")
	}
	if s.resolver == nil {
		return WorldConfigDTO{}, "", nil, apperrors.Internal("路径解析服务未初始化", nil)
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()

	current, err := s.readConfig(cluster, lv)
	if err != nil {
		return WorldConfigDTO{}, "", nil, err
	}
	if expected != current.ETag {
		return WorldConfigDTO{}, "", nil, apperrors.WithDetails(
			apperrors.PreconditionFailed(apperrors.ERR_VERSION_CONFLICT, "世界配置已被修改，请刷新后重试"),
			map[string]any{"etag": current.ETag},
		)
	}

	iniPath, levelPath, modPath := s.configPaths(cluster, lv)

	type pendingUpdate struct {
		field   string
		path    string
		old     string
		content string
	}
	var updates []pendingUpdate

	validateField := func(field, content string, old, path string, checker func(string) error) error {
		if len(content) > maxConfigSize {
			return apperrors.WithDetails(
				apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, field+" 超过 1MiB 大小限制"),
				map[string]any{"field": field},
			)
		}
		if err := checker(content); err != nil {
			return apperrors.WithDetails(
				apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, field+" 格式错误: "+err.Error()),
				map[string]any{"field": field, "message": err.Error()},
			)
		}
		if content != old {
			updates = append(updates, pendingUpdate{field: field, path: path, old: old, content: content})
		}
		return nil
	}

	if req.ServerIni != nil {
		if err := validateField("serverIni", *req.ServerIni, current.ServerIni, iniPath, validateIniContent); err != nil {
			return WorldConfigDTO{}, "", nil, err
		}
	}
	if req.LevelDataOverride != nil {
		if err := validateField("levelDataOverride", *req.LevelDataOverride, current.LevelDataOverride, levelPath, validateLuaContent); err != nil {
			return WorldConfigDTO{}, "", nil, err
		}
	}
	if req.ModOverrides != nil {
		if err := validateField("modOverrides", *req.ModOverrides, current.ModOverrides, modPath, validateLuaContent); err != nil {
			return WorldConfigDTO{}, "", nil, err
		}
	}

	diff := make([]string, 0, len(updates))
	if len(updates) > 0 {
		backupDir := filepath.Join(s.dataDir(), "backups", "world", lv.Uuid, backupTimestamp())
		for _, u := range updates {
			if _, statErr := os.Stat(u.path); statErr == nil {
				if err := fsutil.CopyFile(u.path, filepath.Join(backupDir, filepath.Base(u.path)), 0); err != nil {
					return WorldConfigDTO{}, "", nil, apperrors.Internal("备份世界配置失败", err)
				}
			}
		}
		for _, u := range updates {
			if err := fsutil.AtomicWriteFile(u.path, []byte(u.content), 0o644); err != nil {
				return WorldConfigDTO{}, "", nil, apperrors.Internal("写入世界配置失败", err)
			}
			diff = append(diff, u.field)
		}
	}

	updated, err := s.readConfig(cluster, lv)
	if err != nil {
		return WorldConfigDTO{}, "", nil, err
	}

	detail := strings.Join(diff, ",")
	if detail == "" {
		detail = "no changes"
	}
	s.recordAudit(context.Background(), actor, "world.config.update", lv.Uuid, detail, "succeeded", "", requestID)

	return updated, updated.ETag, diff, nil
}

func validPreflightAction(action string) bool {
	switch action {
	case "start", "stop", "restart", "clean", "delete", "update_config":
		return true
	}
	return false
}

// Preflight evaluates whether an operation may proceed on a world.
func (s *DomainService) Preflight(ctx context.Context, uuid, action string) (PreflightDTO, error) {
	if !validPreflightAction(action) {
		return PreflightDTO{}, apperrors.Unprocessable(apperrors.ERR_INVALID_ACTION, "不支持的世界操作: "+action)
	}
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return PreflightDTO{}, err
	}
	running := s.isRunning(cluster, lv)
	dto := s.toDTO(cluster, lv)

	blockers := []Issue{}
	warnings := []Issue{}
	backupRecommended := action == "clean" || action == "delete"

	if running && (action == "clean" || action == "delete") {
		blockers = append(blockers, Issue{
			Code:    apperrors.ERR_GAME_RUNNING,
			Message: "世界正在运行，请先停止后再执行该操作",
		})
	}
	if action == "start" && running {
		warnings = append(warnings, Issue{Code: "WORLD_ALREADY_RUNNING", Message: "世界已在运行"})
	}
	if action == "stop" && !running {
		warnings = append(warnings, Issue{Code: "WORLD_NOT_RUNNING", Message: "世界当前未运行"})
	}

	if s.resolver != nil {
		iniPath, levelPath, modPath := s.configPaths(cluster, lv)
		files := []struct {
			name string
			path string
		}{
			{"server.ini", iniPath},
			{"leveldataoverride.lua", levelPath},
			{"modoverrides.lua", modPath},
		}
		for _, f := range files {
			if info, statErr := os.Stat(f.path); statErr != nil || !info.Mode().IsRegular() {
				warnings = append(warnings, Issue{Code: "ERR_CONFIG_MISSING", Message: f.name + " 不存在"})
			}
		}
	}

	if lv.ServerIni.ServerPort == 0 || lv.ServerIni.ServerPort > 65535 {
		issue := Issue{Code: apperrors.ERR_INVALID_PARAMS, Message: fmt.Sprintf("世界端口无效: %d", lv.ServerIni.ServerPort)}
		if action == "start" || action == "restart" {
			blockers = append(blockers, issue)
		} else {
			warnings = append(warnings, issue)
		}
	}

	return PreflightDTO{
		World:             dto,
		Action:            action,
		Running:           running,
		CanProceed:        len(blockers) == 0,
		BackupRecommended: backupRecommended,
		Blockers:          blockers,
		Warnings:          warnings,
	}, nil
}

func (s *DomainService) recordAudit(ctx context.Context, actor, action, target, detail, result, errorCode, requestID string) {
	if s.audits == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_ = s.audits.Record(ctx, audit.Entry{
		ClusterName: s.clusterName(),
		Actor:       actor,
		Action:      action,
		Target:      target,
		Detail:      detail,
		Result:      result,
		ErrorCode:   errorCode,
		RequestID:   requestID,
	})
}

func jobErrorCode(err error) string {
	if appErr, ok := apperrors.As(err); ok {
		return appErr.ErrorCode
	}
	return apperrors.ERR_INTERNAL
}

func (s *DomainService) submitJob(job *model.OperationJob, task worker.Task) error {
	if s.jobs == nil {
		return apperrors.Internal("任务服务未初始化", nil)
	}
	if s.runner == nil {
		_ = s.jobs.Fail(context.Background(), job.ID, apperrors.ERR_INTERNAL, "任务调度器未初始化", nil)
		return apperrors.Internal("任务调度器未初始化", nil)
	}
	if err := s.runner.Submit(job.ID, task); err != nil {
		_ = s.jobs.Fail(context.Background(), job.ID, apperrors.ERR_INTERNAL, "提交任务失败: "+err.Error(), nil)
		return apperrors.Internal("提交任务失败", err)
	}
	return nil
}

// Create starts a job that adds a new world.
func (s *DomainService) Create(ctx context.Context, req CreateWorldRequest, actor, requestID string) (*model.OperationJob, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Uuid = strings.TrimSpace(req.Uuid)
	if !validate.SafeName(req.Name) {
		return nil, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "无效的世界名称")
	}
	if req.Uuid != "" && !validate.SafeName(req.Uuid) {
		return nil, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "无效的世界 UUID")
	}
	port := req.Port
	if port == 0 {
		if req.IsMaster {
			port = 10999
		} else {
			port = 10998
		}
	}
	if port == 0 || port > 65535 {
		return nil, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "端口必须在 1-65535 之间")
	}
	if s.levelSvc == nil {
		return nil, apperrors.Internal("世界服务未初始化", nil)
	}
	if s.jobs == nil {
		return nil, apperrors.Internal("任务服务未初始化", nil)
	}

	cluster := s.clusterName()
	for _, lv := range s.levelList() {
		if lv.LevelName == req.Name {
			return nil, apperrors.WithDetails(
				apperrors.Conflict(errAlreadyExists, "世界名称已存在: "+req.Name),
				map[string]any{"field": "name", "value": req.Name},
			)
		}
		if req.Uuid != "" && lv.Uuid == req.Uuid {
			return nil, apperrors.WithDetails(
				apperrors.Conflict(errAlreadyExists, "世界 UUID 已存在: "+req.Uuid),
				map[string]any{"field": "uuid", "value": req.Uuid},
			)
		}
	}

	req.Port = port
	detail, _ := json.Marshal(req)
	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:        "world.create",
		ClusterName: cluster,
		Target:      req.Name,
		TargetID:    req.Uuid,
		Operator:    actor,
		Detail:      string(detail),
	})
	if err != nil {
		return nil, apperrors.Internal("创建世界任务失败", err)
	}

	var ini levelConfig.ServerIni
	if req.IsMaster {
		ini = levelConfig.NewMasterServerIni()
	} else {
		ini = levelConfig.NewCavesServerIni()
	}
	ini.Name = req.Name
	ini.ServerPort = port
	ini.IsMaster = req.IsMaster

	task := func(taskCtx context.Context) (any, error) {
		bg := context.Background()
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "prepare", Progress: 10, Message: "准备创建世界"})

		lv := levelConfig.LevelInfo{
			IsMaster:          req.IsMaster,
			LevelName:         req.Name,
			Uuid:              req.Uuid,
			Leveldataoverride: "return {}",
			Modoverrides:      "return {}",
			ServerIni:         ini,
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "create", Progress: 50, Message: "创建世界文件"})
		if err := s.levelSvc.CreateLevel(cluster, &lv); err != nil {
			s.recordAudit(bg, actor, "world.create", req.Name, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
			return nil, err
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "finalize", Progress: 90, Message: "完成创建"})
		s.recordAudit(bg, actor, "world.create", lv.Uuid, "created", "succeeded", "", requestID)
		return map[string]any{
			"world": map[string]any{
				"uuid":     lv.Uuid,
				"name":     lv.LevelName,
				"isMaster": lv.IsMaster,
				"port":     ini.ServerPort,
			},
		}, nil
	}
	if err := s.submitJob(job, task); err != nil {
		return nil, err
	}
	return job, nil
}

func countFiles(root string) (int, error) {
	count := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		count++
		return nil
	})
	return count, err
}

func (s *DomainService) backupWorldDir(cluster, levelUuid string) (string, error) {
	if s.resolver == nil {
		return "", errors.New("路径解析服务未初始化")
	}
	src := s.resolver.LevelPath(cluster, levelUuid)
	dest := filepath.Join(s.dataDir(), "backups", "worlds", levelUuid+"-"+backupTimestamp())
	if err := fsutil.CopyDir(src, dest); err != nil {
		return "", err
	}
	srcCount, err := countFiles(src)
	if err != nil {
		return "", err
	}
	dstCount, err := countFiles(dest)
	if err != nil {
		return "", err
	}
	if srcCount != dstCount {
		return "", fmt.Errorf("备份校验失败: 源文件数 %d 与备份文件数 %d 不一致", srcCount, dstCount)
	}
	return dest, nil
}

// Delete starts a job that backs up and removes a world.
func (s *DomainService) Delete(ctx context.Context, uuid, confirmName, actor, requestID string) (*model.OperationJob, error) {
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return nil, err
	}
	if s.isRunning(cluster, lv) {
		return nil, apperrors.Conflict(apperrors.ERR_GAME_RUNNING, "世界正在运行，无法删除")
	}
	confirmName = strings.TrimSpace(confirmName)
	if confirmName != lv.LevelName && confirmName != lv.Uuid {
		return nil, apperrors.Unprocessable(apperrors.ERR_CONFIRM_REQUIRED, "请输入世界名称或 UUID 以确认删除")
	}
	if s.levelSvc == nil {
		return nil, apperrors.Internal("世界服务未初始化", nil)
	}
	if s.jobs == nil {
		return nil, apperrors.Internal("任务服务未初始化", nil)
	}

	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:        "world.delete",
		ClusterName: cluster,
		Target:      lv.LevelName,
		TargetID:    lv.Uuid,
		Operator:    actor,
		Detail:      "delete world " + lv.Uuid,
	})
	if err != nil {
		return nil, apperrors.Internal("创建删除世界任务失败", err)
	}

	levelUUID := lv.Uuid
	levelName := lv.LevelName
	task := func(taskCtx context.Context) (any, error) {
		bg := context.Background()
		unlock, err := luajit.AcquireInstallLock(taskCtx, s.cfg, s.dstCfg)
		if err != nil {
			s.recordAudit(bg, actor, "world.delete", levelUUID, err.Error(), "failed", jobErrorCode(err), requestID)
			return nil, err
		}
		defer unlock()
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "backup", Progress: 20, Message: "备份世界目录"})
		backupDir, err := s.backupWorldDir(cluster, levelUUID)
		if err != nil {
			s.recordAudit(bg, actor, "world.delete", levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
			return nil, err
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "delete", Progress: 60, Message: "删除世界"})
		if err := s.levelSvc.DeleteLevel(cluster, levelUUID); err != nil {
			s.recordAudit(bg, actor, "world.delete", levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
			return nil, err
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "finalize", Progress: 90, Message: "完成删除"})
		s.recordAudit(bg, actor, "world.delete", levelUUID, "backup="+backupDir, "succeeded", "", requestID)
		return map[string]any{
			"worldUuid": levelUUID,
			"name":      levelName,
			"backup":    backupDir,
		}, nil
	}
	if err := s.submitJob(job, task); err != nil {
		return nil, err
	}
	return job, nil
}

func validWorldAction(action string) bool {
	switch action {
	case "start", "stop", "restart", "clean":
		return true
	}
	return false
}

func (s *DomainService) waitStopped(ctx context.Context, cluster, levelUUID string, interval, timeout time.Duration) error {
	if s.gameProc == nil {
		return errors.New("游戏进程服务未初始化")
	}
	stopped := func() bool {
		running, err := s.gameProc.Status(cluster, levelUUID)
		return err == nil && !running
	}
	if stopped() {
		return nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return apperrors.New(504, apperrors.ERR_ACTION_TIMEOUT, "等待世界停止超时")
		case <-ticker.C:
			if stopped() {
				return nil
			}
		}
	}
}

// Action starts a job for start/stop/restart/clean on a world.
func (s *DomainService) Action(ctx context.Context, uuid, action, actor, requestID string) (*model.OperationJob, error) {
	if !validWorldAction(action) {
		return nil, apperrors.Unprocessable(apperrors.ERR_INVALID_ACTION, "不支持的世界操作: "+action)
	}
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return nil, err
	}
	if action == "clean" && s.isRunning(cluster, lv) {
		return nil, apperrors.Conflict(apperrors.ERR_GAME_RUNNING, "世界正在运行，无法清理存档")
	}
	if s.jobs == nil {
		return nil, apperrors.Internal("任务服务未初始化", nil)
	}

	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:        "world." + action,
		ClusterName: cluster,
		Target:      lv.LevelName,
		TargetID:    lv.Uuid,
		Operator:    actor,
		Detail:      action + " world " + lv.Uuid,
	})
	if err != nil {
		return nil, apperrors.Internal("创建世界任务失败", err)
	}

	levelUUID := lv.Uuid
	levelName := lv.LevelName
	auditAction := "world." + action
	task := func(taskCtx context.Context) (any, error) {
		bg := context.Background()
		unlock, err := luajit.AcquireInstallLock(taskCtx, s.cfg, s.dstCfg)
		if err != nil {
			s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", jobErrorCode(err), requestID)
			return nil, err
		}
		defer unlock()
		result := map[string]any{
			"worldUuid": levelUUID,
			"name":      levelName,
			"action":    action,
		}
		switch action {
		case "start":
			if s.gameProc == nil {
				err := errors.New("游戏进程服务未初始化")
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "start", Progress: 40, Message: "启动世界"})
			if err := s.gameProc.Start(cluster, levelUUID); err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
		case "stop":
			if s.gameProc == nil {
				err := errors.New("游戏进程服务未初始化")
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "stop", Progress: 40, Message: "停止世界"})
			if err := s.gameProc.Stop(cluster, levelUUID); err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
		case "restart":
			if s.gameProc == nil {
				err := errors.New("游戏进程服务未初始化")
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "prepare", Progress: 10, Message: "准备重启世界"})
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "stop", Progress: 25, Message: "停止世界"})
			if err := s.gameProc.Stop(cluster, levelUUID); err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "wait", Progress: 45, Message: "等待世界停止"})
			if err := s.waitStopped(taskCtx, cluster, levelUUID, 500*time.Millisecond, 90*time.Second); err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_ACTION_TIMEOUT, requestID)
				return nil, err
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "start", Progress: 70, Message: "启动世界"})
			if err := s.gameProc.Start(cluster, levelUUID); err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
		case "clean":
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "inspect", Progress: 10, Message: "检查世界状态"})
			if s.isRunning(cluster, lv) {
				appErr := apperrors.Conflict(apperrors.ERR_GAME_RUNNING, "世界正在运行，无法清理存档")
				s.recordAudit(bg, actor, auditAction, levelUUID, appErr.Message, "failed", appErr.ErrorCode, requestID)
				return nil, appErr
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "backup", Progress: 35, Message: "备份世界目录"})
			backupDir, err := s.backupWorldDir(cluster, levelUUID)
			if err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
			_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "clean", Progress: 70, Message: "清理世界存档"})
			if err := s.levelSvc.CleanLevel(cluster, levelUUID); err != nil {
				s.recordAudit(bg, actor, auditAction, levelUUID, err.Error(), "failed", apperrors.ERR_INTERNAL, requestID)
				return nil, err
			}
			result["backup"] = backupDir
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "finalize", Progress: 90, Message: "完成"})
		s.recordAudit(bg, actor, auditAction, levelUUID, action, "succeeded", "", requestID)
		return result, nil
	}
	if err := s.submitJob(job, task); err != nil {
		return nil, err
	}
	return job, nil
}

// PreinstallTemplates lists available preinstall world templates.
func (s *DomainService) PreinstallTemplates(ctx context.Context) ([]TemplateDTO, error) {
	templates := []TemplateDTO{}
	dir := filepath.Join("static", "preinstall")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return templates, nil
		}
		return templates, nil
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !validate.SafeName(name) {
			continue
		}
		p := filepath.Join(dir, name)
		templates = append(templates, TemplateDTO{
			Name:        name,
			Path:        p,
			IsMaster:    false,
			Description: readTemplateDescription(p),
		})
	}
	return templates, nil
}

func readTemplateDescription(dir string) string {
	for _, candidate := range []string{"description.txt", "README.md", "readme.txt"} {
		b, err := os.ReadFile(filepath.Join(dir, candidate))
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(b))
		if len(text) > 500 {
			text = text[:500]
		}
		if text != "" {
			return text
		}
	}
	return ""
}

// SaveSummary reports save directory statistics for a world.
func (s *DomainService) SaveSummary(ctx context.Context, uuid string) (SaveSummaryDTO, error) {
	cluster, lv, err := s.resolveLevel(uuid)
	if err != nil {
		return SaveSummaryDTO{}, err
	}
	out := SaveSummaryDTO{WorldUuid: lv.Uuid}
	if s.resolver == nil {
		return out, nil
	}
	saveDir := filepath.Join(s.resolver.LevelPath(cluster, lv.Uuid), "save")
	if info, statErr := os.Stat(saveDir); statErr == nil && info.IsDir() {
		out.DirExists = true
		_ = filepath.WalkDir(saveDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			out.SaveFiles++
			if fi, infoErr := d.Info(); infoErr == nil {
				out.SizeBytes += fi.Size()
			}
			return nil
		})
	}
	out.Backups = s.countWorldBackups(lv.Uuid)
	return out, nil
}

func (s *DomainService) countWorldBackups(worldUuid string) int {
	entries, err := os.ReadDir(filepath.Join(s.dataDir(), "backups", "worlds"))
	if err != nil {
		return 0
	}
	prefix := worldUuid + "-"
	count := 0
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) {
			count++
		}
	}
	return count
}
