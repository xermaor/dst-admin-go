package process

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRunnerHelperProcess is invoked as a subprocess by the runner tests. It
// does nothing during normal test runs.
func TestRunnerHelperProcess(t *testing.T) {
	mode := os.Getenv("PLATFORM_PROCESS_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "big":
		_, _ = os.Stdout.WriteString(strings.Repeat("A", 4096))
		_, _ = os.Stderr.WriteString(strings.Repeat("B", 4096))
	case "sleep":
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func helperCommand() (string, []string) {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return exe, []string{"-test.run=^TestRunnerHelperProcess$"}
}

func TestRunnerEcho(t *testing.T) {
	r := NewRunner(0)
	var name string
	var args []string
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/c", "echo", "hi"}
	} else {
		name, args = "sh", []string{"-c", "echo hi"}
	}
	out, err := r.Run(context.Background(), name, args...)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", out.ExitCode)
	}
	if strings.TrimSpace(out.Stdout) != "hi" {
		t.Fatalf("Stdout = %q, want hi", out.Stdout)
	}
}

func TestRunnerNonZeroExit(t *testing.T) {
	r := NewRunner(0)
	var name string
	var args []string
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/c", "exit", "3"}
	} else {
		name, args = "sh", []string{"-c", "exit 3"}
	}
	out, err := r.Run(context.Background(), name, args...)
	if err == nil {
		t.Fatal("expected error for non-zero exit")
	}
	if out.ExitCode != 3 {
		t.Fatalf("ExitCode = %d, want 3", out.ExitCode)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected wrapped *exec.ExitError, got %T: %v", err, err)
	}
}

func TestRunnerCommandNotFound(t *testing.T) {
	r := NewRunner(0)
	if _, err := r.Run(context.Background(), "definitely-not-a-real-command-xyz"); err == nil {
		t.Fatal("expected command not found error")
	}
}

func TestRunnerTruncatesOutput(t *testing.T) {
	r := NewRunner(16)
	name, args := helperCommand()
	t.Setenv("PLATFORM_PROCESS_HELPER", "big")
	out, err := r.Run(context.Background(), name, args...)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Stdout) != 16 || strings.Trim(out.Stdout, "A") != "" {
		t.Fatalf("Stdout = %q (len %d), want 16 A's", out.Stdout, len(out.Stdout))
	}
	if len(out.Stderr) != 16 || strings.Trim(out.Stderr, "B") != "" {
		t.Fatalf("Stderr = %q (len %d), want 16 B's", out.Stderr, len(out.Stderr))
	}
}

func TestRunnerTimeout(t *testing.T) {
	r := NewRunner(0)
	name, args := helperCommand()
	t.Setenv("PLATFORM_PROCESS_HELPER", "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := r.Run(ctx, name, args...)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("run took too long to time out: %v", elapsed)
	}
}

func TestQueueSerializesSameKey(t *testing.T) {
	q := NewQueue(0)
	entered1 := make(chan struct{})
	release1 := make(chan struct{})
	entered2 := make(chan struct{})

	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := q.Run(context.Background(), "k", func() (Output, error) {
			record("enter1")
			close(entered1)
			<-release1
			record("exit1")
			return Output{}, nil
		})
		if err != nil {
			t.Errorf("first task: %v", err)
		}
	}()
	<-entered1

	go func() {
		defer wg.Done()
		_, err := q.Run(context.Background(), "k", func() (Output, error) {
			record("enter2")
			close(entered2)
			record("exit2")
			return Output{}, nil
		})
		if err != nil {
			t.Errorf("second task: %v", err)
		}
	}()

	select {
	case <-entered2:
		t.Fatal("second task entered while first still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release1)
	select {
	case <-entered2:
	case <-time.After(2 * time.Second):
		t.Fatal("second task did not run after first released")
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	want := []string{"enter1", "exit1", "enter2", "exit2"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestQueueMinInterval(t *testing.T) {
	const interval = 80 * time.Millisecond
	q := NewQueue(interval)
	ctx := context.Background()

	var firstEnd time.Time
	if _, err := q.Run(ctx, "k", func() (Output, error) {
		firstEnd = time.Now()
		return Output{}, nil
	}); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	var secondStart time.Time
	if _, err := q.Run(ctx, "k", func() (Output, error) {
		secondStart = time.Now()
		return Output{}, nil
	}); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	if elapsed := secondStart.Sub(firstEnd); elapsed < interval {
		t.Fatalf("gap between tasks = %v, want >= %v", elapsed, interval)
	}
}

func TestQueueDifferentKeysConcurrent(t *testing.T) {
	q := NewQueue(0)
	aEntered := make(chan struct{})
	releaseA := make(chan struct{})
	aDone := make(chan struct{})

	go func() {
		defer close(aDone)
		_, _ = q.Run(context.Background(), "a", func() (Output, error) {
			close(aEntered)
			<-releaseA
			return Output{}, nil
		})
	}()
	<-aEntered

	bDone := make(chan error, 1)
	go func() {
		_, err := q.Run(context.Background(), "b", func() (Output, error) {
			return Output{}, nil
		})
		bDone <- err
	}()

	select {
	case err := <-bDone:
		close(releaseA)
		<-aDone
		if err != nil {
			t.Fatalf("key b task: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(releaseA)
		<-aDone
		t.Fatal("task with different key did not run concurrently")
	}
}

func TestQueueRespectsContextWhileWaitingForKey(t *testing.T) {
	q := NewQueue(0)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)
		_, _ = q.Run(context.Background(), "k", func() (Output, error) {
			close(entered)
			<-release
			return Output{}, nil
		})
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := q.Run(ctx, "k", func() (Output, error) {
		t.Error("task must not run after context cancellation")
		return Output{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancellation took too long: %v", elapsed)
	}

	close(release)
	<-done
}

func TestQueueRespectsContextDuringMinInterval(t *testing.T) {
	q := NewQueue(500 * time.Millisecond)
	ctx := context.Background()
	if _, err := q.Run(ctx, "k", func() (Output, error) {
		return Output{}, nil
	}); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	called := false
	_, err := q.Run(waitCtx, "k", func() (Output, error) {
		called = true
		return Output{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	if called {
		t.Fatal("task ran despite context cancellation during min interval")
	}
}

func TestQueueRecoversPanic(t *testing.T) {
	q := NewQueue(0)
	ctx := context.Background()

	_, err := q.Run(ctx, "k", func() (Output, error) {
		panic("boom")
	})
	if err == nil {
		t.Fatal("expected error from panicking task")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error = %v, want mention of panic value", err)
	}

	out, err := q.Run(ctx, "k", func() (Output, error) {
		return Output{Stdout: "ok"}, nil
	})
	if err != nil {
		t.Fatalf("queue unusable after panic: %v", err)
	}
	if out.Stdout != "ok" {
		t.Fatalf("Stdout = %q, want ok", out.Stdout)
	}
}
