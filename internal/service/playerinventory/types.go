package playerinventory

import (
	"errors"
	"time"
)

const (
	StatusComplete = "complete"
	StatusPartial  = "partial"

	CoverageStandardComponents = "standard_components"

	AvailabilityKnown     = "known"
	AvailabilityValueOnly = "value_only"
	AvailabilityUnknown   = "unknown"

	RecordSourceSerialized = "serialized"
	RecordSourceLive       = "live"
)

// Metric is one bounded item attribute. Missing maximums stay null instead of
// being guessed from the remaining value.
type Metric struct {
	Value        *float64 `json:"value"`
	Maximum      *float64 `json:"maximum,omitempty"`
	Ratio        *float64 `json:"ratio,omitempty"`
	Unit         string   `json:"unit,omitempty"`
	Availability string   `json:"availability"`
	Reason       string   `json:"reason,omitempty"`
}

// Item is one inventory, equipment, active-hand, or nested container item.
type Item struct {
	NodeID        string            `json:"nodeId,omitempty"`
	Slot          string            `json:"slot"`
	Prefab        string            `json:"prefab"`
	Name          string            `json:"name,omitempty"`
	NameSource    string            `json:"nameSource,omitempty"`
	Count         *float64          `json:"count"`
	RecordSource  string            `json:"recordSource,omitempty"`
	Metrics       map[string]Metric `json:"metrics,omitempty"`
	Contents      []Item            `json:"contents,omitempty"`
	ContainerKind string            `json:"containerKind,omitempty"`
	SlotCount     *int              `json:"slotCount,omitempty"`
	Warnings      []string          `json:"warnings,omitempty"`
}

// Candidate identifies one save snapshot source when more than one directory
// or session can match a player.
type Candidate struct {
	SourceID       string     `json:"sourceId"`
	WorldID        string     `json:"worldId,omitempty"`
	WorldName      string     `json:"worldName,omitempty"`
	SessionID      string     `json:"sessionId"`
	FileModifiedAt *time.Time `json:"fileModifiedAt,omitempty"`
}

// Result is the shared inventory snapshot model for save and live sources.
type Result struct {
	PlayerID       string      `json:"playerId"`
	LevelName      string      `json:"levelName"`
	SessionID      string      `json:"sessionId"`
	SourceID       string      `json:"sourceId,omitempty"`
	FileName       string      `json:"fileName"`
	CapturedAt     time.Time   `json:"capturedAt"`
	SavedAt        *time.Time  `json:"savedAt,omitempty"`
	FileModifiedAt *time.Time  `json:"fileModifiedAt,omitempty"`
	TimeSource     string      `json:"timeSource,omitempty"`
	Character      string      `json:"character,omitempty"`
	Status         string      `json:"status"`
	Coverage       string      `json:"coverage"`
	Empty          bool        `json:"empty"`
	SlotCount      *int        `json:"slotCount,omitempty"`
	Equipment      []Item      `json:"equipment"`
	Inventory      []Item      `json:"inventory"`
	ActiveItem     *Item       `json:"activeItem,omitempty"`
	Warnings       []string    `json:"warnings"`
	LimitsReached  []string    `json:"limitsReached"`
	Partial        bool        `json:"partial"`
	Candidates     []Candidate `json:"candidates,omitempty"`
	Source         string      `json:"source"`
}

// SaveOptions selects a save snapshot source.
type SaveOptions struct {
	SessionID string
	SourceID  string
	Refresh   bool
}

// AmbiguousSourceError is returned when several saved player snapshots match
// without an explicit sourceId.
type AmbiguousSourceError struct {
	Candidates []Candidate
}

func (e *AmbiguousSourceError) Error() string {
	return "存在多个玩家存档来源，请选择 sourceId"
}

// ErrSourceNotFound is returned when sourceId does not match any candidate.
var ErrSourceNotFound = errors.New("指定的玩家存档来源不存在")

func limitCode(code string) string {
	switch code {
	case "DEPTH_LIMIT":
		return "容器嵌套超过深度限制"
	case "ITEM_LIMIT":
		return "物品数量达到上限"
	case "WORK_LIMIT":
		return "解析工作量达到上限"
	case "INVALID_ITEM":
		return "存在无效物品记录"
	default:
		return code
	}
}
