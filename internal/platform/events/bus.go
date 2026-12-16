package events

import "sync"

const defaultBufferSize = 64

type Event struct {
	Topic   string
	Payload any
}

type Options struct {
	BufferSize int
	OnDrop     func(topic string)
}

type Subscription struct {
	C      chan Event
	id     uint64
	topics map[string]struct{} // empty means all
	bus    *Bus
}

func (s *Subscription) matches(topic string) bool {
	if len(s.topics) == 0 {
		return true
	}
	_, ok := s.topics[topic]
	return ok
}

// Cancel removes the subscription and closes its channel. It is idempotent.
func (s *Subscription) Cancel() {
	if s == nil || s.bus == nil {
		return
	}
	s.bus.Unsubscribe(s)
}

type Bus struct {
	mu      sync.Mutex
	bufSize int
	onDrop  func(topic string)
	nextID  uint64
	closed  bool
	subs    map[uint64]*Subscription
}

func NewBus(opts Options) *Bus {
	if opts.BufferSize <= 0 {
		opts.BufferSize = defaultBufferSize
	}
	return &Bus{
		bufSize: opts.BufferSize,
		onDrop:  opts.OnDrop,
		subs:    make(map[uint64]*Subscription),
	}
}

// Subscribe registers a subscription for topics. With no topics it receives all events.
func (b *Bus) Subscribe(topics ...string) *Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	s := &Subscription{
		C:      make(chan Event, b.bufSize),
		id:     b.nextID,
		topics: make(map[string]struct{}, len(topics)),
		bus:    b,
	}
	for _, t := range topics {
		s.topics[t] = struct{}{}
	}
	if !b.closed {
		b.subs[s.id] = s
	} else {
		close(s.C)
	}
	return s
}

// Unsubscribe removes s and closes its channel. Safe to call repeatedly.
func (b *Bus) Unsubscribe(s *Subscription) {
	if b == nil || s == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	cur, ok := b.subs[s.id]
	if !ok || cur != s {
		return
	}
	delete(b.subs, s.id)
	close(s.C)
}

// Publish delivers an event to matching subscribers without blocking. When a
// subscriber's buffer is full the event is dropped for that subscriber and
// OnDrop is invoked.
func (b *Bus) Publish(topic string, payload any) {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	var dropped bool
	for _, s := range b.subs {
		if !s.matches(topic) {
			continue
		}
		select {
		case s.C <- Event{Topic: topic, Payload: payload}:
		default:
			dropped = true
		}
	}
	onDrop := b.onDrop
	b.mu.Unlock()
	if dropped && onDrop != nil {
		onDrop(topic)
	}
}

// Close closes all subscriber channels and stops future delivery.
func (b *Bus) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, s := range b.subs {
		delete(b.subs, id)
		close(s.C)
	}
}
