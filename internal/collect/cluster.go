package collect

import "strings"

// SwitchCluster retargets log collection when the configured cluster or its
// storage path changes. Calling it with the current target is a no-op. The
// restart cancels existing watchers before new paths are discovered.
func (c *Collect) SwitchCluster(baseLogPath, clusterName string) {
	if c == nil {
		return
	}
	baseLogPath = strings.TrimSpace(baseLogPath)
	clusterName = strings.TrimSpace(clusterName)
	c.mu.Lock()
	currentBase := strings.TrimSpace(c.baseLogPath)
	currentCluster := strings.TrimSpace(c.clusterName)
	c.mu.Unlock()
	if currentBase == baseLogPath && currentCluster == clusterName {
		return
	}
	c.ReCollect(baseLogPath, clusterName)
}
