package dstConfig

import (
	"dst-admin-go/internal/config"

	"gorm.io/gorm"
)

func NewDstConfig(cfg *config.Config, db *gorm.DB) Config {
	return NewOneDstConfig(cfg, db)
}
