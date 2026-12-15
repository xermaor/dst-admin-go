package model

import (
	"time"

	"gorm.io/gorm"
)

// FleetAgent registers a remote DST agent host managed by the panel.
type FleetAgent struct {
	gorm.Model
	Name       string     `json:"name" gorm:"uniqueIndex;not null"`
	BaseURL    string     `json:"baseUrl" gorm:"not null"`
	Token      string     `json:"-"`
	Enabled    bool       `json:"enabled" gorm:"default:true"`
	LastStatus string     `json:"lastStatus"`
	LastError  string     `json:"lastError"`
	LastSeen   *time.Time `json:"lastSeen"`
}
