package jobs

import (
	"encoding/json"
	"time"

	"dst-admin-go/internal/model"
)

func formatTimePtr(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func resultValue(raw string) any {
	if raw == "" {
		return nil
	}
	if json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	return raw
}

// JobDTO builds the API/event representation of a job.
func JobDTO(j *model.OperationJob) map[string]any {
	if j == nil {
		return nil
	}
	cancelable := j.Status == StatusPending || j.Status == StatusRunning
	createdAt := ""
	if !j.CreatedAt.IsZero() {
		createdAt = j.CreatedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"id":             j.ID,
		"kind":           j.Kind,
		"clusterName":    j.ClusterName,
		"target":         j.Target,
		"targetId":       j.TargetID,
		"installationId": j.InstallationID,
		"operator":       j.Operator,
		"status":         j.Status,
		"progress":       j.Progress,
		"message":        j.Message,
		"error":          j.Error,
		"errorCode":      j.ErrorCode,
		"stage":          j.Stage,
		"detail":         j.Detail,
		"currentBytes":   j.CurrentBytes,
		"totalBytes":     j.TotalBytes,
		"cancelable":     cancelable,
		"result":         resultValue(j.Result),
		"startedAt":      formatTimePtr(j.StartedAt),
		"finishedAt":     formatTimePtr(j.FinishedAt),
		"createdAt":      createdAt,
	}
}
