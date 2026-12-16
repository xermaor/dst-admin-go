package room

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dst-admin-go/internal/luajit"
	"dst-admin-go/internal/model"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/levelConfig"
)

const (
	actionStart   = "start"
	actionStop    = "stop"
	actionRestart = "restart"

	restartStopTimeout = 90 * time.Second
	restartPollEvery   = 500 * time.Millisecond
)

func (s *Service) updateProgress(ctx context.Context, jobID uint, stage string, progress int, message string) {
	if s.jobs == nil {
		return
	}
	_ = s.jobs.UpdateProgress(ctx, jobID, jobs.ProgressUpdate{
		Stage:    stage,
		Progress: progress,
		Message:  message,
	})
}

// Action creates an asynchronous room-wide start/stop/restart job covering all
// worlds and submits it to the worker runner.
func (s *Service) Action(ctx context.Context, action, actor, requestID string) (*model.OperationJob, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case actionStart, actionStop, actionRestart:
	default:
		err := apperrors.BadRequest(apperrors.ERR_INVALID_ACTION, "无效的房间动作")
		apperrors.WithDetails(err, map[string]any{"allowed": []string{actionStart, actionStop, actionRestart}})
		return nil, err
	}
	if s.jobs == nil {
		return nil, apperrors.Internal("任务服务未初始化", nil)
	}
	if s.runner == nil {
		return nil, apperrors.Internal("任务执行器未初始化", nil)
	}
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	clusterName := dstConfig.ClusterFor(ctx, s.cluster)

	detail, _ := json.Marshal(map[string]any{"action": action})
	job, err := s.jobs.Create(ctx, jobs.CreateRequest{
		Kind:        "room." + action,
		ClusterName: clusterName,
		Target:      "all",
		Operator:    actor,
		Detail:      string(detail),
	})
	if err != nil {
		return nil, apperrors.Internal("创建任务失败", err)
	}

	jobID := job.ID
	task := func(jobCtx context.Context) (any, error) {
		unlock, err := luajit.AcquireInstallLock(jobCtx, s.cfg, s.dstCfg)
		if err != nil {
			return nil, err
		}
		defer unlock()
		return s.runRoomAction(jobCtx, jobID, clusterName, action)
	}
	if err := s.runner.Submit(jobID, task); err != nil {
		_ = s.jobs.Fail(ctx, jobID, apperrors.ERR_INTERNAL, "提交任务失败: "+err.Error(), nil)
		return nil, apperrors.Internal("提交任务失败", err)
	}
	return job, nil
}

func (s *Service) runRoomAction(ctx context.Context, jobID uint, clusterName, action string) (any, error) {
	s.updateProgress(ctx, jobID, "prepare", 0, "准备执行房间操作")
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var worlds []levelConfig.LevelInfo
	if s.levelSvc != nil {
		worlds = s.levelSvc.GetLevelList(clusterName)
	}
	if len(worlds) > 0 && s.gameProc == nil {
		return nil, apperrors.Internal("游戏进程服务未初始化", nil)
	}
	total := len(worlds)
	progressFor := func(i int, base, span int) int {
		if total <= 0 {
			return base
		}
		return base + span*i/total
	}

	switch action {
	case actionStart:
		s.updateProgress(ctx, jobID, "start", 10, fmt.Sprintf("开始启动世界 (0/%d)", total))
		for i, lv := range worlds {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := s.gameProc.Start(clusterName, lv.Uuid); err != nil {
				return nil, fmt.Errorf("启动世界 %s 失败: %w", worldLabel(lv), err)
			}
			s.updateProgress(ctx, jobID, "start", progressFor(i+1, 10, 80),
				fmt.Sprintf("已启动世界 %s (%d/%d)", worldLabel(lv), i+1, total))
		}
	case actionStop:
		s.updateProgress(ctx, jobID, "stop", 10, fmt.Sprintf("开始停止世界 (0/%d)", total))
		for i, lv := range worlds {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := s.gameProc.Stop(clusterName, lv.Uuid); err != nil {
				return nil, fmt.Errorf("停止世界 %s 失败: %w", worldLabel(lv), err)
			}
			s.updateProgress(ctx, jobID, "stop", progressFor(i+1, 10, 80),
				fmt.Sprintf("已停止世界 %s (%d/%d)", worldLabel(lv), i+1, total))
		}
	case actionRestart:
		s.updateProgress(ctx, jobID, "stop", 10, fmt.Sprintf("开始停止世界 (0/%d)", total))
		for i, lv := range worlds {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := s.gameProc.Stop(clusterName, lv.Uuid); err != nil {
				return nil, fmt.Errorf("停止世界 %s 失败: %w", worldLabel(lv), err)
			}
			s.updateProgress(ctx, jobID, "stop", progressFor(i+1, 10, 20),
				fmt.Sprintf("已停止世界 %s (%d/%d)", worldLabel(lv), i+1, total))
		}
		if total > 0 {
			s.updateProgress(ctx, jobID, "stop", 30, "等待世界进程退出")
			if err := s.waitStopped(ctx, clusterName, worlds); err != nil {
				return nil, err
			}
		}
		s.updateProgress(ctx, jobID, "start", 40, fmt.Sprintf("开始启动世界 (0/%d)", total))
		for i, lv := range worlds {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := s.gameProc.Start(clusterName, lv.Uuid); err != nil {
				return nil, fmt.Errorf("启动世界 %s 失败: %w", worldLabel(lv), err)
			}
			s.updateProgress(ctx, jobID, "start", progressFor(i+1, 40, 50),
				fmt.Sprintf("已启动世界 %s (%d/%d)", worldLabel(lv), i+1, total))
		}
	}

	s.updateProgress(ctx, jobID, "done", 95, "房间操作完成")
	worldIDs := make([]string, 0, len(worlds))
	for _, lv := range worlds {
		worldIDs = append(worldIDs, lv.Uuid)
	}
	return map[string]any{
		"action":   action,
		"worlds":   total,
		"worldIds": worldIDs,
	}, nil
}

func (s *Service) waitStopped(ctx context.Context, clusterName string, worlds []levelConfig.LevelInfo) error {
	deadline := time.Now().Add(restartStopTimeout)
	for {
		allStopped := true
		for _, lv := range worlds {
			running, err := s.gameProc.Status(clusterName, lv.Uuid)
			if err != nil {
				return fmt.Errorf("查询世界 %s 状态失败: %w", worldLabel(lv), err)
			}
			if running {
				allStopped = false
				break
			}
		}
		if allStopped {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("等待世界停止超时")
		}
		timer := time.NewTimer(restartPollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func worldLabel(lv levelConfig.LevelInfo) string {
	if lv.LevelName != "" {
		return lv.LevelName
	}
	return lv.Uuid
}
