package playerops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/audit"
	"dst-admin-go/internal/platform/config"
	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/idempotency"
	"dst-admin-go/internal/platform/jobs"
	"dst-admin-go/internal/platform/validate"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/playerstate"
	"dst-admin-go/internal/service/room"
	"dst-admin-go/internal/service/runtime"
	"dst-admin-go/internal/worker"

	"gorm.io/gorm"
)

const (
	defaultClusterName = "Cluster_1"
	defaultVerifyWait  = 2500 * time.Millisecond
	defaultVerifyPoll  = 150 * time.Millisecond
	operationPath      = "/api/v2/players/operations"
)

// StateProvider is the subset of playerstate used by playerops; it is an
// interface so tests can supply deterministic snapshots.
type StateProvider interface {
	GetPlayer(ctx context.Context, kuID, world string) (playerstate.PlayerDetail, error)
	SnapshotWorld(ctx context.Context, world string) (playerstate.WorldSnapshot, error)
}

// ConsoleExecutor is the subset of runtime used to queue console commands.
type ConsoleExecutor interface {
	Console(ctx context.Context, uuid, command, actor, requestID string) (runtime.ConsoleResult, error)
}

// AccessListService is the subset of room used for moderation actions.
type AccessListService interface {
	GetAccessList(ctx context.Context, list string) (room.AccessListDTO, string, error)
	UpdateAccessList(ctx context.Context, list, expectedETag string, items []string, actor, requestID string) (room.AccessListDTO, string, error)
}

// Service implements typed player actions, validation, Lua template generation,
// verification, moderation, idempotency, audit and history.
type Service struct {
	cfg     *config.Config
	db      *gorm.DB
	dstCfg  dstConfig.Config
	state   StateProvider
	runtime ConsoleExecutor
	room    AccessListService
	jobs    *jobs.Service
	runner  *worker.Runner
	audits  *audit.Service

	verifyTimeout time.Duration
	verifyPoll    time.Duration
}

type targetOutcome struct {
	Result  OperationResult
	Before  any
	After   any
	SteamID string
	Name    string
}

