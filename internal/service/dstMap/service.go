package dstMap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dst-admin-go/internal/model"
	pkgvalidate "dst-admin-go/internal/pkg/validate"
	"dst-admin-go/internal/platform/audit"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/worker"
)

const defaultClusterName = "Cluster_1"

var errNoSave = errors.New("未找到世界存档")

// Status describes the cached map and the latest save it was generated from.
type Status struct {
	WorldUUID      string     `json:"worldUuid"`
	WorldName      string     `json:"worldName"`
	SaveAvailable  bool       `json:"saveAvailable"`
	SaveUpdatedAt  *time.Time `json:"saveUpdatedAt"`
	ImageAvailable bool       `json:"imageAvailable"`
	ImageUpdatedAt *time.Time `json:"imageUpdatedAt"`
	Stale          bool       `json:"stale"`
	Width          int        `json:"width"`
	Height         int        `json:"height"`
	SizeBytes      int64      `json:"sizeBytes"`
	ImageVersion   string     `json:"imageVersion"`
}

// Service owns world map status, cached rendering and async render jobs.
type Service struct {
	resolver  *archive.PathResolver
	dstCfg    dstConfig.Config
	levels    *level.LevelService
	generator *DSTMapGenerator
	jobs      *jobs.Service
	runner    *worker.Runner
	audits    *audit.Service

	mu sync.Mutex
}

// NewService constructs a map service. Nil generator falls back to the default
// DST map generator.
func NewService(
	resolver *archive.PathResolver,
	dstCfg dstConfig.Config,
	levelSvc *level.LevelService,
	generator *DSTMapGenerator,
	jobsSvc *jobs.Service,
	runner *worker.Runner,
	audits *audit.Service,
) *Service {
	if generator == nil {
		generator = NewDSTMapGenerator()
	}
	return &Service{
		resolver:  resolver,
		dstCfg:    dstCfg,
		levels:    levelSvc,
		generator: generator,
		jobs:      jobsSvc,
		runner:    runner,
		audits:    audits,
	}
}

func (s *Service) clusterName() string {
	if s.dstCfg != nil {
		if cfg, err := s.dstCfg.GetDstConfig(""); err == nil && strings.TrimSpace(cfg.Cluster) != "" {
			return strings.TrimSpace(cfg.Cluster)
		}
	}
	return defaultClusterName
}

func (s *Service) resolveLevel(ctx context.Context, id string) (string, string, string, error) {
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	id = strings.TrimSpace(id)
	if id == "" || !pkgvalidate.SafeName(id) {
		return cluster, "", "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在")
	}
	if s.levels == nil {
		return cluster, "", "", apperrors.Internal("世界服务未初始化", nil)
	}
	for _, lv := range s.levels.GetLevelList(cluster) {
		if !pkgvalidate.SafeName(lv.Uuid) {
			continue
		}
		if lv.Uuid == id || (lv.LevelName != "" && lv.LevelName == id) {
			name := lv.LevelName
			if name == "" {
				name = lv.Uuid
			}
			return cluster, lv.Uuid, name, nil
		}
	}
	return cluster, "", "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "世界不存在: "+id)
}

func (s *Service) mapPaths(cluster, worldUUID string) (sessionDir, outputImage string, err error) {
	if s.resolver == nil {
		return "", "", apperrors.Internal("路径解析服务未初始化", nil)
	}
	clusterPath := s.resolver.ClusterPath(cluster)
	return filepath.Join(clusterPath, worldUUID, "save", "session"),
		filepath.Join(clusterPath, "dst_map_"+worldUUID+".jpg"), nil
}

