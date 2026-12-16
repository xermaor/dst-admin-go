package sse

import (
	"encoding/json"
	"testing"
	"time"
)

func recv(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("channel closed unexpectedly")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}

func TestHubPublishSubscribeAndFilter(t *testing.T) {
	h := NewHub(0, nil)
	defer h.Close()

	all, err := h.Subscribe("s1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer all.Cancel()
	if !all.Reset {
		t.Fatal("empty cursor must reset")
	}

	a, _ := h.Subscribe("s1", []string{"a"}, "")
	defer a.Cancel()

	ev := h.Publish("s1", "a", map[string]int{"x": 1})
	if ev.Seq != 1 || ev.ID == "" || ev.Payload == nil {
		t.Fatalf("event = %+v", ev)
	}
	h.Publish("s1", "b", json.RawMessage(`{"raw":true}`))

	e1 := recv(t, all.C)
	e2 := recv(t, all.C)
	if e1.Topic != "a" || e1.Seq != 1 || string(e1.Payload) != `{"x":1}` {
		t.Fatalf("e1 = %+v", e1)
	}
	if e2.Topic != "b" || e2.Seq != 2 || string(e2.Payload) != `{"raw":true}` {
		t.Fatalf("e2 = %+v", e2)
	}
	if got := recv(t, a.C); got.Topic != "a" || got.Seq != 1 {
		t.Fatalf("filtered got %+v", got)
	}
	select {
	case ev := <-a.C:
		t.Fatalf("unexpected extra event %+v", ev)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestHubReplayOrderingAndCursor(t *testing.T) {
	h := NewHub(10, nil)
	defer h.Close()

	h.Publish("s", "a", 1)
	h.Publish("s", "b", 2)
	h.Publish("s", "a", 3)
	h.Publish("s", "a", 4)

	// Cursor at seq 1: replay seq 2,3,4 filtered to topic a => 3,4 (2 is b).
	cursor := h.Epoch() + ":1"
	sub, err := h.Subscribe("s", []string{"a"}, cursor)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	if sub.Reset {
		t.Fatal("valid cursor reset unexpectedly")
	}
	if sub.Cursor != h.Epoch()+":4" {
		t.Fatalf("cursor = %q", sub.Cursor)
	}
	if ev := recv(t, sub.C); ev.Seq != 3 {
		t.Fatalf("first replay seq = %d, want 3", ev.Seq)
	}
	if ev := recv(t, sub.C); ev.Seq != 4 {
		t.Fatalf("second replay seq = %d, want 4", ev.Seq)
	}

	// Live events continue after replay.
	h.Publish("s", "a", 5)
	if ev := recv(t, sub.C); ev.Seq != 5 {
		t.Fatalf("live seq = %d, want 5", ev.Seq)
	}
}

func TestHubCursorResetCases(t *testing.T) {
	h := NewHub(3, nil)
	defer h.Close()
	for i := range 5 {
		h.Publish("s", "a", i)
	}

	cases := []struct {
		name   string
		cursor string
		reset  bool
	}{
		{"empty", "", true},
		{"wrong epoch", "deadbeefdeadbeef:2", true},
		{"malformed", "bad", true},
		{"ahead", h.Epoch() + ":6", true},
		{"stale", h.Epoch() + ":1", true},
		{"oldest ok", h.Epoch() + ":2", false},
		{"current", h.Epoch() + ":5", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := h.Subscribe("s", nil, tc.cursor)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Cancel()
			if sub.Reset != tc.reset {
				t.Fatalf("Reset = %v, want %v", sub.Reset, tc.reset)
			}
		})
	}

	// Reset starts at waterline: no historical replay.
	sub, _ := h.Subscribe("s", nil, "")
	defer sub.Cancel()
	if sub.Cursor != h.Epoch()+":5" {
		t.Fatalf("reset cursor = %q", sub.Cursor)
	}
	select {
	case ev := <-sub.C:
		t.Fatalf("reset delivered historical %+v", ev)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestHubSeqIndependentPerScope(t *testing.T) {
	h := NewHub(0, nil)
	defer h.Close()
	h.Publish("s1", "a", 1)
	h.Publish("s1", "a", 2)
	e := h.Publish("s2", "a", 1)
	if e.Seq != 1 {
		t.Fatalf("s2 seq = %d, want 1", e.Seq)
	}
	s1, _ := h.Subscribe("s1", nil, h.Epoch()+":0")
	defer s1.Cancel()
	if ev := recv(t, s1.C); ev.Seq != 1 {
		t.Fatalf("replay seq = %d", ev.Seq)
	}
}

func TestHubSlowConsumerDisconnects(t *testing.T) {
	var drops int
	var dropScope, dropTopic string
	h := NewHub(500, func(scope, topic string) {
		drops++
		dropScope, dropTopic = scope, topic
	})
	defer h.Close()

	slow, err := h.Subscribe("s", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	// Fill subscriber buffer without reading.
	for i := range subscriberBuffer {
		h.Publish("s", "t", i)
	}
	if drops != 0 {
		t.Fatalf("dropped too early: %d", drops)
	}
	h.Publish("s", "t", subscriberBuffer)
	if drops != 1 || dropScope != "s" || dropTopic != "t" {
		t.Fatalf("drops=%d scope=%q topic=%q", drops, dropScope, dropTopic)
	}
	if h.Dropped() != 1 {
		t.Fatalf("Dropped() = %d", h.Dropped())
	}
	// Draining the closed channel yields all buffered events then closes.
	received := 0
	for range slow.C {
		received++
	}
	if received != subscriberBuffer {
		t.Fatalf("received %d, want %d", received, subscriberBuffer)
	}
	slow.Cancel() // safe after disconnect
}

func TestHubWatermarkAndSubscriberCount(t *testing.T) {
	h := NewHub(10, nil)
	defer h.Close()

	if got := h.Watermark("s1"); got != 0 {
		t.Fatalf("initial watermark = %d, want 0", got)
	}
	if got := h.SubscriberCount("s1"); got != 0 {
		t.Fatalf("initial subscribers = %d, want 0", got)
	}
	ev := h.Publish("s1", "a", 1)
	if ev.ID != h.Epoch()+":1" {
		t.Fatalf("event id = %q, want %q", ev.ID, h.Epoch()+":1")
	}
	if got := h.Watermark("s1"); got != 1 {
		t.Fatalf("watermark = %d, want 1", got)
	}
	if got := h.Watermark("other"); got != 0 {
		t.Fatalf("other watermark = %d, want 0", got)
	}

	sub1, _ := h.Subscribe("s1", nil, "")
	sub2, _ := h.Subscribe("s1", []string{"a"}, "")
	other, _ := h.Subscribe("s2", nil, "")
	defer sub1.Cancel()
	defer sub2.Cancel()
	defer other.Cancel()
	if got := h.SubscriberCount("s1"); got != 2 {
		t.Fatalf("s1 subscribers = %d, want 2", got)
	}
	if got := h.SubscriberCount("s2"); got != 1 {
		t.Fatalf("s2 subscribers = %d, want 1", got)
	}
	sub1.Cancel()
	if got := h.SubscriberCount("s1"); got != 1 {
		t.Fatalf("s1 subscribers after cancel = %d, want 1", got)
	}
}

func TestHubClose(t *testing.T) {
	h := NewHub(0, nil)
	sub, _ := h.Subscribe("s", nil, "")
	h.Close()
	h.Close()
	if _, ok := <-sub.C; ok {
		t.Fatal("channel still open after Close")
	}
	sub.Cancel()
	if _, err := h.Subscribe("s", nil, ""); err == nil {
		t.Fatal("subscribe after close succeeded")
	}
}
