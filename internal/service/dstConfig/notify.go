package dstConfig

import (
	"log"
	"sync"
)

// ConfigChange carries the effective configuration before and after a save.
type ConfigChange struct {
	Old DstConfig
	New DstConfig
}

// SaveListener is invoked synchronously after a configuration change is
// persisted. Listeners must not call SaveDstConfig themselves.
type SaveListener func(ConfigChange)

// SaveNotifier is an optional capability implemented by persistent config
// stores so runtime services can react to configuration changes without
// extending the Config interface used by test stubs.
type SaveNotifier interface {
	OnSave(listener SaveListener) (unsubscribe func())
}

type saveListenerEntry struct {
	id uint64
	fn SaveListener
}

var _ SaveNotifier = (*OneDstConfig)(nil)

// OnSave registers a listener for persisted configuration changes and returns
// an idempotent unsubscribe function.
func (o *OneDstConfig) OnSave(listener SaveListener) func() {
	if o == nil || listener == nil {
		return func() {}
	}
	o.listenersMu.Lock()
	o.nextListenerID++
	id := o.nextListenerID
	o.listeners = append(o.listeners, saveListenerEntry{id: id, fn: listener})
	o.listenersMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			o.listenersMu.Lock()
			defer o.listenersMu.Unlock()
			for i, entry := range o.listeners {
				if entry.id == id {
					o.listeners = append(o.listeners[:i], o.listeners[i+1:]...)
					break
				}
			}
		})
	}
}

func (o *OneDstConfig) notifySave(change ConfigChange) {
	if o == nil {
		return
	}
	o.listenersMu.RLock()
	listeners := make([]SaveListener, len(o.listeners))
	for i, entry := range o.listeners {
		listeners[i] = entry.fn
	}
	o.listenersMu.RUnlock()

	for _, listener := range listeners {
		if listener == nil {
			continue
		}
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					log.Printf("DST 配置变更回调异常: %v", recovered)
				}
			}()
			listener(change)
		}()
	}
}
