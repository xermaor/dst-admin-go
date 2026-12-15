package operation

import (
	"encoding/json"
	"errors"
	"time"

	"dst-admin-go/internal/model"

	"gorm.io/gorm"
)

const (
	JobStatusPending   = "pending"
	JobStatusRunning   = "running"
	JobStatusSucceeded = "succeeded"
	JobStatusFailed    = "failed"
)

// JobService persists long-running operations and progress updates.
type JobService struct {
	db *gorm.DB
}

func NewJobService(db *gorm.DB) *JobService {
	return &JobService{db: db}
}

func (s *JobService) Create(kind, clusterName, target string) (*model.OperationJob, error) {
	job := &model.OperationJob{
		Kind:        kind,
		ClusterName: clusterName,
		Target:      target,
		Status:      JobStatusPending,
	}
	if err := s.db.Create(job).Error; err != nil {
		return nil, err
	}
	return job, nil
}

func (s *JobService) Start(id uint) error {
	now := time.Now()
	return s.db.Model(&model.OperationJob{}).Where("id = ?", id).Updates(map[string]interface{}{
		"status":     JobStatusRunning,
		"started_at": &now,
	}).Error
}

func (s *JobService) Update(id uint, progress int, message string) error {
	updates := map[string]interface{}{}
	if progress >= 0 {
		if progress > 100 {
			progress = 100
		}
		updates["progress"] = progress
	}
	if message != "" {
		updates["message"] = message
	}
	if len(updates) == 0 {
		return nil
	}
	return s.db.Model(&model.OperationJob{}).Where("id = ?", id).Updates(updates).Error
}

func (s *JobService) Succeed(id uint, result interface{}) error {
	now := time.Now()
	resultText := ""
	if result != nil {
		if bytes, err := json.Marshal(result); err == nil {
			resultText = string(bytes)
		}
	}
	return s.db.Model(&model.OperationJob{}).Where("id = ?", id).Updates(map[string]interface{}{
		"status":      JobStatusSucceeded,
		"progress":    100,
		"message":     "完成",
		"error":       "",
		"result":      resultText,
		"finished_at": &now,
	}).Error
}

func (s *JobService) Fail(id uint, err error) error {
	now := time.Now()
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return s.db.Model(&model.OperationJob{}).Where("id = ?", id).Updates(map[string]interface{}{
		"status":      JobStatusFailed,
		"message":     "失败",
		"error":       msg,
		"finished_at": &now,
	}).Error
}

func (s *JobService) Get(id uint) (*model.OperationJob, error) {
	job := &model.OperationJob{}
	if err := s.db.First(job, id).Error; err != nil {
		return nil, err
	}
	return job, nil
}

func (s *JobService) List(limit int) ([]model.OperationJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var jobs []model.OperationJob
	err := s.db.Order("created_at desc").Limit(limit).Find(&jobs).Error
	return jobs, err
}

// RunSync creates a job, marks it running, executes fn with a progress callback
// and finalizes the job with success or failure.
func (s *JobService) RunSync(kind, clusterName, target string, fn func(update func(int, string)) (interface{}, error)) (*model.OperationJob, error) {
	job, err := s.Create(kind, clusterName, target)
	if err != nil {
		return nil, err
	}
	if err := s.Start(job.ID); err != nil {
		return job, err
	}
	result, runErr := fn(func(progress int, message string) {
		_ = s.Update(job.ID, progress, message)
	})
	if runErr != nil {
		_ = s.Fail(job.ID, runErr)
	} else if err := s.Succeed(job.ID, result); err != nil {
		return job, errors.Join(runErr, err)
	}
	updated, getErr := s.Get(job.ID)
	if getErr != nil {
		return job, errors.Join(runErr, getErr)
	}
	return updated, runErr
}

// CleanupExpiredIdempotency deletes expired idempotency records.
func CleanupExpiredIdempotency(db *gorm.DB) error {
	return db.Unscoped().Where("expires_at < ?", time.Now()).Delete(&model.IdempotencyRecord{}).Error
}