// latestSaveFile returns the most recently modified non-meta file under the
// latest session directory.
func latestSaveFile(sessionDir string) (string, time.Time, error) {
	info, err := os.Stat(sessionDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", time.Time{}, errNoSave
		}
		return "", time.Time{}, err
	}
	if !info.IsDir() {
		return "", time.Time{}, errNoSave
	}
	subdirs, err := os.ReadDir(sessionDir)
	if err != nil {
		return "", time.Time{}, err
	}
	var latestFile string
	var latestTime time.Time
	for _, subdir := range subdirs {
		if !subdir.IsDir() {
			continue
		}
		subdirPath := filepath.Join(sessionDir, subdir.Name())
		files, err := os.ReadDir(subdirPath)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || strings.EqualFold(filepath.Ext(file.Name()), ".meta") {
				continue
			}
			fileInfo, err := file.Info()
			if err != nil || !fileInfo.Mode().IsRegular() {
				continue
			}
			if latestFile == "" || fileInfo.ModTime().After(latestTime) {
				latestFile = filepath.Join(subdirPath, file.Name())
				latestTime = fileInfo.ModTime()
			}
		}
	}
	if latestFile == "" {
		return "", time.Time{}, errNoSave
	}
	return latestFile, latestTime, nil
}

func imageVersion(info os.FileInfo) string {
	if info == nil {
		return ""
	}
	return fmt.Sprintf("%d-%d", info.ModTime().UnixMilli(), info.Size())
}

// GetStatus returns the current map cache state for a world.
func (s *Service) GetStatus(ctx context.Context, worldID string) (Status, error) {
	_ = ctx
	cluster, worldUUID, worldName, err := s.resolveLevel(ctx, worldID)
	if err != nil {
		return Status{}, err
	}
	sessionDir, outputImage, err := s.mapPaths(cluster, worldUUID)
	if err != nil {
		return Status{}, err
	}
	out := Status{WorldUUID: worldUUID, WorldName: worldName}

	saveFile, saveTime, saveErr := latestSaveFile(sessionDir)
	if saveErr == nil {
		out.SaveAvailable = true
		t := saveTime
		out.SaveUpdatedAt = &t
		if height, width, dimErr := ExtractDimensions(saveFile); dimErr == nil {
			out.Height = height
			out.Width = width
		}
	} else if !errors.Is(saveErr, errNoSave) {
		return Status{}, apperrors.Internal("检查世界存档失败", saveErr)
	}

	imageInfo, imageErr := os.Stat(outputImage)
	if imageErr == nil && imageInfo.Mode().IsRegular() {
		out.ImageAvailable = true
		t := imageInfo.ModTime()
		out.ImageUpdatedAt = &t
		out.SizeBytes = imageInfo.Size()
		out.ImageVersion = imageVersion(imageInfo)
		if out.SaveAvailable && saveTime.After(imageInfo.ModTime()) {
			out.Stale = true
		}
	} else if imageErr != nil && !errors.Is(imageErr, os.ErrNotExist) {
		return Status{}, apperrors.Internal("读取地图缓存状态失败", imageErr)
	}
	return out, nil
}

// ImagePath returns the cached map image path. It does not generate the map.
func (s *Service) ImagePath(ctx context.Context, worldID string) (string, error) {
	_ = ctx
	cluster, worldUUID, _, err := s.resolveLevel(ctx, worldID)
	if err != nil {
		return "", err
	}
	_, outputImage, err := s.mapPaths(cluster, worldUUID)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(outputImage)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "地图尚未生成")
		}
		return "", apperrors.Internal("读取地图缓存失败", err)
	}
	if !info.Mode().IsRegular() {
		return "", apperrors.NotFound(apperrors.ERR_NOT_FOUND, "地图尚未生成")
	}
	return outputImage, nil
}

func mapErrorCode(err error) string {
	if appErr, ok := apperrors.As(err); ok && appErr.ErrorCode != "" {
		return appErr.ErrorCode
	}
	return apperrors.ERR_INTERNAL
}

func (s *Service) recordAudit(ctx context.Context, cluster, actor, action, target, detail, result, errorCode, requestID string) {
	if s.audits == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_ = s.audits.Record(ctx, audit.Entry{
		ClusterName: cluster,
		Actor:       actor,
		Action:      action,
		Target:      target,
		Detail:      detail,
		Result:      result,
		ErrorCode:   errorCode,
		RequestID:   requestID,
	})
}

