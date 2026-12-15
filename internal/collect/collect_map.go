package collect

import (
	"sync"

	"gorm.io/gorm"
)

// CollectMap manages collectors keyed by cluster name. It is provided as a
// helper for multi-cluster deployments and holds no package-level state.
type CollectMap struct {
	db      *gorm.DB
	cache   sync.Map
	mu      sync.Mutex
	rootCtx map[string]func()
}

func NewCollectMap(db *gorm.DB) *CollectMap {
	return &CollectMap{db: db, rootCtx: make(map[string]func())}
}

func (cm *CollectMap) AddNewCollect(clusterName, baseLogPath string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if _, ok := cm.cache.Load(clusterName); ok {
		return
	}
	collect := NewCollect(cm.db, baseLogPath, clusterName)
	collect.Start(nil)
	cm.cache.Store(clusterName, collect)
}

func (cm *CollectMap) RemoveCollect(clusterName string) {
	value, loaded := cm.cache.LoadAndDelete(clusterName)
	if loaded {
		value.(*Collect).Stop()
	}
}
