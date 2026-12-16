package playerops

import "time"

// Operation statuses recorded for each target.
const (
	StatusConfirmed   = "confirmed"
	StatusSubmitted   = "submitted"
	StatusFailed      = "failed"
	StatusUnconfirmed = "unconfirmed"
)

// Action risk levels.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// Action groups.
const (
	GroupVitals     = "vitals"
	GroupLifecycle  = "lifecycle"
	GroupMovement   = "movement"
	GroupInventory  = "inventory"
	GroupCharacter  = "character"
	GroupModeration = "moderation"
)

// Verification modes.
const (
	VerifyNone     = "none"
	VerifySnapshot = "snapshot"
	VerifyMarker   = "marker"
)

// ParamMeta describes one action parameter for validation and UI form
// generation.
type ParamMeta struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Required    bool     `json:"required"`
	Default     any      `json:"default,omitempty"`
	Description string   `json:"description,omitempty"`
}

// ActionMeta is the server-owned metadata for a typed player action.
type ActionMeta struct {
	ID                  string      `json:"id"`
	Group               string      `json:"group"`
	LabelKey            string      `json:"labelKey"`
	DescriptionKey      string      `json:"descriptionKey"`
	Params              []ParamMeta `json:"params"`
	Risk                string      `json:"risk"`
	RequiresConfirm     bool        `json:"requiresConfirm"`
	RequiresConfirmText bool        `json:"requiresConfirmText"`
	RequiresReason      bool        `json:"requiresReason"`
	OnlineOnly          bool        `json:"onlineOnly"`
	Batchable           bool        `json:"batchable"`
	Idempotent          bool        `json:"idempotent"`
	ConfirmText         string      `json:"confirmText,omitempty"`
	Verify              string      `json:"verify"`
	Enabled             bool        `json:"enabled"`
	VerificationNote    string      `json:"verificationNote,omitempty"`
}

// OperationRequest is the typed body of POST /api/v2/players/operations.
type OperationRequest struct {
	WorldUUID   string         `json:"worldUuid"`
	PlayerIDs   []string       `json:"playerIds"`
	Action      string         `json:"action"`
	Params      map[string]any `json:"params"`
	Reason      string         `json:"reason"`
	Confirm     bool           `json:"confirm"`
	ConfirmText string         `json:"confirmText"`
}

// OperationResult is the per-target outcome of a player operation.
type OperationResult struct {
	KuID       string `json:"kuId"`
	Status     string `json:"status"`
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	ErrorCode  string `json:"errorCode"`
	Before     any    `json:"before"`
	After      any    `json:"after"`
	ListStatus string `json:"listStatus,omitempty"`
	KickStatus string `json:"kickStatus,omitempty"`
}

// OperationResponse is returned by synchronous execution or accepted as a job.
type OperationResponse struct {
	Results []OperationResult `json:"results"`
	JobID   *uint             `json:"jobId"`
}

// OperationFilter filters persisted player operation history.
type OperationFilter struct {
	Operator  string
	Action    string
	KuID      string
	WorldUUID string
	Status    string
	From      *time.Time
	To        *time.Time
	Page      int
	PageSize  int
}

// GiveItem is one normalized item entry in a give_items action.
type GiveItem struct {
	Prefab string `json:"prefab"`
	Amount int    `json:"amount"`
}
