package webLink

import (
	"strings"

	"dst-admin-go/internal/model"

	"gorm.io/gorm"
)

// Service 管理导航外链配置。
type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

// List 返回全部外链，按 ID 升序。
func (s *Service) List() ([]model.WebLink, error) {
	var links []model.WebLink
	if err := s.db.Order("id ASC").Find(&links).Error; err != nil {
		return nil, err
	}
	return links, nil
}

// Create 新增外链。
func (s *Service) Create(title, url, width, height string) (*model.WebLink, error) {
	link := &model.WebLink{
		Title:  strings.TrimSpace(title),
		Url:    strings.TrimSpace(url),
		Width:  strings.TrimSpace(width),
		Height: strings.TrimSpace(height),
	}
	if err := s.db.Create(link).Error; err != nil {
		return nil, err
	}
	return link, nil
}

// Delete 删除指定外链。
func (s *Service) Delete(id uint) error {
	return s.db.Delete(&model.WebLink{}, id).Error
}
