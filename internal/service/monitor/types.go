package monitor

import (
	"time"

	"dst-admin-go/internal/service/playerstate"
)

const (
	worldHistoryLimit  = 1200
	maxRecentEvents    = 500
	snapshotEventLimit = 100
	maxAlerts          = 100
)

// WorldState is the latest sampled runtime state for one world.
type WorldState struct {
	UUID          string    `json:"uuid"`
	Name          string    `json:"name"`
	IsMaster      bool      `json:"isMaster"`
	Running       bool      `json:"running"`
	PID           int       `json:"pid"`
	CPUPercent    float64   `json:"cpuPercent"`
	RSSBytes      int64     `json:"rssBytes"`
	VSZBytes      int64     `json:"vszBytes"`
	UptimeSec     int64     `json:"uptimeSec"`
	PlayersOnline int       `json:"playersOnline"`
	Day           float64   `json:"day"`
	Season        string    `json:"season"`
	Phase         string    `json:"phase"`
	Error         string    `json:"error"`
	Ts            time.Time `json:"ts,omitempty"`
}

// WorldHistoryPoint is one point in a world's resource history ring.
type WorldHistoryPoint struct {
	Ts            time.Time `json:"ts"`
	CPUPercent    float64   `json:"cpuPercent"`
	RSSBytes      int64     `json:"rssBytes"`
	PlayersOnline int       `json:"playersOnline"`
}

// EventDTO is the monitor representation of a collected game event.
type EventDTO struct {
	Type      string `json:"type"`
	Time      string `json:"time"`
	WorldUUID string `json:"worldUuid"`
	Name      string `json:"name"`
	KuID      string `json:"kuId"`
	Role      string `json:"role"`
	Detail    string `json:"detail"`
}

// AlertTarget identifies the subject of an alert.
type AlertTarget struct {
	KuID      string `json:"kuId,omitempty"`
	WorldUUID string `json:"worldUuid,omitempty"`
}

// Alert is a monitor alert entry.
type Alert struct {
	ID       string      `json:"id"`
	Rule     string      `json:"rule"`
	Severity string      `json:"severity"`
	Target   AlertTarget `json:"target"`
	Message  string      `json:"message"`
	Ts       time.Time   `json:"ts"`
	Read     bool        `json:"read"`
}

// PlayersSnapshot is the latest complete player snapshot for one world.
type PlayersSnapshot struct {
	WorldUUID string                       `json:"worldUuid"`
	Ts        time.Time                    `json:"ts"`
	Players   []playerstate.PlayerSnapshot `json:"players"`
}

// PlayerUpdate is an individual player update event payload.
type PlayerUpdate struct {
	WorldUUID string                     `json:"worldUuid"`
	Ts        time.Time                  `json:"ts"`
	Player    playerstate.PlayerSnapshot `json:"player"`
}

// SystemMetrics is the latest host resource sample.
type SystemMetrics struct {
	CPUPercent float64   `json:"cpuPercent"`
	MemPercent float64   `json:"memPercent"`
	MemUsed    uint64    `json:"memUsed"`
	MemTotal   uint64    `json:"memTotal"`
	GoRoutines int       `json:"goRoutines"`
	UptimeSec  int64     `json:"uptimeSec"`
	CheckedAt  time.Time `json:"checkedAt"`
}

// Snapshot is the consistent monitor baseline used by REST polling and the
// initial SSE snapshot event.
type Snapshot struct {
	Epoch         string                         `json:"epoch"`
	Seq           uint64                         `json:"seq"`
	Ts            time.Time                      `json:"ts"`
	ClusterName   string                         `json:"clusterName,omitempty"`
	Worlds        []WorldState                   `json:"worlds"`
	Players       []PlayersSnapshot              `json:"players"`
	Events        []EventDTO                     `json:"events"`
	Alerts        []Alert                        `json:"alerts"`
	Jobs          []map[string]any               `json:"jobs"`
	Luajit        any                            `json:"luajit"`
	System        SystemMetrics                  `json:"system"`
	WorldsHistory map[string][]WorldHistoryPoint `json:"worldsHistory,omitempty"`
}

// SSEEnvelope is the data payload wrapped around every monitor SSE event.
type SSEEnvelope struct {
	Epoch   string    `json:"epoch"`
	Seq     uint64    `json:"seq"`
	Ts      time.Time `json:"ts"`
	Payload any       `json:"payload,omitempty"`
}
