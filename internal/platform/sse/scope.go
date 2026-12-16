package sse

// CloseScope disconnects every live subscription for scope and clears its
// buffered history/watermark so a later subscription starts from a fresh
// baseline. It is used when runtime state switches to a different scope.
func (h *Hub) CloseScope(scope string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sub := range h.subs {
		if sub.scope == scope {
			h.disconnectLocked(sub)
		}
	}
	delete(h.scopes, scope)
}
