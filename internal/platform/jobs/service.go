package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/platform/events"

	"gorm.io/gorm"
)

const (
	StatusPending     = "pending"
	StatusRunning     = "running"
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

func (s *Service) Create(ctx context.Context, req CreateRequest) (*model.OperationJob, error) {
	j, err := s.CreateTx(s.db.WithContext(ctx), req)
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
	if j.Status != StatusPending && j.Status != StatusRunning {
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
	if err := s.db.WithContext(ctx).Model(&model.OperationJob{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return err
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

// Succeed marks a pending/running job succeeded with progress 100.
func (s *Service) Succeed(ctx context.Context, id uint, result any) error {
	j, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if j.Status != StatusPending && j.Status != StatusRunning {
		return fmt.Errorf("%w: %s", ErrTerminal, j.Status)
	}
	resJSON, err := marshalResult(result)
	if err != nil {
		return err
	}
	now := time.Now()
	if err := s.db.WithContext(ctx).Model(&model.OperationJob{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":      StatusSucceeded,
			"progress":    100,
			"finished_at": &now,
			"result":      resJSON,
			"error":       "",
			"error_code":  "",
		}).Error; err != nil {
		return err
	}
	j.Status = StatusSucceeded
	j.Progress = 100
	j.FinishedAt = &now
	j.Result = resJSON
	j.Error = ""
	j.ErrorCode = ""
	s.publish(j)
	return nil
}

// Fail marks a pending/running job failed.
func (s *Service) Fail(ctx context.Context, id uint, errorCode, message string, result any) error {
	j, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if j.Status != StatusPending && j.Status != StatusRunning {
		return fmt.Errorf("%w: %s", ErrTerminal, j.Status)
	}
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
		j.Result = resJSON
	}
	if err := s.db.WithContext(ctx).Model(&model.OperationJob{}).Where("id = ?", id).
		Updates(updates).Error; err != nil {
		return err
	}
	j.Status = StatusFailed
	j.FinishedAt = &now
	j.Error = message
	j.ErrorCode = errorCode
	s.publish(j)
	return nil
}

// Cancel transitions a pending/running job to cancelled.
func (s *Service) Cancel(ctx context.Context, id uint) error {
	j, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	if j.Status != StatusPending && j.Status != StatusRunning {
		return ErrNotCancelable
	}
	now := time.Now()
	if err := s.db.WithContext(ctx).Model(&model.OperationJob{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":      StatusCancelled,
			"finished_at": &now,
		}).Error; err != nil {
		return err
	}
	j.Status = StatusCancelled
	j.FinishedAt = &now
	s.publish(j)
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

// ReconcileInterrupted marks pending/running jobs interrupted after a restart.
func (s *Service) ReconcileInterrupted(ctx context.Context) (int64, error) {
	now := time.Now()
	res := s.db.WithContext(ctx).Model(&model.OperationJob{}).
		Where("status IN ?", []string{StatusPending, StatusRunning}).
		Updates(map[string]any{
			"status":      StatusInterrupted,
			"message":     "interrupted by restart",
			"finished_at": &now,
		})
	return res.RowsAffected, res.Error
}
