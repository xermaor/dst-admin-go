package operation

import (
	"errors"
	"sync"
)

// ErrLeaseBusy is returned when another operation currently owns the lease.
var ErrLeaseBusy = errors.New("相同目标的操作正在进行中，请稍后重试")

// LeaseManager provides in-process mutual exclusion for operations targeting the
// same resource (a cluster, world or mod). Leases are intentionally not
// persisted: they protect a single panel process and are released on restart.
type LeaseManager struct {
	mu   sync.Mutex
	held map[string]string
}

func NewLeaseManager() *LeaseManager {
	return &LeaseManager{held: make(map[string]string)}
}

// Acquire tries to take the lease for key. Returns false when already held.
func (m *LeaseManager) Acquire(key, owner string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.held[key]; ok {
		return false
	}
	m.held[key] = owner
	return true
}

// Release releases key only if owner still holds it.
func (m *LeaseManager) Release(key, owner string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if current, ok := m.held[key]; ok && current == owner {
		delete(m.held, key)
	}
}

// Holder returns the current owner of key, if any.
func (m *LeaseManager) Holder(key string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner, ok := m.held[key]
	return owner, ok
}

// Active returns a copy of currently held leases (key -> owner).
func (m *LeaseManager) Active() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	copyMap := make(map[string]string, len(m.held))
	for k, v := range m.held {
		copyMap[k] = v
	}
	return copyMap
}

// WithLease executes fn while holding key. The lease is always released.
func (m *LeaseManager) WithLease(key, owner string, fn func() error) error {
	if !m.Acquire(key, owner) {
		return ErrLeaseBusy
	}
	defer m.Release(key, owner)
	return fn()
}
