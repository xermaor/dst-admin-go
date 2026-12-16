// Package runtime owns DST process status, console execution, world log access
// and game-update orchestration.
package runtime

import (
	"context"
	"log/slog"
	"net/http"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	processqueue "dst-admin-go/internal/platform/process"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/update"
	"dst-admin-go/internal/service/world"
	"dst-admin-go/internal/worker"
)

const (
	defaultClusterName    = "Cluster_1"
	defaultQueueInterval  = 40 * time.Millisecond
	defaultLogPoll        = 400 * time.Millisecond
	defaultLogLines       = 500
	maxLogLines           = 5000
	maxConsoleCommandRune = 1024
	auditDetailLimit      = 512
)

// Service exposes runtime operations for the configured local cluster.
type Service struct {
	cfg      *config.Config
	dstCfg   dstConfig.Config
	gameProc game.Process
	levelSvc *level.LevelService
	resolver *archive.PathResolver
	worldSvc *world.Service
	audits   *audit.Service
	queue    *processqueue.Queue

	logPollInterval time.Duration

	updateMu sync.RWMutex
	updater  update.Update
	jobs     *jobs.Service
	runner   *worker.Runner
}

// NewService constructs the runtime domain service. A nil queue gets the
// default per-world serial queue.
func NewService(
	cfg *config.Config,
	dstCfg dstConfig.Config,
	gameProc game.Process,
	levelSvc *level.LevelService,
	resolver *archive.PathResolver,
	worldSvc *world.Service,
	audits *audit.Service,
	queue *processqueue.Queue,
) *Service {
	if queue == nil {
		queue = processqueue.NewQueue(defaultQueueInterval)
	}
	return &Service{
		cfg:             cfg,
		dstCfg:          dstCfg,
		gameProc:        gameProc,
		levelSvc:        levelSvc,
		resolver:        resolver,
		worldSvc:        worldSvc,
		audits:          audits,
		queue:           queue,
		logPollInterval: defaultLogPoll,
	}
}

// SetGameUpdate wires the optional game-update dependencies. The route is only
// exposed when all three dependencies are present.
func (s *Service) SetGameUpdate(updater update.Update, jobsSvc *jobs.Service, runner *worker.Runner) {
	if s == nil {
		return
	}
	s.updateMu.Lock()
	s.updater = updater
	s.jobs = jobsSvc
	s.runner = runner
	s.updateMu.Unlock()
}

// CanGameUpdate reports whether game update jobs can be submitted.
func (s *Service) CanGameUpdate() bool {
	if s == nil {
		return false
	}
	s.updateMu.RLock()
	defer s.updateMu.RUnlock()
	return s.updater != nil && s.jobs != nil && s.runner != nil
}

func (s *Service) clusterName() string {
	if s != nil && s.dstCfg != nil {
		if cfg, err := s.dstCfg.GetDstConfig(""); err == nil {
			if cluster := strings.TrimSpace(cfg.Cluster); cluster != "" {
				return cluster
			}
		}
	}
	return defaultClusterName
}

// Status returns world process metrics together with runtime targets.
func (s *Service) Status(ctx context.Context) (RuntimeStatusDTO, error) {
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	targets, err := s.Targets(ctx)
	if err != nil {
		return RuntimeStatusDTO{}, err
	}
	dto := RuntimeStatusDTO{
		ClusterName: cluster,
		OS:          goruntime.GOOS,
		Arch:        goruntime.GOARCH,
		Worlds:      []WorldRuntimeStatus{},
		Targets:     targets,
	}
	if s.levelSvc == nil {
		return dto, nil
	}
	for _, lv := range s.levelSvc.GetLevelList(cluster) {
		item := WorldRuntimeStatus{
			UUID:     lv.Uuid,
			Name:     lv.LevelName,
			IsMaster: lv.IsMaster || lv.Uuid == "Master" || lv.ServerIni.IsMaster,
			Status:   "stopped",
			Port:     lv.ServerIni.ServerPort,
		}
		if item.Name == "" {
			item.Name = lv.Uuid
		}
		if s.gameProc != nil {
			running, statusErr := s.gameProc.Status(cluster, lv.Uuid)
			if statusErr != nil {
				slog.Warn("读取世界运行状态失败", "cluster", cluster, "world", lv.Uuid, "error", statusErr)
			} else if running {
				item.Running = true
				item.Status = "running"
				ps := s.gameProc.PsAuxSpecified(cluster, lv.Uuid)
				item.CPUPercent = parsePercent(ps.CpuUage)
				item.RSSBytes = parseBytes(ps.RSS)
				item.VSZBytes = parseBytes(ps.VSZ)
			}
		}
		dto.Worlds = append(dto.Worlds, item)
	}
	return dto, nil
}

