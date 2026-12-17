package playerstate

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
)

const (
	snapshotSchemaVersion = 1
	snapshotRequestSlot   = "__REQUEST_ID__"
	snapshotMarkerPrefix  = "@@DSTADMIN@@"
	snapshotMarkerSuffix  = "@@END@@"
)

//go:embed scripts/snapshot.lua
var snapshotScript string

func buildSnapshotCommand(requestID string) string {
	script := strings.ReplaceAll(snapshotScript, "\r\n", "\n")
	script = strings.ReplaceAll(script, "\n", " ")
	script = strings.ReplaceAll(script, snapshotRequestSlot, requestID)
	return strings.TrimSpace(script)
}

type snapshotPayload struct {
	SchemaVersion int              `json:"schemaVersion"`
	Error         string           `json:"error"`
	World         WorldInfo        `json:"world"`
	Players       []PlayerSnapshot `json:"players"`
}

var errSnapshotParse = errors.New("snapshot payload parse failed")

// parseSnapshotPayload decodes the JSON emitted between the snapshot markers.
func parseSnapshotPayload(data []byte) (snapshotPayload, error) {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return payload, errSnapshotParse
	}
	if payload.Error != "" {
		return payload, errSnapshotParse
	}
	if payload.SchemaVersion != snapshotSchemaVersion {
		return payload, errSnapshotParse
	}
	if payload.Players == nil {
		payload.Players = []PlayerSnapshot{}
	}
	return payload, nil
}
