package model

import "gorm.io/gorm"

// AuditLog records dangerous panel operations (config changes, world deletes,
// restores, LuaJIT and player management actions) with the acting user and
// outcome. It complements domain-specific tables such as PlayerOperation.
type AuditLog struct {
	gorm.Model
	ClusterName string `json:"clusterName" gorm:"index"`
	Actor       string `json:"actor" gorm:"index"`
	Action      string `json:"action" gorm:"index"`
	Target      string `json:"target"`
	Detail      string `json:"detail" gorm:"type:text"`
	Result      string `json:"result"`
	ErrorCode   string `json:"errorCode"`
	RequestID   string `json:"requestId"`
}
