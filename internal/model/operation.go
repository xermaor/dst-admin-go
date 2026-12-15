package model

import (
	"time"

	"gorm.io/gorm"
)

// OperationJob records long-running management operations and their progress.
type OperationJob struct {
	gorm.Model
	Kind        string     `json:"kind" gorm:"index;not null"`
	ClusterName string     `json:"clusterName" gorm:"index"`
	Target      string     `json:"target" gorm:"index"`
	Status      string     `json:"status" gorm:"index;default:pending"` // pending/running/succeeded/failed
	Progress    int        `json:"progress"`
	Message     string     `json:"message"`
	Error       string     `json:"error"`
	Result      string     `json:"result" gorm:"type:text"`
	StartedAt   *time.Time `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
}

// IdempotencyRecord stores completed or in-flight idempotent write requests.
type IdempotencyRecord struct {
	gorm.Model
	Key          string    `json:"key" gorm:"uniqueIndex;not null"`
	Method       string    `json:"method"`
	Path         string    `json:"path"`
	Status       int       `json:"status"` // 0 means in-flight
	ContentType  string    `json:"contentType"`
	ResponseBody string    `json:"responseBody" gorm:"type:text"`
	ExpiresAt    time.Time `json:"expiresAt" gorm:"index"`
}

// ConsoleRecord persists console commands issued through the panel for auditing.
type ConsoleRecord struct {
	gorm.Model
	ClusterName string `json:"clusterName" gorm:"index"`
	LevelName   string `json:"levelName" gorm:"index"`
	Command     string `json:"command"`
	Operator    string `json:"operator"`
	Success     bool   `json:"success"`
	Message     string `json:"message"`
}
