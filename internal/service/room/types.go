package room

import (
	"strings"

	"dst-admin-go/internal/service/gameConfig"
)

// WorldSummary describes a single world/shard in the room overview.
type WorldSummary struct {
	Uuid          string   `json:"uuid"`
	Name          string   `json:"name"`
	IsMaster      bool     `json:"isMaster"`
	Running       bool     `json:"running"`
	Status        string   `json:"status"`
	Port          uint     `json:"port"`
	CpuPercent    *float64 `json:"cpuPercent,omitempty"`
	RssBytes      *int64   `json:"rssBytes,omitempty"`
	PlayersOnline *int     `json:"playersOnline,omitempty"`
}

// SaveHealthSummary is the compact save-health state embedded in Overview.
type SaveHealthSummary struct {
	Status     string   `json:"status"`
	IssueCount int      `json:"issueCount"`
	Issues     []string `json:"issues,omitempty"`
}

// LuaJitSummary is a placeholder until the LuaJIT domain publishes room state.
type LuaJitSummary struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version"`
}

// Overview is the aggregated room snapshot.
type Overview struct {
	ClusterName   string             `json:"clusterName"`
	Worlds        []WorldSummary     `json:"worlds"`
	RunningWorlds int                `json:"runningWorlds"`
	TotalWorlds   int                `json:"totalWorlds"`
	SaveHealth    *SaveHealthSummary `json:"saveHealth,omitempty"`
	LuaJit        LuaJitSummary      `json:"luaJit"`
	GeneratedAt   string             `json:"generatedAt"`
}

// ConfigDTO is the camelCase representation of cluster.ini plus token state.
// The raw token is only populated when explicitly requested via revealToken.
type ConfigDTO struct {
	ClusterName        string `json:"clusterName"`
	ClusterDescription string `json:"clusterDescription"`
	ClusterIntention   string `json:"clusterIntention"`
	ClusterPassword    string `json:"clusterPassword"`
	ClusterLanguage    string `json:"clusterLanguage"`
	MaxPlayers         uint   `json:"maxPlayers"`
	GameMode           string `json:"gameMode"`
	Pvp                bool   `json:"pvp"`
	PauseWhenNoPlayers bool   `json:"pauseWhenNoPlayers"`
	VoteEnabled        bool   `json:"voteEnabled"`
	VoteKickEnabled    bool   `json:"voteKickEnabled"`
	LanOnlyCluster     bool   `json:"lanOnlyCluster"`
	OfflineCluster     bool   `json:"offlineCluster"`
	WhitelistSlots     uint   `json:"whitelistSlots"`
	TickRate           uint   `json:"tickRate"`
	ConsoleEnabled     bool   `json:"consoleEnabled"`
	MaxSnapshots       uint   `json:"maxSnapshots"`
	ShardEnabled       bool   `json:"shardEnabled"`
	BindIp             string `json:"bindIp"`
	MasterIp           string `json:"masterIp"`
	MasterPort         uint   `json:"masterPort"`
	ClusterKey         string `json:"clusterKey"`
	SteamGroupId       string `json:"steamGroupId"`
	SteamGroupOnly     bool   `json:"steamGroupOnly"`
	SteamGroupAdmins   bool   `json:"steamGroupAdmins"`
	ClusterToken       string `json:"clusterToken"`
	TokenSet           bool   `json:"tokenSet"`
	ETag               string `json:"etag"`
}

// ConfigUpdate carries pointer fields so callers only mutate supplied values.
type ConfigUpdate struct {
	ClusterName        *string `json:"clusterName"`
	ClusterDescription *string `json:"clusterDescription"`
	ClusterIntention   *string `json:"clusterIntention"`
	ClusterPassword    *string `json:"clusterPassword"`
	ClusterLanguage    *string `json:"clusterLanguage"`
	MaxPlayers         *uint   `json:"maxPlayers"`
	GameMode           *string `json:"gameMode"`
	Pvp                *bool   `json:"pvp"`
	PauseWhenNoPlayers *bool   `json:"pauseWhenNoPlayers"`
	VoteEnabled        *bool   `json:"voteEnabled"`
	VoteKickEnabled    *bool   `json:"voteKickEnabled"`
	LanOnlyCluster     *bool   `json:"lanOnlyCluster"`
	OfflineCluster     *bool   `json:"offlineCluster"`
	WhitelistSlots     *uint   `json:"whitelistSlots"`
	TickRate           *uint   `json:"tickRate"`
	ConsoleEnabled     *bool   `json:"consoleEnabled"`
	MaxSnapshots       *uint   `json:"maxSnapshots"`
	ShardEnabled       *bool   `json:"shardEnabled"`
	BindIp             *string `json:"bindIp"`
	MasterIp           *string `json:"masterIp"`
	MasterPort         *uint   `json:"masterPort"`
	ClusterKey         *string `json:"clusterKey"`
	SteamGroupId       *string `json:"steamGroupId"`
	SteamGroupOnly     *bool   `json:"steamGroupOnly"`
	SteamGroupAdmins   *bool   `json:"steamGroupAdmins"`

	// ClusterToken replaces the stored token when non-empty. ClearToken removes
	// it. Setting both in one request is rejected.
	ClusterToken string `json:"clusterToken"`
	ClearToken   bool   `json:"clearToken"`
}

