package process

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Queue serializes tasks sharing a key, enforcing a minimum interval between
// the end of one task and the start of the next for that key. Tasks with
// different keys run concurrently.
type Queue struct {
	minInterval time.Duration

	mu    sync.Mutex
	state map[string]*keyState
}

type keyState struct {
	gate    chan struct{}
	lastEnd time.Time
}

// NewQueue creates a Queue that waits at least minInterval between the end
// of a task and the start of the next task with the same key. A non-positive
// interval disables the delay.
func NewQueue(minInterval time.Duration) *Queue {
	return &Queue{
		minInterval: minInterval,
		state:       make(map[string]*keyState),
	}
}

func (q *Queue) stateFor(key string) *keyState {
	q.mu.Lock()
	defer q.mu.Unlock()
	st, ok := q.state[key]
	if !ok {
		st = &keyState{gate: make(chan struct{}, 1)}
		st.gate <- struct{}{}
		q.state[key] = st
	}
	return st
}

// Run executes fn while holding the lock for key. The call waits for the
// previous task with the same key (and the minimum interval) before invoking
// fn, and respects ctx cancellation while waiting. A panic in fn is recovered
// and returned as an error. fn's result and error are returned as-is.
func (q *Queue) Run(ctx context.Context, key string, fn func() (Output, error)) (Output, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	st := q.stateFor(key)

	select {
	case <-ctx.Done():
		return Output{}, ctx.Err()
	case <-st.gate:
	}
	defer func() { st.gate <- struct{}{} }()

	if q.minInterval > 0 && !st.lastEnd.IsZero() {
		if wait := q.minInterval - time.Since(st.lastEnd); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return Output{}, ctx.Err()
			case <-timer.C:
			}
		}
	}

	out, err := runRecovered(fn)
	st.lastEnd = time.Now()
	return out, err
}

func runRecovered(fn func() (Output, error)) (out Output, err error) {
	defer func() {
		if r := recover(); r != nil {
			out = Output{}
			err = fmt.Errorf("process: queued task panicked: %v", r)
		}
	}()
	if fn == nil {
		return Output{}, fmt.Errorf("process: queued task is nil")
	}
	return fn()
}