// NewService constructs the playerops service. Optional dependencies may be
// nil; operations that require them fail with a structured error.
func NewService(
	cfg *config.Config,
	db *gorm.DB,
	dstCfg dstConfig.Config,
	state StateProvider,
	runtimeSvc ConsoleExecutor,
	roomSvc AccessListService,
	jobsSvc *jobs.Service,
	runner *worker.Runner,
	audits *audit.Service,
) *Service {
	return &Service{
		cfg:           cfg,
		db:            db,
		dstCfg:        dstCfg,
		state:         state,
		runtime:       runtimeSvc,
		room:          roomSvc,
		jobs:          jobsSvc,
		runner:        runner,
		audits:        audits,
		verifyTimeout: defaultVerifyWait,
		verifyPoll:    defaultVerifyPoll,
	}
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

// Actions returns the server action catalog.
func (s *Service) Actions() []ActionMeta {
	return Catalog()
}

func requestHash(req OperationRequest) (string, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func normalizeErr(err error) error {
	if _, ok := apperrors.As(err); ok {
		return err
	}
	return apperrors.Internal("玩家动作执行失败", err)
}

// Execute validates and executes a player operation. It returns the response
// and the suggested HTTP status (200 for synchronous single-target execution,
// 202 for accepted batches).
func (s *Service) Execute(ctx context.Context, req OperationRequest, actor, requestID, idempotencyKey string) (OperationResponse, int, error) {
	if s == nil || s.db == nil {
		return OperationResponse{}, 0, apperrors.Internal("玩家操作服务未初始化", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		return OperationResponse{}, 0, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "Idempotency-Key required")
	}
	if len(key) > 128 {
		return OperationResponse{}, 0, apperrors.BadRequest(apperrors.ERR_INVALID_REQUEST, "Idempotency-Key 过长")
	}
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	ctx = dstConfig.WithCluster(ctx, cluster)
	scope, internalKey := idempotency.ScopedKey(cluster, actor, key)
	hash, err := requestHash(req)
	if err != nil {
		return OperationResponse{}, 0, apperrors.Internal("请求摘要计算失败", err)
	}

	if err := idempotency.CleanupExpired(s.db.WithContext(ctx)); err != nil {
		return OperationResponse{}, 0, apperrors.Internal("清理过期幂等记录失败", err)
	}
	var existing model.IdempotencyRecord
	err = s.db.WithContext(ctx).Where("key = ?", internalKey).First(&existing).Error
	if err == nil {
		return s.replay(ctx, &existing, hash)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return OperationResponse{}, 0, apperrors.Internal("查询幂等记录失败", err)
	}

	meta, params, err := ValidateRequest(req)
	if err != nil {
		return OperationResponse{}, 0, err
	}
	req.WorldUUID = strings.TrimSpace(req.WorldUUID)
	req.Reason = strings.TrimSpace(req.Reason)

	if meta.OnlineOnly {
		if s.state == nil {
			return OperationResponse{}, 0, apperrors.Internal("玩家状态服务未初始化", nil)
		}
		if _, err := s.state.SnapshotWorld(ctx, req.WorldUUID); err != nil {
			return OperationResponse{}, 0, normalizeErr(err)
		}
	}

	if len(req.PlayerIDs) > 1 {
		return s.executeAsync(ctx, req, meta, params, actor, requestID, cluster, scope, internalKey, hash)
	}
	return s.executeSync(ctx, req, meta, params, actor, requestID, cluster, scope, internalKey, hash)
}

func (s *Service) replay(ctx context.Context, rec *model.IdempotencyRecord, hash string) (OperationResponse, int, error) {
	if rec.RequestHash != hash {
		return OperationResponse{}, 0, apperrors.Conflict(apperrors.ERR_IDEMPOTENCY_CONFLICT, "相同幂等键已用于不同请求")
	}
	if rec.Status == 0 {
		return OperationResponse{}, 0, apperrors.Conflict(apperrors.ERR_IDEMPOTENCY_CONFLICT, "相同幂等键的请求正在处理中")
	}
	if rec.JobID > 0 {
		if s.jobs != nil {
			if _, err := s.jobs.Get(ctx, rec.JobID); err != nil {
				return OperationResponse{}, 0, apperrors.Internal("读取幂等任务失败", err)
			}
		}
		id := rec.JobID
		return OperationResponse{Results: []OperationResult{}, JobID: &id}, http.StatusAccepted, nil
	}
	if rec.Status == http.StatusOK {
		var resp OperationResponse
		if err := json.Unmarshal([]byte(rec.ResponseBody), &resp); err != nil {
			return OperationResponse{}, 0, apperrors.Internal("幂等记录解析失败", err)
		}
		if resp.Results == nil {
			resp.Results = []OperationResult{}
		}
		return resp, http.StatusOK, nil
	}
	return OperationResponse{}, 0, apperrors.Conflict(apperrors.ERR_IDEMPOTENCY_CONFLICT, "无效的幂等记录状态")
}

func (s *Service) fetchExisting(ctx context.Context, key string) (*model.IdempotencyRecord, error) {
	var rec model.IdempotencyRecord
	err := s.db.WithContext(ctx).Where("key = ?", key).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *Service) executeAsync(ctx context.Context, req OperationRequest, meta ActionMeta, params map[string]any, actor, requestID, cluster, scope, internalKey, hash string) (OperationResponse, int, error) {
	if s.jobs == nil || s.runner == nil {
		return OperationResponse{}, 0, apperrors.Internal("任务服务未初始化", nil)
	}
	target := strings.TrimSpace(req.WorldUUID)
	if target == "" {
		target = "room"
	}
	detailBytes, _ := json.Marshal(map[string]any{
		"action":    meta.ID,
		"worldUuid": req.WorldUUID,
		"playerIds": req.PlayerIDs,
		"params":    params,
		"reason":    req.Reason,
		"confirm":   req.Confirm,
	})
	var replayRec *model.IdempotencyRecord
	var job *model.OperationJob
	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.IdempotencyRecord
		err := tx.Where("key = ?", internalKey).First(&existing).Error
		if err == nil {
			copied := existing
			replayRec = &copied
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		created, err := s.jobs.CreateTx(tx, jobs.CreateRequest{
			Kind:        "player." + meta.ID,
			ClusterName: cluster,
			Target:      target,
			Operator:    actor,
			Detail:      string(detailBytes),
		})
		if err != nil {
			return err
		}
		job = created
		rec := &model.IdempotencyRecord{
			Key:         internalKey,
			Method:      http.MethodPost,
			Path:        operationPath,
			Status:      http.StatusAccepted,
			RequestHash: hash,
			Scope:       scope,
			JobID:       created.ID,
			ExpiresAt:   time.Now().Add(idempotency.TTL),
		}
		return tx.Create(rec).Error
	})
	if txErr != nil {
		if existing, err := s.fetchExisting(ctx, internalKey); err == nil && existing != nil {
			return s.replay(ctx, existing, hash)
		}
		return OperationResponse{}, 0, apperrors.Internal("创建玩家操作任务失败", txErr)
	}
	if replayRec != nil {
		return s.replay(ctx, replayRec, hash)
	}

	jobID := job.ID
	task := s.batchTask(req, meta, params, actor, requestID, cluster, jobID)
	if err := s.runner.Submit(jobID, task); err != nil {
		_ = s.jobs.Fail(context.Background(), jobID, apperrors.ERR_INTERNAL, "提交玩家操作任务失败: "+err.Error(), nil)
		return OperationResponse{}, 0, apperrors.Internal("提交玩家操作任务失败", err)
	}
	id := jobID
	return OperationResponse{Results: []OperationResult{}, JobID: &id}, http.StatusAccepted, nil
}

func (s *Service) batchTask(req OperationRequest, meta ActionMeta, params map[string]any, actor, requestID, cluster string, jobID uint) worker.Task {
	return func(jobCtx context.Context) (any, error) {
		jobCtx = dstConfig.WithCluster(jobCtx, cluster)
		total := len(req.PlayerIDs)
		results := make([]OperationResult, 0, total)
		confirmed, failed, submitted := 0, 0, 0
		for i, kuID := range req.PlayerIDs {
			if err := jobCtx.Err(); err != nil {
				return nil, err
			}
			res := s.executeTarget(jobCtx, req, meta, params, kuID, actor, requestID, jobID)
			results = append(results, res)
			switch res.Status {
			case StatusConfirmed:
				confirmed++
			case StatusSubmitted:
				submitted++
			default:
				failed++
			}
			if s.jobs != nil {
				_ = s.jobs.UpdateProgress(jobCtx, jobID, jobs.ProgressUpdate{
					Stage:    "executing",
					Progress: (i + 1) * 100 / total,
					Message:  fmt.Sprintf("已处理 %d/%d", i+1, total),
				})
			}
		}
		return map[string]any{
			"results":   results,
			"confirmed": confirmed,
			"failed":    failed,
			"submitted": submitted,
		}, nil
	}
}

func (s *Service) executeSync(ctx context.Context, req OperationRequest, meta ActionMeta, params map[string]any, actor, requestID, cluster, scope, internalKey, hash string) (OperationResponse, int, error) {
	rec := &model.IdempotencyRecord{
		Key: internalKey, Method: http.MethodPost, Path: operationPath,
		RequestHash: hash, Scope: scope, ExpiresAt: time.Now().Add(idempotency.TTL),
	}
	previous, err := idempotency.Reserve(s.db.WithContext(ctx), rec)
	if err != nil {
		return OperationResponse{}, 0, apperrors.Internal("创建幂等记录失败", err)
	}
	if previous != nil {
		return s.replay(ctx, previous, hash)
	}

	res := s.executeTarget(ctx, req, meta, params, req.PlayerIDs[0], actor, requestID, 0)
	resp := OperationResponse{Results: []OperationResult{res}, JobID: nil}
	body, err := json.Marshal(resp)
	if err != nil {
		return OperationResponse{}, 0, apperrors.Internal("序列化操作结果失败", err)
	}
	if err := idempotency.Complete(s.db, rec.ID, http.StatusOK, "application/json", string(body), 0); err != nil {
		return OperationResponse{}, 0, apperrors.Internal("更新幂等记录失败", err)
	}
	return resp, http.StatusOK, nil
}

func (s *Service) executeTarget(ctx context.Context, req OperationRequest, meta ActionMeta, params map[string]any, kuID, actor, requestID string, jobID uint) OperationResult {
	start := time.Now()
	var outcome targetOutcome
	if meta.Group == GroupModeration {
		outcome = s.handleModeration(ctx, meta, req, kuID, actor, requestID)
	} else {
		outcome = s.executeOnline(ctx, req, meta, params, kuID, actor, requestID)
	}
	outcome.Result.KuID = kuID
	outcome.Result.Before = outcome.Before
	outcome.Result.After = outcome.After
	if outcome.Result.Status == "" {
		outcome.Result.Status = StatusFailed
	}
	s.persistOutcome(ctx, req, meta, params, kuID, actor, requestID, jobID, start, outcome)
	return outcome.Result
}

func failedOutcome(code, message string) targetOutcome {
	return targetOutcome{Result: OperationResult{
		Status:    StatusFailed,
		OK:        false,
		Message:   message,
		ErrorCode: code,
	}}
}

func (s *Service) executeOnline(ctx context.Context, req OperationRequest, meta ActionMeta, params map[string]any, kuID, actor, requestID string) targetOutcome {
	if s.state == nil {
		return failedOutcome(apperrors.ERR_INTERNAL, "玩家状态服务未初始化")
	}
	detail, err := s.state.GetPlayer(ctx, kuID, req.WorldUUID)
	if err != nil {
		code := apperrors.ERR_PLAYER_OFFLINE
		message := "玩家不在线或不在目标世界"
		if appErr, ok := apperrors.As(err); ok {
			switch appErr.ErrorCode {
			case apperrors.ERR_WORLD_NOT_RUNNING:
				code = apperrors.ERR_WORLD_NOT_RUNNING
				message = appErr.Message
			case apperrors.ERR_INTERNAL:
				code = apperrors.ERR_INTERNAL
				message = appErr.Message
			}
		}
		out := failedOutcome(code, message)
		out.Name = detail.Identity.Name
		out.SteamID = detail.Identity.SteamID
		return out
	}
	out := targetOutcome{Name: detail.Identity.Name, SteamID: detail.Identity.SteamID}
	snap := detail.Snapshot
	if !detail.Online || snap == nil || (snap.WorldUUID != "" && !strings.EqualFold(snap.WorldUUID, req.WorldUUID)) {
		fail := failedOutcome(apperrors.ERR_PLAYER_OFFLINE, "玩家不在线或不在目标世界")
		fail.Name = out.Name
		fail.SteamID = out.SteamID
		return fail
	}
	before := *snap
	out.Before = before
	if before.Name != "" {
		out.Name = before.Name
	}
	if before.SteamID != "" {
		out.SteamID = before.SteamID
	}

	if meta.ID == "teleport_to_player" {
		target, _ := params["targetKuId"].(string)
		if strings.EqualFold(target, kuID) {
			out.Result = failedResult(apperrors.ERR_INVALID_PARAMS, "不能将玩家传送到其自身位置")
			return out
		}
		targetDetail, targetErr := s.state.GetPlayer(ctx, target, req.WorldUUID)
		if targetErr != nil || !targetDetail.Online || targetDetail.Snapshot == nil ||
			(targetDetail.Snapshot.WorldUUID != "" && !strings.EqualFold(targetDetail.Snapshot.WorldUUID, req.WorldUUID)) {
			out.Result = failedResult(apperrors.ERR_PLAYER_OFFLINE, "目标玩家不在线或不在同一世界")
			return out
		}
	}

	cmd, err := BuildCommand(meta.ID, kuID, params, requestID)
	if err != nil {
		out.Result = failedResult(apperrors.ERR_INVALID_PARAMS, "生成动作命令失败: "+err.Error())
		return out
	}
	if s.runtime == nil {
		out.Result = failedResult(apperrors.ERR_INTERNAL, "运行时服务未初始化")
		return out
	}
	if _, err := s.runtime.Console(ctx, req.WorldUUID, cmd, actor, requestID); err != nil {
		code := apperrors.ERR_INTERNAL
		message := "执行动作失败: " + err.Error()
		if appErr, ok := apperrors.As(err); ok {
			if appErr.ErrorCode != "" {
				code = appErr.ErrorCode
			}
			if appErr.Message != "" {
				message = appErr.Message
			}
		}
		out.Result = failedResult(code, message)
		return out
	}

	if meta.Verify == VerifySnapshot {
		confirmed, after := s.verifySnapshot(ctx, meta.ID, params, before, req.WorldUUID, kuID)
		if after != nil {
			out.After = *after
		}
		if confirmed {
			out.Result = OperationResult{
				Status:  StatusConfirmed,
				OK:      true,
				Message: successMessage(meta.ID, params),
			}
		} else {
			out.Result = OperationResult{
				Status:  StatusSubmitted,
				OK:      true,
				Message: "已发送，结果待核实",
			}
		}
		return out
	}
	out.Result = OperationResult{
		Status:  StatusSubmitted,
		OK:      true,
		Message: "已发送，结果待核实",
	}
	return out
}

func failedResult(code, message string) OperationResult {
	return OperationResult{Status: StatusFailed, OK: false, Message: message, ErrorCode: code}
}

func successMessage(action string, params map[string]any) string {
	switch action {
	case "set_health":
		return "已设置生命值"
	case "set_hunger":
		return "已设置饥饿值"
	case "set_sanity":
		return "已设置理智值"
	case "set_temperature":
		return "已设置体温"
	case "restore_vitals":
		return "已恢复生命体征"
	case "set_godmode":
		if enabled, ok := params["enabled"].(bool); ok && enabled {
			return "已开启无敌"
		}
		return "已关闭无敌"
	case "kill":
		return "已杀死玩家"
	case "respawn":
		return "已复活玩家"
	case "despawn":
		return "已移除玩家实体"
	case "teleport_to_player":
		return "已传送到目标玩家"
	case "goto_poi":
		return "已传送到预设地点"
	case "give_item", "give_items":
		return "已给予物品"
	case "drop_all":
		return "已丢弃全部物品"
	case "grant_skill_xp":
		return "已授予角色技能经验"
	case "reset_skill_tree":
		return "已重置角色技能树"
	case "repair_skill_sync":
		return "已重新同步角色技能数据"
	case "set_wanda_age":
		return "已调整旺达年龄"
	case "restore_woodie_human":
		return "已尝试恢复伍迪人形"
	case "set_wurt_form":
		return "已切换沃特形态"
	case "set_player_hunger_rate":
		return "已调整饥饿消耗倍率"
	case "give_character_supplies":
		return "已发放角色用品"
	case "set_character_power":
		return "已设置角色专属能力"
	}
	return "操作已确认"
}

func (s *Service) verifySnapshot(ctx context.Context, action string, params map[string]any, before playerstate.PlayerSnapshot, world, kuID string) (bool, *playerstate.PlayerSnapshot) {
	timeout := s.verifyTimeout
	if timeout <= 0 {
		timeout = defaultVerifyWait
	}
	poll := s.verifyPoll
	if poll <= 0 {
		poll = defaultVerifyPoll
	}
	deadline := time.Now().Add(timeout)
	var last *playerstate.PlayerSnapshot
	for {
		ws, err := s.state.SnapshotWorld(ctx, world)
		if err == nil {
			after := findSnapshotPlayer(ws, kuID)
			if after != nil {
				last = after
			}
			if verifyPredicate(action, params, &before, after) {
				return true, after
			}
		}
		if time.Now().After(deadline) {
			return false, last
		}
		wait := poll
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false, last
			case <-timer.C:
			}
		}
	}
}

