package update

import (
	"errors"
	"testing"
)

type stubUpdate struct {
	err   error
	calls int
}

func (s *stubUpdate) Update(string) error {
	s.calls++
	return s.err
}

func TestWithAfterUpdateRunsHookOnSuccess(t *testing.T) {
	next := &stubUpdate{}
	hookCalls := 0
	updater := WithAfterUpdate(next, func(cluster string) error {
		hookCalls++
		if cluster != "Master" {
			t.Fatalf("hook cluster = %q", cluster)
		}
		return nil
	})
	if err := updater.Update("Master"); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if next.calls != 1 || hookCalls != 1 {
		t.Fatalf("calls next=%d hook=%d", next.calls, hookCalls)
	}
}

func TestWithAfterUpdateSkipsHookWhenUpdateFails(t *testing.T) {
	next := &stubUpdate{err: errors.New("steamcmd failed")}
	hookCalls := 0
	updater := WithAfterUpdate(next, func(string) error {
		hookCalls++
		return nil
	})
	if err := updater.Update("Master"); err == nil {
		t.Fatal("expected update error")
	}
	if hookCalls != 0 {
		t.Fatalf("hook ran despite update failure: %d", hookCalls)
	}
}

func TestWithAfterUpdateKeepsUpdateSuccessWhenHookFails(t *testing.T) {
	next := &stubUpdate{}
	updater := WithAfterUpdate(next, func(string) error {
		return errors.New("pack generation failed")
	})
	if err := updater.Update("Master"); err != nil {
		t.Fatalf("hook failure must not fail game update: %v", err)
	}
}