// AccessListDTO represents one of admins/whitelist/blacklist.
type AccessListDTO struct {
	List      string   `json:"list"`
	Items     []string `json:"items"`
	ETag      string   `json:"etag"`
	UpdatedAt string   `json:"updatedAt,omitempty"`
}

// HealthCheck is a single diagnostic result in the room health report.
type HealthCheck struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Fixable bool   `json:"fixable"`
}

// HealthDTO is the room health report.
type HealthDTO struct {
	Status    string        `json:"status"`
	Checks    []HealthCheck `json:"checks"`
	CheckedAt string        `json:"checkedAt"`
}

// applyConfigUpdate mutates ini in place using only fields present in update.
func applyConfigUpdate(ini *gameConfig.ClusterIni, u ConfigUpdate) {
	if u.ClusterName != nil {
		ini.ClusterName = strings.TrimSpace(*u.ClusterName)
	}
	if u.ClusterDescription != nil {
		ini.ClusterDescription = *u.ClusterDescription
	}
	if u.ClusterIntention != nil {
		ini.ClusterIntention = *u.ClusterIntention
	}
	if u.ClusterPassword != nil {
		ini.ClusterPassword = *u.ClusterPassword
	}
	if u.ClusterLanguage != nil {
		ini.ClusterLanguage = *u.ClusterLanguage
	}
	if u.MaxPlayers != nil {
		ini.MaxPlayers = *u.MaxPlayers
	}
	if u.GameMode != nil {
		ini.GameMode = strings.ToLower(strings.TrimSpace(*u.GameMode))
	}
	if u.Pvp != nil {
		ini.Pvp = *u.Pvp
	}
	if u.PauseWhenNoPlayers != nil {
		ini.PauseWhenNobody = *u.PauseWhenNoPlayers
	}
	if u.VoteEnabled != nil {
		ini.VoteEnabled = *u.VoteEnabled
	}
	if u.VoteKickEnabled != nil {
		ini.VoteKickEnabled = *u.VoteKickEnabled
	}
	if u.LanOnlyCluster != nil {
		ini.LanOnlyCluster = *u.LanOnlyCluster
	}
	if u.OfflineCluster != nil {
		ini.OfflineCluster = *u.OfflineCluster
	}
	if u.WhitelistSlots != nil {
		ini.WhitelistSlots = *u.WhitelistSlots
	}
	if u.TickRate != nil {
		ini.TickRate = *u.TickRate
	}
	if u.ConsoleEnabled != nil {
		ini.ConsoleEnabled = *u.ConsoleEnabled
	}
	if u.MaxSnapshots != nil {
		ini.MaxSnapshots = *u.MaxSnapshots
	}
	if u.ShardEnabled != nil {
		ini.ShardEnabled = *u.ShardEnabled
	}
	if u.BindIp != nil {
		ini.BindIp = *u.BindIp
	}
	if u.MasterIp != nil {
		ini.MasterIp = *u.MasterIp
	}
	if u.MasterPort != nil {
		ini.MasterPort = *u.MasterPort
	}
	if u.ClusterKey != nil {
		ini.ClusterKey = *u.ClusterKey
	}
	if u.SteamGroupId != nil {
		ini.SteamGroupId = *u.SteamGroupId
	}
	if u.SteamGroupOnly != nil {
		ini.SteamGroupOnly = *u.SteamGroupOnly
	}
	if u.SteamGroupAdmins != nil {
		ini.SteamGroupAdmins = *u.SteamGroupAdmins
	}
}