func findSnapshotPlayer(ws playerstate.WorldSnapshot, kuID string) *playerstate.PlayerSnapshot {
	for i := range ws.Players {
		if strings.EqualFold(ws.Players[i].KuID, kuID) {
			found := ws.Players[i]
			return &found
		}
	}
	return nil
}

func vitalRatio(v playerstate.Vital) float64 {
	if v.Max != nil && *v.Max > 0 && v.Current != nil {
		return *v.Current / *v.Max
	}
	if v.Percent != nil {
		return *v.Percent / 100
	}
	return -1
}

func totalItems(s playerstate.PlayerSnapshot) int {
	return s.InventorySummary.Items + s.InventorySummary.BackpackItems
}

func verifyPredicate(action string, params map[string]any, before, after *playerstate.PlayerSnapshot) bool {
	if action == "despawn" {
		return after == nil
	}
	if before == nil || after == nil {
		return false
	}
	switch action {
	case "set_health":
		value, ok := paramNumber(params, "value")
		return ok && math.Abs(vitalRatio(after.Health)-value) <= 0.02
	case "set_hunger":
		value, ok := paramNumber(params, "value")
		return ok && math.Abs(vitalRatio(after.Hunger)-value) <= 0.02
	case "set_sanity":
		value, ok := paramNumber(params, "value")
		return ok && math.Abs(vitalRatio(after.Sanity)-value) <= 0.02
	case "set_temperature":
		value, ok := paramNumber(params, "value")
		return ok && after.Temperature != nil && math.Abs(*after.Temperature-value) <= 1.5
	case "restore_vitals":
		return vitalRatio(after.Health) >= 0.98 &&
			vitalRatio(after.Hunger) >= 0.98 &&
			vitalRatio(after.Sanity) >= 0.98 &&
			after.Temperature != nil && math.Abs(*after.Temperature-25) <= 1.5 &&
			after.Moisture != nil && *after.Moisture <= 0.5
	case "set_godmode":
		enabled, ok := paramBool(params, "enabled")
		return ok && after.IsInvincible == enabled
	case "kill":
		return after.IsGhost ||
			(after.Health.Current != nil && *after.Health.Current <= 0) ||
			(after.Health.Percent != nil && *after.Health.Percent <= 0)
	case "respawn":
		return !after.IsGhost
	case "teleport_to_player", "goto_poi":
		return math.Abs(after.Position.X-before.Position.X) > 0.5 || math.Abs(after.Position.Z-before.Position.Z) > 0.5
	case "give_item", "give_items":
		return totalItems(*after) > totalItems(*before)
	case "drop_all":
		return totalItems(*after) == 0
	}
	return false
}

