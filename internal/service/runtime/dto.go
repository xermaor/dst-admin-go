package runtime

import "time"

// WorldRuntimeStatus describes the runtime state of a single shard/world.
type WorldRuntimeStatus struct {
	UUID       string     `json:"uuid"`
	Name       string     `json:"name"`
	IsMaster   bool       `json:"isMaster"`
	Running    bool       `json:"running"`
	Status     string     `json:"status"`
	PID        *int       `json:"pid,omitempty"`
	CPUPercent float64    `json:"cpuPercent"`
	RSSBytes   int64      `json:"rssBytes"`
	VSZBytes   int64      `json:"vszBytes"`
	Port       uint       `json:"port"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
}

// Installation describes a DST installation available on a runtime target.
type Installation struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Supported bool   `json:"supported"`
}

// RuntimeTarget describes a node that can run DST processes.
type RuntimeTarget struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Online        bool           `json:"online"`
	OS            string         `json:"os"`
	Arch          string         `json:"arch"`
	Installations []Installation `json:"installations"`
}

// RuntimeStatusDTO is the aggregate runtime status payload.
type RuntimeStatusDTO struct {
	ClusterName string               `json:"clusterName"`
	OS          string               `json:"os"`
	Arch        string               `json:"arch"`
	Worlds      []WorldRuntimeStatus `json:"worlds"`
	Targets     []RuntimeTarget      `json:"targets"`
}

// ConsoleResult is the outcome of a console command request.
type ConsoleResult struct {
	WorldUUID  string    `json:"worldUuid"`
	Command    string    `json:"command"`
	Success    bool      `json:"success"`
	Message    string    `json:"message"`
	RecordedAt time.Time `json:"recordedAt"`
}

// LogTailDTO is the recent-lines view of a world's server log.
type LogTailDTO struct {
	WorldUUID  string     `json:"worldUuid"`
	Path       string     `json:"path,omitempty"`
	Lines      []string   `json:"lines"`
	TotalBytes int64      `json:"totalBytes"`
	UpdatedAt  *time.Time `json:"updatedAt,omitempty"`
}
