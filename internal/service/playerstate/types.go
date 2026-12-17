package playerstate

import (
	"time"

	"dst-admin-go/internal/service/playerinventory"
)

// FieldState describes whether one sampled player field was available and why.
type FieldState struct {
	Availability string `json:"availability"`
	Reason       string `json:"reason,omitempty"`
}

// Vital is a current/max/percent triple for a player vitals bar. Missing
// values stay null instead of being reported as zero or full.
type Vital struct {
	Current *float64 `json:"current"`
	Max     *float64 `json:"max"`
	Percent *float64 `json:"percent"`
}

// Position is the player's world position on the X/Z plane.
type Position struct {
	X float64 `json:"x"`
	Z float64 `json:"z"`
}

// Equipment lists the equipped hand/head/body item prefabs.
type Equipment struct {
	Hand string `json:"hand"`
	Head string `json:"head"`
	Body string `json:"body"`
}

// InventorySummary counts carried inventory and backpack items.
type InventorySummary struct {
	Items         int `json:"items"`
	BackpackItems int `json:"backpackItems"`
}

// PlayerSnapshot is the live snapshot of an in-world player gathered by the
// versioned Lua snapshot script.
type PlayerSnapshot struct {
	KuID             string                `json:"kuId"`
	SteamID          string                `json:"steamId"`
	Name             string                `json:"name"`
	Prefab           string                `json:"prefab"`
	WorldUUID        string                `json:"worldUuid"`
	Day              float64               `json:"day"`
	Health           Vital                 `json:"health"`
	Hunger           Vital                 `json:"hunger"`
	Sanity           Vital                 `json:"sanity"`
	Temperature      *float64              `json:"temperature"`
	Moisture         *float64              `json:"moisture"`
	IsGhost          bool                  `json:"isGhost"`
	IsInvincible     bool                  `json:"isInvincible"`
	Position         Position              `json:"position"`
	Equipment        Equipment             `json:"equipment"`
	InventorySummary InventorySummary      `json:"inventorySummary"`
	Roles            []string              `json:"roles"`
	SessionStartedAt *string               `json:"sessionStartedAt"`
	GameplayState    string                `json:"gameplayState,omitempty"`
	Fields           map[string]FieldState `json:"fields,omitempty"`
}

// Identity is the aggregated known-player record across DB sources and access
// lists. Identity records are never merged across distinct KuIds.
type Identity struct {
	KuID         string     `json:"kuId"`
	SteamID      string     `json:"steamId"`
	Name         string     `json:"name"`
	Prefab       string     `json:"prefab"`
	LastOnlineAt *time.Time `json:"lastOnlineAt,omitempty"`
	LastWorld    string     `json:"lastWorld"`
	IP           string     `json:"ip"`
	Roles        []string   `json:"roles"`
	Online       bool       `json:"online"`
	WorldUUID    string     `json:"worldUuid,omitempty"`
}

// Event is one unified timeline item for a player.
type Event struct {
	Type      string `json:"type"`
	Time      string `json:"time"`
	WorldUUID string `json:"worldUuid"`
	Name      string `json:"name"`
	KuID      string `json:"kuId"`
	Role      string `json:"role"`
	Detail    string `json:"detail"`
	Source    string `json:"source"`
}

// PlayerDetail combines the optional live snapshot with identity and recent
// timeline events.
type PlayerDetail struct {
	Online       bool            `json:"online"`
	Snapshot     *PlayerSnapshot `json:"snapshot"`
	Identity     Identity        `json:"identity"`
	RecentEvents []Event         `json:"recentEvents"`
}

