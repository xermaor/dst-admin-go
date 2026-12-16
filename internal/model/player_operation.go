package model

import (
	"time"

	"gorm.io/gorm"
)

// PlayerOperation records typed player actions and moderation operations for
// auditing, history and idempotent verification. Status values:
// queued/submitted/confirmed/failed/unconfirmed.
type PlayerOperation struct {
	gorm.Model
	Operator    string `json:"operator" gorm:"index"`
	ClusterName string `json:"clusterName" gorm:"index"`
	WorldUUID   string `json:"worldUuid" gorm:"index"`
	KuID        string `json:"kuId" gorm:"index"`
	SteamID     string `json:"steamId"`
	Name        string `json:"name"`
	Action      string `json:"action" gorm:"index"`
	Params      string `json:"params" gorm:"type:text"`
	Reason      string `json:"reason"`
	Confirm     bool   `json:"confirm"`
	RequestID   string `json:"requestId" gorm:"index"`
	JobID       uint   `json:"jobId"`
	Status      string `json:"status" gorm:"index"`
	ErrorCode   string `json:"errorCode"`
	Message     string `json:"message"`
	Before      string `json:"before" gorm:"type:text"`
	After       string `json:"after" gorm:"type:text"`
	ListStatus  string `json:"listStatus"`
	KickStatus  string `json:"kickStatus"`
	DurationMs  int64  `json:"durationMs"`
	CompletedAt *time.Time
}