// Targets lists runtime targets and their DST installations.
func (s *Service) Targets(ctx context.Context) ([]RuntimeTarget, error) {
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	installPath := ""
	if s.dstCfg != nil {
		cfg, err := s.dstCfg.GetDstConfig(cluster)
		if err != nil {
			return nil, apperrors.Internal("读取 DST 配置失败", err)
		}
		installPath = cfg.Force_install_dir
	}
	return []RuntimeTarget{{
		ID:     "local",
		Name:   "本机",
		Online: true,
		OS:     goruntime.GOOS,
		Arch:   goruntime.GOARCH,
		Installations: []Installation{{
			ID:        "default",
			Name:      "默认安装",
			Path:      installPath,
			Supported: goruntime.GOOS == "linux" && goruntime.GOARCH == "amd64",
		}},
	}}, nil
}

// Console validates and runs a single-line console command against a running
// world. Every attempt is persisted to console records and the audit log.
func (s *Service) Console(ctx context.Context, uuid, command, actor, requestID string) (ConsoleResult, error) {
	trimmed, err := validateConsoleCommand(command)
	if err != nil {
		return ConsoleResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cluster, lv, err := s.resolveWorld(ctx, uuid)
	if err != nil {
		return ConsoleResult{}, err
	}
	if s.gameProc == nil {
		return ConsoleResult{}, apperrors.Internal("游戏进程服务未初始化", nil)
	}
	running, statusErr := s.gameProc.Status(cluster, lv.Uuid)
	if statusErr != nil {
		return ConsoleResult{}, apperrors.Internal("读取世界运行状态失败", statusErr)
	}
	if !running {
		return ConsoleResult{}, apperrors.Conflict(apperrors.ERR_WORLD_NOT_RUNNING, "世界未运行，无法执行控制台命令")
	}

	result := ConsoleResult{
		WorldUUID: lv.Uuid,
		Command:   trimmed,
	}
	cmdErr := s.runConsole(ctx, cluster+":"+lv.Uuid, func() error {
		return s.gameProc.Command(cluster, lv.Uuid, trimmed)
	})
	if cmdErr != nil {
		result.Success = false
		result.Message = cmdErr.Error()
		result.RecordedAt = time.Now().UTC()
		s.recordConsole(ctx, cluster, lv.Uuid, trimmed, actor, false, result.Message, requestID, apperrors.ERR_INTERNAL)
		appErr := apperrors.New(http.StatusInternalServerError, apperrors.ERR_INTERNAL, "控制台命令执行失败: "+cmdErr.Error())
		return result, apperrors.WithDetails(appErr, result)
	}
	result.Success = true
	result.Message = "success"
	result.RecordedAt = time.Now().UTC()
	s.recordConsole(ctx, cluster, lv.Uuid, trimmed, actor, true, result.Message, requestID, "")
	return result, nil
}

func (s *Service) runConsole(ctx context.Context, key string, fn func() error) error {
	if s.queue == nil {
		return fn()
	}
	_, err := s.queue.Run(ctx, key, func() (processqueue.Output, error) {
		return processqueue.Output{}, fn()
	})
	return err
}

func validateConsoleCommand(command string) (string, error) {
	if strings.ContainsAny(command, "\x00\r\n") {
		return "", apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "控制台命令必须为单行且不能包含控制字符")
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return "", apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "控制台命令不能为空")
	}
	if utf8.RuneCountInString(trimmed) > maxConsoleCommandRune {
		return "", apperrors.BadRequest(apperrors.ERR_INVALID_PARAMS, "控制台命令长度不能超过 1024 字符")
	}
	return trimmed, nil
}

func (s *Service) recordConsole(ctx context.Context, cluster, levelName, command, actor string, success bool, message, requestID, errorCode string) {
	recordCtx := context.Background()
	if ctx != nil {
		recordCtx = context.WithoutCancel(ctx)
	}
	if s.worldSvc != nil {
		if err := s.worldSvc.RecordConsole(cluster, levelName, command, actor, success, message); err != nil {
			slog.Warn("记录控制台命令失败", "cluster", cluster, "world", levelName, "error", err)
		}
	}
	if s.audits != nil {
		result := "ok"
		if !success {
			result = "error"
		}
		entry := audit.Entry{
			ClusterName: cluster,
			Actor:       actor,
			Action:      "world.console",
			Target:      levelName,
			Detail:      validate.Trim(command, auditDetailLimit),
			Result:      result,
			ErrorCode:   errorCode,
			RequestID:   requestID,
		}
		if err := s.audits.Record(recordCtx, entry); err != nil {
			slog.Warn("写入控制台审计失败", "cluster", cluster, "world", levelName, "error", err)
		}
	}
}