func marshalOptional(v any) string {
	if v == nil {
		return ""
	}
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(data)
}

func (s *Service) persistOutcome(ctx context.Context, req OperationRequest, meta ActionMeta, params map[string]any, kuID, actor, requestID string, jobID uint, start time.Time, outcome targetOutcome) {
	if ctx == nil {
		ctx = context.Background()
	}
	dbCtx := context.WithoutCancel(ctx)
	now := time.Now().UTC()
	paramsJSON, _ := json.Marshal(params)
	op := &model.PlayerOperation{
		Operator:    actor,
		ClusterName: dstConfig.ClusterFor(ctx, s.clusterName),
		WorldUUID:   req.WorldUUID,
		KuID:        kuID,
		SteamID:     outcome.SteamID,
		Name:        outcome.Name,
		Action:      meta.ID,
		Params:      string(paramsJSON),
		Reason:      req.Reason,
		Confirm:     req.Confirm,
		RequestID:   requestID,
		JobID:       jobID,
		Status:      outcome.Result.Status,
		ErrorCode:   outcome.Result.ErrorCode,
		Message:     outcome.Result.Message,
		Before:      marshalOptional(outcome.Before),
		After:       marshalOptional(outcome.After),
		ListStatus:  outcome.Result.ListStatus,
		KickStatus:  outcome.Result.KickStatus,
		DurationMs:  time.Since(start).Milliseconds(),
		CompletedAt: &now,
	}
	if s.db != nil {
		if err := s.db.WithContext(dbCtx).Create(op).Error; err != nil {
			slog.Warn("写入玩家操作记录失败", "action", meta.ID, "kuId", kuID, "error", err)
		}
	}
	if s.audits != nil {
		detail := validate.Trim(fmt.Sprintf("%s params=%s reason=%s", meta.ID, string(paramsJSON), req.Reason), 512)
		entry := audit.Entry{
			ClusterName: dstConfig.ClusterFor(ctx, s.clusterName),
			Actor:       actor,
			Action:      "player.op." + meta.ID,
			Target:      kuID,
			Detail:      detail,
			Result:      outcome.Result.Status,
			ErrorCode:   outcome.Result.ErrorCode,
			RequestID:   requestID,
		}
		if err := s.audits.Record(dbCtx, entry); err != nil {
			slog.Warn("写入玩家操作审计失败", "action", meta.ID, "kuId", kuID, "error", err)
		}
	}
}

