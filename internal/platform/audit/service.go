// Package audit persists cross-domain audit records for dangerous operations.
package audit

import (
	"context"
	"dst-admin-go/internal/model"
	"time"

	"gorm.io/gorm"
)

// Entry is a single audit record to persist.
type Entry struct {
	ClusterName string
	Actor       string
	Action      string
	Target      string
	Detail      string
	Result      string
	ErrorCode   string
	RequestID   string
}

// Service writes and queries audit records.
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

// Record stores an entry. It never returns an error to callers if the audit
// write fails? It does return the error so handlers can decide; callers should
// log it and keep the domain result.
func (s *Service) Record(ctx context.Context, e Entry) error {
	if s == nil || s.db == nil {
		return nil
	}
	row := &model.AuditLog{
		ClusterName: e.ClusterName,
		Actor:       e.Actor,
		Action:      e.Action,
		Target:      e.Target,
		Detail:      e.Detail,
		Result:      e.Result,
		ErrorCode:   e.ErrorCode,
		RequestID:   e.RequestID,
	}
	return s.db.WithContext(ctx).Create(row).Error
}

// ListFilter filters audit records.
type ListFilter struct {
	ClusterName string
	Actor       string
	Action      string
	Target      string
	From        *time.Time
	To          *time.Time
	Page        int
	PageSize    int
}

// List returns newest-first audit records and total count.
func (s *Service) List(ctx context.Context, f ListFilter) ([]model.AuditLog, int64, error) {
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 {
		f.PageSize = 20
	}
	if f.PageSize > 100 {
		f.PageSize = 100
	}
	q := s.db.WithContext(ctx).Model(&model.AuditLog{})
	if f.ClusterName != "" {
		q = q.Where("cluster_name = ?", f.ClusterName)
	}
	if f.Actor != "" {
		q = q.Where("actor = ?", f.Actor)
	}
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	if f.Target != "" {
		q = q.Where("target = ?", f.Target)
	}
	if f.From != nil {
		q = q.Where("created_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("created_at <= ?", *f.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.AuditLog
	err := q.Order("created_at DESC, id DESC").Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&rows).Error
	return rows, total, err
}
