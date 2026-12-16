package locks

import (
	"sort"
	"sync"
	"time"
)

type lease struct {
	owner     string
	expiresAt time.Time
}

// LeaseManager tracks in-memory leases with per-lease TTLs.
type LeaseManager struct {
	mu     sync.Mutex
	leases map[string]lease
}

func NewLeaseManager() *LeaseManager {
	return &LeaseManager{leases: make(map[string]lease)}
}

// Acquire takes or refreshes the lease for key. It returns false when another
// owner holds an unexpired lease.
func (m *LeaseManager) Acquire(key, owner string, ttl time.Duration) bool {
	if ttl <= 0 {
		return false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[key]; ok && l.owner != owner && now.Before(l.expiresAt) {
		return false
	}
	m.leases[key] = lease{owner: owner, expiresAt: now.Add(ttl)}
	return true
}

// Renew extends an unexpired lease held by owner.
func (m *LeaseManager) Renew(key, owner string, ttl time.Duration) bool {
	if ttl <= 0 {
		return false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[key]
	if !ok || l.owner != owner || !now.Before(l.expiresAt) {
		return false
	}
	l.expiresAt = now.Add(ttl)
	m.leases[key] = l
	return true
}

// Release drops the lease if held by owner.
func (m *LeaseManager) Release(key, owner string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.leases[key]; ok && l.owner == owner {
		delete(m.leases, key)
	}
}

// Active returns the sorted keys of all unexpired leases, pruning expired ones.
func (m *LeaseManager) Active() []string {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]string, 0, len(m.leases))
	for key, l := range m.leases {
		if !now.Before(l.expiresAt) {
			delete(m.leases, key)
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Held reports the current owner of an unexpired lease.
func (m *LeaseManager) Held(key string) (string, bool) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[key]
	if !ok || !now.Before(l.expiresAt) {
		return "", false
	}
	return l.owner, true
}
