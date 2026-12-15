package kv

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/validate"
	"errors"
	"unicode/utf8"

	"gorm.io/gorm"
)

const maxValueBytes = 64 << 10

type Service struct {
	db *gorm.DB
}

func NewService(db *gorm.DB) *Service {
	return &Service{db: db}
}

func validateKey(key string) error {
	if !validate.SafeName(key) || len(key) > 128 {
		return errors.New("无效的 key")
	}
	return nil
}

// Get returns the value for key; a missing key returns an empty value.
func (s *Service) Get(key string) (string, error) {
	if s.db == nil {
		return "", errors.New("数据库未初始化")
	}
	if err := validateKey(key); err != nil {
		return "", err
	}
	var kv model.KV
	err := s.db.Where("key = ?", key).First(&kv).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return kv.Value, nil
}

// Set inserts or updates a key/value pair.
func (s *Service) Set(key, value string) error {
	if s.db == nil {
		return errors.New("数据库未初始化")
	}
	if err := validateKey(key); err != nil {
		return err
	}
	if !utf8.ValidString(value) || len(value) > maxValueBytes {
		return errors.New("value 非法或过大")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var existing model.KV
		err := tx.Where("key = ?", key).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&model.KV{Key: key, Value: value}).Error
		}
		if err != nil {
			return err
		}
		existing.Value = value
		return tx.Save(&existing).Error
	})
}