func (s *Service) generate(sessionDir, outputImage string, force bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saveFile, saveTime, err := latestSaveFile(sessionDir)
	if err != nil {
		if errors.Is(err, errNoSave) {
			return false, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "未找到可用的世界存档，无法生成地图")
		}
		return false, fmt.Errorf("检查世界存档失败: %w", err)
	}
	if !force {
		if info, statErr := os.Stat(outputImage); statErr == nil && info.Mode().IsRegular() && !saveTime.After(info.ModTime()) {
			return false, nil
		}
	}
	height, width, err := ExtractDimensions(saveFile)
	if err != nil {
		return false, fmt.Errorf("读取存档尺寸失败: %w", err)
	}

	dir := filepath.Dir(outputImage)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("创建地图输出目录失败: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, ".dst-map-*.png")
	if err != nil {
		return false, fmt.Errorf("创建地图临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return false, fmt.Errorf("创建地图临时文件失败: %w", err)
	}
	defer func() { _ = os.Remove(tmpPath) }()

	if err := s.generator.GenerateMap(saveFile, tmpPath, width, height); err != nil {
		return false, err
	}
	if err := os.Rename(tmpPath, outputImage); err != nil {
		return false, fmt.Errorf("保存地图文件失败: %w", err)
	}
	return true, nil
}

// Render queues an async map render job for the world. When force is false a
// fresh cached image is reused.
func (s *Service) Render(ctx context.Context, worldID string, force bool, actor, requestID string) (*model.OperationJob, error) {
	cluster, worldUUID, worldName, err := s.resolveLevel(ctx, worldID)
	if err != nil {
		return nil, err
	}
	sessionDir, outputImage, err := s.mapPaths(cluster, worldUUID)
	if err != nil {
		return nil, err
	}
	if _, _, saveErr := latestSaveFile(sessionDir); saveErr != nil {
		if errors.Is(saveErr, errNoSave) {
			return nil, apperrors.Unprocessable(apperrors.ERR_INVALID_PARAMS, "未找到可用的世界存档，无法生成地图")
		}
		return nil, apperrors.Internal("检查世界存档失败", saveErr)
	}
	if s.jobs == nil {
		return nil, apperrors.Internal("任务服务未初始化", nil)
	}
	if s.runner == nil {
		return nil, apperrors.Internal("任务调度器未初始化", nil)
	}

	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:        "map.render",
		ClusterName: cluster,
		Target:      worldName,
		TargetID:    worldUUID,
		Operator:    actor,
		Detail:      fmt.Sprintf("force=%t", force),
	})
	if err != nil {
		return nil, apperrors.Internal("创建地图渲染任务失败", err)
	}

	task := func(taskCtx context.Context) (any, error) {
		bg := context.Background()
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "read", Progress: 10, Message: "读取存档"})
		if err := taskCtx.Err(); err != nil {
			return nil, err
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "render", Progress: 30, Message: "渲染地图图像"})
		generated, err := s.generate(sessionDir, outputImage, force)
		if err != nil {
			s.recordAudit(bg, cluster, actor, "map.render", worldUUID, err.Error(), "failed", mapErrorCode(err), requestID)
			if _, ok := apperrors.As(err); ok {
				return nil, err
			}
			return nil, apperrors.Internal("生成地图失败: "+err.Error(), err)
		}
		if err := taskCtx.Err(); err != nil {
			return nil, err
		}
		_ = s.jobs.UpdateProgress(bg, job.ID, jobs.ProgressUpdate{Stage: "finalize", Progress: 90, Message: "更新地图缓存"})

		detail := "cached"
		if generated {
			detail = "generated"
		}
		s.recordAudit(bg, cluster, actor, "map.render", worldUUID, detail, "succeeded", "", requestID)

		result := map[string]any{
			"worldUuid": worldUUID,
			"worldName": worldName,
		}
		if info, statErr := os.Stat(outputImage); statErr == nil && info.Mode().IsRegular() {
			result["imageAvailable"] = true
			result["imageUpdatedAt"] = info.ModTime().UTC().Format(time.RFC3339Nano)
			result["imageVersion"] = imageVersion(info)
			result["sizeBytes"] = info.Size()
		}
		return result, nil
	}
	if err := s.runner.Submit(job.ID, task); err != nil {
		_ = s.jobs.Fail(context.Background(), job.ID, apperrors.ERR_INTERNAL, "提交任务失败: "+err.Error(), nil)
		return nil, apperrors.Internal("提交任务失败", err)
	}
	return job, nil
}