// WorldInfo is the live environment state sampled from TheWorld.state.
type WorldInfo struct {
	Day                   float64 `json:"day"`
	Time                  float64 `json:"time"`
	TimeInPhase           float64 `json:"timeInPhase"`
	Phase                 string  `json:"phase"`
	IsCave                bool    `json:"isCave"`
	Season                string  `json:"season"`
	ElapsedDaysInSeason   float64 `json:"elapsedDaysInSeason"`
	RemainingDaysInSeason float64 `json:"remainingDaysInSeason"`
	SeasonProgress        float64 `json:"seasonProgress"`
	MoonPhase             string  `json:"moonPhase"`
	IsWaxingMoon          bool    `json:"isWaxingMoon"`
	IsFullMoon            bool    `json:"isFullMoon"`
	IsNewMoon             bool    `json:"isNewMoon"`
	Temperature           float64 `json:"temperature"`
	Moisture              float64 `json:"moisture"`
	Wetness               float64 `json:"wetness"`
	Precipitation         string  `json:"precipitation"`
	IsRaining             bool    `json:"isRaining"`
	IsSnowing             bool    `json:"isSnowing"`
	IsLunarHailing        bool    `json:"isLunarHailing"`
	IsAcidRaining         bool    `json:"isAcidRaining"`
	SnowLevel             float64 `json:"snowLevel"`
	IsSnowCovered         bool    `json:"isSnowCovered"`
	IsAlterAwake          bool    `json:"isAlterAwake"`
	NightmarePhase        string  `json:"nightmarePhase"`
}

// HasData reports whether the snapshot contained world environment fields.
func (w WorldInfo) HasData() bool {
	return w.Day > 0 || w.Season != "" || w.Phase != "" || w.MoonPhase != "" || w.Temperature != 0
}

// WorldSnapshot is one world's snapshot response.
type WorldSnapshot struct {
	WorldUUID   string           `json:"worldUuid"`
	RequestedAt time.Time        `json:"requestedAt"`
	World       WorldInfo        `json:"world"`
	Players     []PlayerSnapshot `json:"players"`
}

// WorldError describes a per-world failure in an aggregate online query.
type WorldError struct {
	WorldUUID string `json:"worldUuid"`
	ErrorCode string `json:"errorCode"`
	Message   string `json:"message"`
}

// OnlineResult is the aggregate response across running worlds.
type OnlineResult struct {
	Worlds      []WorldSnapshot `json:"worlds"`
	Errors      []WorldError    `json:"errors"`
	RequestedAt time.Time       `json:"requestedAt"`
}

// PlayerFilter filters the known/offline player list.
type PlayerFilter struct {
	Query    string
	Status   string
	Role     string
	World    string
	Page     int
	PageSize int
}

// HistoryFilter filters a player's unified event timeline.
type HistoryFilter struct {
	From     *time.Time
	To       *time.Time
	Types    []string
	Page     int
	PageSize int
}

// InventorySnapshot is the unified read-only inventory DTO returned by the
// inventory query endpoint for both live and save-backed sources.
type InventorySnapshot struct {
	KuID           string                      `json:"kuId"`
	WorldUUID      string                      `json:"worldUuid,omitempty"`
	SourceID       string                      `json:"sourceId,omitempty"`
	CapturedAt     time.Time                   `json:"capturedAt"`
	SavedAt        *time.Time                  `json:"savedAt,omitempty"`
	FileModifiedAt *time.Time                  `json:"fileModifiedAt,omitempty"`
	TimeSource     string                      `json:"timeSource,omitempty"`
	LevelName      string                      `json:"levelName"`
	SessionID      string                      `json:"sessionId"`
	FileName       string                      `json:"fileName"`
	Character      string                      `json:"character,omitempty"`
	Status         string                      `json:"status"`
	Coverage       string                      `json:"coverage"`
	Empty          bool                        `json:"empty"`
	SlotCount      *int                        `json:"slotCount,omitempty"`
	Equipment      []playerinventory.Item      `json:"equipment"`
	Inventory      []playerinventory.Item      `json:"inventory"`
	ActiveItem     *playerinventory.Item       `json:"activeItem,omitempty"`
	Warnings       []string                    `json:"warnings"`
	LimitsReached  []string                    `json:"limitsReached"`
	Partial        bool                        `json:"partial"`
	Candidates     []playerinventory.Candidate `json:"candidates,omitempty"`
	Source         string                      `json:"source"`
}