// History returns persisted player operations for the current cluster,
// newest first, with filtering and pagination.
func (s *Service) History(ctx context.Context, filter OperationFilter) ([]model.PlayerOperation, int64, error) {
	if s == nil || s.db == nil {
		return nil, 0, apperrors.Internal("玩家操作服务未初始化", nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	page, pageSize := validate.Pagination(filter.Page, filter.PageSize)
	cluster := dstConfig.ClusterFor(ctx, s.clusterName)
	q := s.db.WithContext(ctx).Model(&model.PlayerOperation{}).
		Where("(cluster_name = ? OR cluster_name = '' OR cluster_name IS NULL)", cluster)
	if filter.Operator != "" {
		q = q.Where("operator = ?", filter.Operator)
	}
	if filter.Action != "" {
		q = q.Where("action = ?", filter.Action)
	}
	if filter.KuID != "" {
		q = q.Where("ku_id = ?", filter.KuID)
	}
	if filter.WorldUUID != "" {
		q = q.Where("world_uuid = ?", filter.WorldUUID)
	}
	if filter.Status != "" {
		q = q.Where("status = ?", filter.Status)
	}
	if filter.From != nil {
		q = q.Where("created_at >= ?", *filter.From)
	}
	if filter.To != nil {
		q = q.Where("created_at <= ?", *filter.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, apperrors.Internal("查询玩家操作历史失败", err)
	}
	rows := []model.PlayerOperation{}
	if err := q.Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, apperrors.Internal("查询玩家操作历史失败", err)
	}
	return rows, total, nil
}