// GameUpdate submits an asynchronous DST update job.
func (s *Service) GameUpdate(ctx context.Context, actor, requestID string) (*model.OperationJob, error) {
	s.updateMu.RLock()
	updater, jobsSvc, runner := s.updater, s.jobs, s.runner
	s.updateMu.RUnlock()
	if updater == nil || jobsSvc == nil || runner == nil {
		return nil, apperrors.New(http.StatusServiceUnavailable, apperrors.ERR_INTERNAL, "游戏更新服务未配置")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	job, err := jobsSvc.Create(ctx, jobs.CreateRequest{
		Kind:           "game.update",
		ClusterName:    cluster,
		Target:         "game",
		TargetID:       "local",
		InstallationID: "default",
		Operator:       actor,
		Detail:         "更新 DST 游戏服务端",
	})
	if err != nil {
		return nil, apperrors.Internal("创建游戏更新任务失败", err)
	}
	task := func(jobCtx context.Context) (any, error) {
		_ = jobsSvc.UpdateProgress(jobCtx, job.ID, jobs.ProgressUpdate{
			Stage:    "update",
			Progress: 10,
			Message:  "开始更新游戏",
		})
		if updateErr := updater.Update(cluster); updateErr != nil {
			s.recordGameUpdateAudit(context.Background(), cluster, actor, requestID, updateErr)
			return nil, updateErr
		}
		_ = jobsSvc.UpdateProgress(jobCtx, job.ID, jobs.ProgressUpdate{
			Stage:    "done",
			Progress: 100,
			Message:  "更新完成",
		})
		s.recordGameUpdateAudit(context.Background(), cluster, actor, requestID, nil)
		return map[string]any{"updated": true}, nil
	}
	if err := runner.Submit(job.ID, task); err != nil {
		_ = jobsSvc.Fail(context.Background(), job.ID, apperrors.ERR_INTERNAL, err.Error(), nil)
		s.recordGameUpdateAudit(context.Background(), cluster, actor, requestID, err)
		return nil, apperrors.Internal("提交游戏更新任务失败", err)
	}
	return job, nil
}

func (s *Service) recordGameUpdateAudit(ctx context.Context, cluster, actor, requestID string, updateErr error) {
	if s.audits == nil {
		return
	}
	result := "ok"
	errorCode := ""
	detail := "更新 DST 游戏服务端"
	if updateErr != nil {
		result = "error"
		errorCode = apperrors.ERR_INTERNAL
		detail = validate.Trim("更新 DST 游戏服务端: "+updateErr.Error(), auditDetailLimit)
	}
	if err := s.audits.Record(ctx, audit.Entry{
		ClusterName: cluster,
		Actor:       actor,
		Action:      "runtime.game-update",
		Target:      cluster,
		Detail:      detail,
		Result:      result,
		ErrorCode:   errorCode,
		RequestID:   requestID,
	}); err != nil {
		slog.Warn("写入游戏更新审计失败", "cluster", cluster, "error", err)
	}
}

func (s *Service) resolveWorld(ctx context.Context, uuid string) (string, levelConfig.LevelInfo, error) {
	uuid = strings.TrimSpace(uuid)
	if uuid == "" {
		return "", levelConfig.LevelInfo{}, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "世界 uuid 不能为空")
	}
	if !validate.SafeName(uuid) {
		return "", levelConfig.LevelInfo{}, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "非法的世界 uuid")
	}
	if s.levelSvc == nil {
		return "", levelConfig.LevelInfo{}, apperrors.Internal("世界服务未初始化", nil)
	}
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	for _, lv := range s.levelSvc.GetLevelList(cluster) {
		if lv.Uuid == uuid {
			if !validate.SafeName(lv.Uuid) {
				return "", levelConfig.LevelInfo{}, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "世界配置包含非法 uuid")
			}
			return cluster, lv, nil
		}
	}
	return "", levelConfig.LevelInfo{}, apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在: "+uuid)
}

func parsePercent(raw string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func parseBytes(raw string) int64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || value <= 0 {
		return 0
	}
	// ps reports VSZ/RSS in KiB; panel DTOs use bytes.
	return int64(value * 1024)
}
