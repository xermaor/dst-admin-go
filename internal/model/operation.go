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
	Status         string     `json:"status" gorm:"index;default:pending"` // pending/running/succeeded/failed/cancelled/interrupted
	Progress       int        `json:"progress"`
	Message        string     `json:"message"`
	Error          string     `json:"error"`
	ErrorCode      string     `json:"errorCode"`
	Result         string     `json:"result" gorm:"type:text"`
	Stage          string     `json:"stage"`
	Detail         string     `json:"detail" gorm:"type:text"`
	CurrentBytes   int64      `json:"currentBytes"`
	TotalBytes     int64      `json:"totalBytes"`
	Operator       string     `json:"operator"`
	TargetID       string     `json:"targetId"`
	InstallationID string     `json:"installationId"`
	StartedAt      *time.Time `json:"startedAt"`
	FinishedAt     *time.Time `json:"finishedAt"`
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
	RequestHash  string    `json:"requestHash"`
	Scope        string    `json:"scope" gorm:"index"`
	JobID        uint      `json:"jobId"`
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
