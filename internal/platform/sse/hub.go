package sse

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRingSize  = 500
	subscriberBuffer = 256
)

var ErrClosed = errors.New("sse hub closed")

type Event struct {
	ID      string          `json:"id"`
	Topic   string          `json:"topic"`
	Seq     uint64          `json:"seq"`
	Ts      time.Time       `json:"ts"`
	Payload json.RawMessage `json:"payload"`
}

type Subscription struct {
	C      <-chan Event
	Cursor string
	Reset  bool

	ch        chan Event
	id        uint64
	scope     string
	topics    map[string]struct{}
	pending   []Event
	replaying bool
	closed    bool
	done      chan struct{}
	hub       *Hub
}

func (s *Subscription) match(topic string) bool {
	if len(s.topics) == 0 {
		return true
	}
	_, ok := s.topics[topic]
	return ok
}

// Cancel removes the subscription and closes its channel. It is idempotent.
func (s *Subscription) Cancel() {
	if s == nil || s.hub == nil {
		return
	}
	s.hub.removeSub(s)
}

type scopeState struct {
	seq  uint64
	ring []Event
}

type Hub struct {
	mu       sync.Mutex
	ringSize int
	onDrop   func(scope, topic string)
	epoch    string
	scopes   map[string]*scopeState
	subs     map[uint64]*Subscription
	nextID   uint64
	dropped  uint64
	closed   bool
}

func newEpoch() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func NewHub(ringSize int, onDrop func(scope string, topic string)) *Hub {
	if ringSize <= 0 {
		ringSize = defaultRingSize
	}
	return &Hub{
		ringSize: ringSize,
		onDrop:   onDrop,
		epoch:    newEpoch(),
		scopes:   make(map[string]*scopeState),
		subs:     make(map[uint64]*Subscription),
	}
}

func (h *Hub) Epoch() string { return h.epoch }

// Watermark returns the latest published sequence number for a scope. It does
// not create a scope and returns 0 when the scope has never been published to.
func (h *Hub) Watermark(scope string) uint64 {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if st, ok := h.scopes[scope]; ok {
		return st.seq
	}
	return 0
}

// SubscriberCount returns the number of live subscriptions for a scope.
func (h *Hub) SubscriberCount(scope string) int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for _, sub := range h.subs {
		if sub.scope == scope && !sub.closed {
			count++
		}
	}
	return count
}

func (h *Hub) scopeLocked(scope string) *scopeState {
	st, ok := h.scopes[scope]
	if !ok {
		st = &scopeState{}
		h.scopes[scope] = st
	}
	return st
}

func encodePayload(payload any) json.RawMessage {
	switch v := payload.(type) {
	case json.RawMessage:
		return v
	case []byte:
		return json.RawMessage(v)
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}

type dropRecord struct {
	scope string
	topic string
}

// Publish appends an event to the scope's ring buffer and delivers it to live
// subscribers. Slow subscribers are disconnected rather than blocking.
func (h *Hub) Publish(scope, topic string, payload any) Event {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return Event{}
	}
	st := h.scopeLocked(scope)
	st.seq++
	seq := st.seq
	ev := Event{
		ID:      fmt.Sprintf("%s:%d", h.epoch, seq),
		Topic:   topic,
		Seq:     seq,
		Ts:      time.Now().UTC(),
		Payload: encodePayload(payload),
	}
	st.ring = append(st.ring, ev)
	if len(st.ring) > h.ringSize {
		trim := len(st.ring) - h.ringSize
		st.ring = append(st.ring[:0], st.ring[trim:]...)
	}

	var drops []dropRecord
	maxPending := h.ringSize*2 + 1024
	for _, sub := range h.subs {
		if sub.scope != scope || !sub.match(topic) {
			continue
		}
		if sub.replaying {
			sub.pending = append(sub.pending, ev)
			if len(sub.pending) > maxPending {
				h.disconnectLocked(sub)
				drops = append(drops, dropRecord{scope: scope, topic: topic})
			}
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			h.disconnectLocked(sub)
			drops = append(drops, dropRecord{scope: scope, topic: topic})
		}
	}
	if len(drops) > 0 {
		h.dropped += uint64(len(drops))
	}
	onDrop := h.onDrop
	h.mu.Unlock()

	if onDrop != nil {
		for _, d := range drops {
			onDrop(d.scope, d.topic)
		}
	}
	return ev
}

func (h *Hub) disconnectLocked(sub *Subscription) {
	if sub.closed {
		return
	}
	sub.closed = true
	delete(h.subs, sub.id)
	close(sub.done)
	close(sub.ch)
}

func (h *Hub) removeSub(sub *Subscription) {
	if h == nil || sub == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.disconnectLocked(sub)
}

// Subscribe attaches to a scope. An empty cursor resets to the current
// waterline; a cursor older than the ring, mismatched epoch, or in the future
// also resets. A valid cursor replays buffered matching events first.
func (h *Hub) Subscribe(scope string, topics []string, cursor string) (*Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	st := h.scopeLocked(scope)
	current := st.seq

	reset := false
	from := current
	if cursor == "" {
		reset = true
	} else {
		idx := strings.LastIndex(cursor, ":")
		if idx <= 0 || idx == len(cursor)-1 {
			reset = true
		} else {
			epoch := cursor[:idx]
			seqStr := cursor[idx+1:]
			seq, err := strconv.ParseUint(seqStr, 10, 64)
			switch {
			case err != nil, epoch != h.epoch, seq > current:
				reset = true
			case current-seq > uint64(len(st.ring)):
				reset = true
			default:
				from = seq
			}
		}
	}

	topicSet := make(map[string]struct{}, len(topics))
	for _, t := range topics {
		topicSet[t] = struct{}{}
	}

	h.nextID++
	sub := &Subscription{
		ch:     make(chan Event, subscriberBuffer),
		id:     h.nextID,
		scope:  scope,
		topics: topicSet,
		done:   make(chan struct{}),
		hub:    h,
		Reset:  reset,
		Cursor: fmt.Sprintf("%s:%d", h.epoch, current),
	}
	sub.C = sub.ch

	if !reset {
		for _, ev := range st.ring {
			if ev.Seq > from && sub.match(ev.Topic) {
				sub.pending = append(sub.pending, ev)
			}
		}
	}
	if len(sub.pending) > 0 {
		sub.replaying = true
		go sub.pump()
	}
	h.subs[sub.id] = sub
	return sub, nil
}

// pump drains the replay queue into the subscriber channel without blocking
// publishers (publishers append to pending while replay is active).
func (s *Subscription) pump() {
	h := s.hub
	for {
		h.mu.Lock()
		if s.closed {
			h.mu.Unlock()
			return
		}
		if len(s.pending) == 0 {
			s.replaying = false
			h.mu.Unlock()
			return
		}
		ev := s.pending[0]
		select {
		case s.ch <- ev:
			s.pending = s.pending[1:]
			if len(s.pending) == 0 {
				s.replaying = false
			}
			h.mu.Unlock()
		default:
			h.mu.Unlock()
			select {
			case <-s.done:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}
}

func (h *Hub) Dropped() uint64 {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dropped
}

// Close disconnects all subscriptions and closes their channels.
func (h *Hub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for _, sub := range h.subs {
		h.disconnectLocked(sub)
	}
}
