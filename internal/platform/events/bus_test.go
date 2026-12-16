package events

import "testing"

func TestBusRoutingTopicsAndAll(t *testing.T) {
	b := NewBus(Options{})
	defer b.Close()

	all := b.Subscribe()
	a := b.Subscribe("a")
	ab := b.Subscribe("a", "b")

	b.Publish("a", 1)
	b.Publish("b", 2)
	b.Publish("c", 3)

	if got := len(all.C); got != 3 {
		t.Fatalf("all received %d, want 3", got)
	}
	if ev := <-a.C; ev.Topic != "a" || ev.Payload != 1 {
		t.Fatalf("a got %+v", ev)
	}
	if len(a.C) != 0 {
		t.Fatal("a received unrelated event")
	}
	for _, want := range []int{1, 2} {
		ev := <-ab.C
		if ev.Payload != want {
			t.Fatalf("ab got %v, want %d", ev.Payload, want)
		}
	}
}

func TestBusDropWhenFull(t *testing.T) {
	var droppedTopic string
	droppedCount := 0
	b := NewBus(Options{BufferSize: 1, OnDrop: func(topic string) {
		droppedTopic = topic
		droppedCount++
	}})
	defer b.Close()

	s := b.Subscribe("x")
	b.Publish("x", 1)
	b.Publish("x", 2) // dropped

	if droppedCount != 1 || droppedTopic != "x" {
		t.Fatalf("drop callback count=%d topic=%q", droppedCount, droppedTopic)
	}
	if ev := <-s.C; ev.Payload != 1 {
		t.Fatalf("got %v, want 1", ev.Payload)
	}
}

func TestBusCloseEndsChannelsAndCancelIdempotent(t *testing.T) {
	b := NewBus(Options{})
	s := b.Subscribe("t")
	s.Cancel()
	s.Cancel()
	if _, ok := <-s.C; ok {
		t.Fatal("canceled subscription channel still open")
	}

	s2 := b.Subscribe("t")
	b.Close()
	b.Close()
	if _, ok := <-s2.C; ok {
		t.Fatal("close did not end channel")
	}
	s2.Cancel()
	// Publish after close must not panic.
	b.Publish("t", 1)
}
