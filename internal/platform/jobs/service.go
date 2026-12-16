package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/events"

	"gorm.io/gorm"
)

const (
	StatusPending     = "pending"
	StatusRunning     = "running"
	StatusCancelling  = "cancelling"
	StatusSucceeded   = "succeeded"
	StatusFailed      = "failed"
	StatusCancelled   = "cancelled"
	StatusInterrupted = "interrupted"

	jobTopic = "job"
)

var (
	ErrNotFound      = errors.New("job not found")
	ErrNotCancelable = errors.New("job not cancelable")
	ErrTerminal      = errors.New("job already terminal")
)

func activeStatuses() []string {
	return []string{StatusPending, StatusRunning, StatusCancelling}
}

// Cancelable reports whether cancellation can be requested for the job in its
// current state. Queued jobs can always be cancelled; running jobs only when
// their kind cooperates with context cancellation and the current stage has
// not entered an irreversible mutation phase.
func Cancelable(j *model.OperationJob) bool {
	if j == nil {
		return false
	}
	if j.Status == StatusPending {
		return true
	}
	if j.Status != StatusRunning {
		return false
	}
	if !runningCancelableKind(j.Kind) {
		return false
	}
	return runningCancelableStage(j.Stage)
}

func runningCancelableKind(kind string) bool {
	switch kind {
	case "luajit.download", "room.start", "room.stop", "room.restart":
		return true
	}
	return strings.HasPrefix(kind, "player.")
}

func runningCancelableStage(stage string) bool {
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case "install", "inspect", "remove", "restore", "commit", "apply", "swap", "replace":
		return false
	}
	return true
}

type CreateRequest struct {
	Kind           string
	ClusterName    string
	Target         string
	TargetID       string
	InstallationID string
	Operator       string
	Detail         string
}

// ProgressUpdate carries progress fields. Negative values mean unchanged.
type ProgressUpdate struct {
	Stage        string
	Progress     int
	Message      string
	Detail       string
	CurrentBytes int64
	TotalBytes   int64
}

type Service struct {
	db  *gorm.DB
	bus *events.Bus
}

func NewService(db *gorm.DB, bus *events.Bus) *Service {
	return &Service{db: db, bus: bus}
}

func (s *Service) publish(j *model.OperationJob) {
	if s.bus == nil || j == nil {
		return
	}
	s.bus.Publish(jobTopic, JobDTO(j))
}

// CreateTx inserts a pending job inside the caller's transaction without publishing.
func (s *Service) CreateTx(tx *gorm.DB, req CreateRequest) (*model.OperationJob, error) {
	j := &model.OperationJob{
		Kind:           req.Kind,
		ClusterName:    req.ClusterName,
		Target:         req.Target,
		TargetID:       req.TargetID,
		InstallationID: req.InstallationID,
		Operator:       req.Operator,
		Detail:         req.Detail,
		Status:         StatusPending,
	}
	if err := tx.Create(j).Error; err != nil {
		return nil, err
	}
	return j, nil
}

type receiptKey struct{}
type saveReceipt func(*gorm.DB, *model.OperationJob) error

// WithReceipt binds the request's acceptance receipt to the same transaction
// as the new pending job. No worker or subscriber sees an uncommitted job.
func WithReceipt(ctx context.Context, save func(*gorm.DB, *model.OperationJob) error) context.Context {
	return context.WithValue(ctx, receiptKey{}, saveReceipt(save))
}

func (s *Service) Create(ctx context.Context, req CreateRequest) (*model.OperationJob, error) {
	db := s.db.WithContext(ctx)
	var j *model.OperationJob
	var err error
	if save, ok := ctx.Value(receiptKey{}).(saveReceipt); ok {
		err = db.Transaction(func(tx *gorm.DB) error {
			var createErr error
			j, createErr = s.CreateTx(tx, req)
			if createErr != nil {
				return createErr
			}
			return save(tx, j)
		})
	} else {
		j, err = s.CreateTx(db, req)
	}
	if err != nil {
		return nil, err
	}
	s.publish(j)
	return j, nil
}

