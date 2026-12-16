package playerstate

// InvalidateClusterCache drops cached live snapshots after a runtime cluster
// switch so the next request reads the newly configured cluster.
func (s *Service) InvalidateClusterCache() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cache = make(map[string]cacheEntry)
	s.mu.Unlock()
}
