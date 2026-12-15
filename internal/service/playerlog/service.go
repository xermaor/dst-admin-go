package playerlog

import (
	"dst-admin-go/internal/model"
	"errors"
	"strings"

	"gorm.io/gorm"
)

const (
	defaultPageSize = 10
	maxPageSize     = 100
)

// Filter narrows a player log page query using substring matches.
type Filter struct {
	Name    string
	KuID    string
	SteamID string
	Role    string
	Action  string
	IP      string
}

// Page is one page of player logs plus pagination metadata.
type Page struct {
	Data       []model.PlayerLog
	Page       int
	Size       int
	Total      int64
	TotalPages int64
}

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

func normalizePaging(page, size int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	return page, size
}

func likeValue(value string) string {
	return "%" + strings.TrimSpace(value) + "%"
}

func (s *Service) filtered(filter Filter) *gorm.DB {
	query := s.db.Model(&model.PlayerLog{})
	if filter.Name != "" {
		query = query.Where("name LIKE ?", likeValue(filter.Name))
	}
	if filter.KuID != "" {
		query = query.Where("ku_id LIKE ?", likeValue(filter.KuID))
	}
	if filter.SteamID != "" {
		query = query.Where("steam_id LIKE ?", likeValue(filter.SteamID))
	}
	if filter.Role != "" {
		query = query.Where("role LIKE ?", likeValue(filter.Role))
	}
	if filter.Action != "" {
		query = query.Where("action LIKE ?", likeValue(filter.Action))
	}
	if filter.IP != "" {
		query = query.Where("ip LIKE ?", likeValue(filter.IP))
	}
	return query
}

// QueryPage returns player logs ordered newest first.
func (s *Service) QueryPage(filter Filter, page, size int) (Page, error) {
	if s.db == nil {
		return Page{}, errors.New("数据库未初始化")
	}
	page, size = normalizePaging(page, size)
	logs := make([]model.PlayerLog, 0)
	if err := s.filtered(filter).Order("created_at desc").Limit(size).Offset((page - 1) * size).Find(&logs).Error; err != nil {
		return Page{}, err
	}
	var total int64
	if err := s.filtered(filter).Count(&total).Error; err != nil {
		return Page{}, err
	}
	totalPages := total / int64(size)
	if total%int64(size) != 0 {
		totalPages++
	}
	return Page{
		Data:       logs,
		Page:       page,
		Size:       size,
		Total:      total,
		TotalPages: totalPages,
	}, nil
}

// DeleteIDs removes the given player log IDs.
func (s *Service) DeleteIDs(ids []int64) error {
	if s.db == nil {
		return errors.New("数据库未初始化")
	}
	if len(ids) == 0 {
		return errors.New("ids 不能为空")
	}
	return s.db.Delete(&model.PlayerLog{}, ids).Error
}

// DeleteAll removes every player log.
func (s *Service) DeleteAll() error {
	if s.db == nil {
		return errors.New("数据库未初始化")
	}
	return s.db.Where("1 = 1").Delete(&model.PlayerLog{}).Error
}