func (s *Service) get(ctx context.Context, id uint) (*model.OperationJob, error) {
	var j model.OperationJob
	err := s.db.WithContext(ctx).First(&j, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func isActiveStatus(status string) bool {
	return status == StatusPending || status == StatusRunning || status == StatusCancelling
}

func isTerminal(status string) bool {
	switch status {
	case StatusSucceeded, StatusFailed, StatusCancelled, StatusInterrupted:
		return true
	}
	return false
}

// Start transitions pending to running. Starting an already running job is a no-op.
func (s *Service) Start(ctx context.Context, id uint) error {
	j, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if j.Status == StatusRunning {
		return nil
	}
	if j.Status != StatusPending {
		if isTerminal(j.Status) {
			return fmt.Errorf("%w: %s", ErrTerminal, j.Status)
		}
		return fmt.Errorf("job %d cannot start from status %s", id, j.Status)
	}
	now := time.Now()
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("id = ? AND status = ?", id, StatusPending).
		Updates(map[string]any{
			"status":     StatusRunning,
			"started_at": &now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		cur, getErr := s.get(ctx, id)
		if getErr != nil {
			return getErr
		}
		if cur.Status == StatusRunning {
			return nil
		}
		if isTerminal(cur.Status) {
			return fmt.Errorf("%w: %s", ErrTerminal, cur.Status)
		}
		return fmt.Errorf("job %d cannot start from status %s", id, cur.Status)
	}
	j.Status = StatusRunning
	j.StartedAt = &now
	s.publish(j)
	return nil
}

// UpdateProgress updates non-terminal jobs only.
func (s *Service) UpdateProgress(ctx context.Context, id uint, u ProgressUpdate) error {
	j, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if !isActiveStatus(j.Status) {
		return fmt.Errorf("%w: %s", ErrTerminal, j.Status)
	}
	updates := map[string]any{}
	if u.Stage != "" {
		updates["stage"] = u.Stage
		j.Stage = u.Stage
	}
	if u.Progress >= 0 {
		updates["progress"] = u.Progress
		j.Progress = u.Progress
	}
	if u.Message != "" {
		updates["message"] = u.Message
		j.Message = u.Message
	}
	if u.Detail != "" {
		updates["detail"] = u.Detail
		j.Detail = u.Detail
	}
	if u.CurrentBytes >= 0 {
		updates["current_bytes"] = u.CurrentBytes
		j.CurrentBytes = u.CurrentBytes
	}
	if u.TotalBytes >= 0 {
		updates["total_bytes"] = u.TotalBytes
		j.TotalBytes = u.TotalBytes
	}
	if len(updates) == 0 {
		return nil
	}
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("id = ? AND status IN ?", id, activeStatuses()).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		cur, getErr := s.get(ctx, id)
		if getErr != nil {
			return getErr
		}
		if isTerminal(cur.Status) {
			return fmt.Errorf("%w: %s", ErrTerminal, cur.Status)
		}
		return fmt.Errorf("job %d cannot update progress from status %s", id, cur.Status)
	}
	if updated, getErr := s.get(ctx, id); getErr == nil {
		j = updated
	}
	s.publish(j)
	return nil
}

func marshalResult(result any) (string, error) {
	if result == nil {
		return "", nil
	}
	b, err := json.Marshal(result)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Succeed marks a pending/running/cancelling job succeeded with progress 100.
// Completion wins over a pending cancellation request so a task that finished
// its work is not misreported as cancelled.
func (s *Service) Succeed(ctx context.Context, id uint, result any) error {
	resJSON, err := marshalResult(result)
	if err != nil {
		return err
	}
	now := time.Now()
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("id = ? AND status IN ?", id, activeStatuses()).
		Updates(map[string]any{
			"status":      StatusSucceeded,
			"progress":    100,
			"finished_at": &now,
			"result":      resJSON,
			"error":       "",
			"error_code":  "",
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		cur, getErr := s.get(ctx, id)
		if getErr != nil {
			return getErr
		}
		return fmt.Errorf("%w: %s", ErrTerminal, cur.Status)
	}
	updated, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	s.publish(updated)
	return nil
}

// Fail marks a pending/running/cancelling job failed.
func (s *Service) Fail(ctx context.Context, id uint, errorCode, message string, result any) error {
	resJSON, err := marshalResult(result)
	if err != nil {
		return err
	}
	now := time.Now()
	updates := map[string]any{
		"status":      StatusFailed,
		"finished_at": &now,
		"error":       message,
		"error_code":  errorCode,
	}
	if resJSON != "" {
		updates["result"] = resJSON
	}
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("id = ? AND status IN ?", id, activeStatuses()).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		cur, getErr := s.get(ctx, id)
		if getErr != nil {
			return getErr
		}
		return fmt.Errorf("%w: %s", ErrTerminal, cur.Status)
	}
	updated, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	s.publish(updated)
	return nil
}

// Cancel requests cancellation of a pending or running job. Pending jobs are
// cancelled immediately; running jobs enter cancelling and are only finalized
// after the worker acknowledges the cancellation.
func (s *Service) Cancel(ctx context.Context, id uint) error {
	return s.requestCancel(ctx, id, true)
}

// MarkCancelling transitions a pending or running job to cancelling without
// finalizing it. Callers use this when a worker owns queued resources and must
// release them before the row becomes terminal.
func (s *Service) MarkCancelling(ctx context.Context, id uint) error {
	return s.requestCancel(ctx, id, false)
}

func (s *Service) requestCancel(ctx context.Context, id uint, finalizePending bool) error {
	for range 4 {
		j, err := s.get(ctx, id)
		if err != nil {
			return err
		}
		switch j.Status {
		case StatusCancelling:
			return nil
		case StatusPending:
			if !finalizePending {
				res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
					Where("id = ? AND status = ?", id, StatusPending).
					Updates(map[string]any{"status": StatusCancelling})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					continue
				}
				j.Status = StatusCancelling
				s.publish(j)
				return nil
			}
			now := time.Now()
			res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
				Where("id = ? AND status = ?", id, StatusPending).
				Updates(map[string]any{
					"status":      StatusCancelled,
					"finished_at": &now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			j.Status = StatusCancelled
			j.FinishedAt = &now
			s.publish(j)
			return nil
		case StatusRunning:
			if !Cancelable(j) {
				return ErrNotCancelable
			}
			res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
				Where("id = ? AND status = ? AND stage = ?", id, StatusRunning, j.Stage).
				Updates(map[string]any{"status": StatusCancelling})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			j.Status = StatusCancelling
			s.publish(j)
			return nil
		default:
			return ErrNotCancelable
		}
	}
	return ErrNotCancelable
}

// AcknowledgeCancel confirms that the worker stopped executing the job. It is
// safe to call after a cancellation request or when the worker context ends.
func (s *Service) AcknowledgeCancel(ctx context.Context, id uint) error {
	now := time.Now()
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("id = ? AND status IN ?", id, activeStatuses()).
		Updates(map[string]any{
			"status":      StatusCancelled,
			"finished_at": &now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		cur, err := s.get(ctx, id)
		if err != nil {
			return err
		}
		if cur.Status == StatusCancelled {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrTerminal, cur.Status)
	}
	updated, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	s.publish(updated)
	return nil
}

func (s *Service) Get(ctx context.Context, id uint) (*model.OperationJob, error) {
	return s.get(ctx, id)
}

func (s *Service) List(ctx context.Context, status, kind, cluster string, page, pageSize int) ([]model.OperationJob, int64, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	q := s.db.WithContext(ctx).Model(&model.OperationJob{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if kind != "" {
		q = q.Where("kind = ?", kind)
	}
	if cluster != "" {
		q = q.Where("cluster_name = ?", cluster)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var jobs []model.OperationJob
	if err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&jobs).Error; err != nil {
		return nil, 0, err
	}
	return jobs, total, nil
}

// ReconcileInterrupted marks pending/running/cancelling jobs interrupted after
// a restart. A cancelling row has no worker acknowledgement, so its outcome is
// unknown and must be surfaced as interrupted rather than cancelled.
func (s *Service) ReconcileInterrupted(ctx context.Context) (int64, error) {
	now := time.Now()
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("status IN ?", activeStatuses()).
		Updates(map[string]any{
			"status":      StatusInterrupted,
			"message":     "interrupted by restart",
			"finished_at": &now,
		})
	return res.RowsAffected, res.Error
}
