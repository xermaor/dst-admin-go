// Package worker runs asynchronous jobs submitted to the persistent job queue.
// The composition root owns Start/Stop; services submit work without spawning
// untracked goroutines.
package worker

import (
	"context"
	stderrors "errors"
	"sync"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/jobs"
)

// Task is the work executed for a job. Returning a result stores it as the job
// result; returning an error fails the job.
type Task func(ctx context.Context) (any, error)

// Runner executes submitted jobs with bounded concurrency and cancellation.
type Runner struct {
	jobs *jobs.Service
	sem  chan struct{}

	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	active  map[uint]context.CancelFunc
	wg      sync.WaitGroup
	started bool
	stopped bool
}

// NewRunner creates a runner executing at most maxConcurrent jobs at once.
func NewRunner(jobSvc *jobs.Service, maxConcurrent int) *Runner {
	if maxConcurrent <= 0 {
		maxConcurrent = 4
	}
	return &Runner{
		jobs:   jobSvc,
		sem:    make(chan struct{}, maxConcurrent),
		active: make(map[uint]context.CancelFunc),
	}
}

// Start prepares the runner. Submit requires Start to have been called.
func (r *Runner) Start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.started {
		return
	}
	r.ctx, r.cancel = context.WithCancel(ctx)
	r.started = true
}

// Submit schedules jobID for asynchronous execution. It returns an error when
// the runner is not started or already stopped; the caller should then fail or
// leave the job pending for reconciliation.
func (r *Runner) Submit(jobID uint, task Task) error {
	return r.SubmitWithCleanup(jobID, task, nil)
}

// SubmitWithCleanup is like Submit but owns cleanup until the job is fully
// finished. cleanup runs exactly once when submission fails, when a queued job
// is cancelled before its task starts, or after the task exits. Tasks must not
// run cleanup themselves.
func (r *Runner) SubmitWithCleanup(jobID uint, task Task, cleanup func()) error {
	var cleanupOnce sync.Once
	runCleanup := func() {
		if cleanup != nil {
			cleanupOnce.Do(cleanup)
		}
	}
	r.mu.Lock()
	if !r.started {
		r.mu.Unlock()
		runCleanup()
		return stderrors.New("worker runner not started")
	}
	if r.stopped {
		r.mu.Unlock()
		runCleanup()
		return stderrors.New("worker runner stopped")
	}
	if _, exists := r.active[jobID]; exists {
		r.mu.Unlock()
		runCleanup()
		return stderrors.New("job already active")
	}
	base := r.ctx
	jobCtx, jobCancel := context.WithCancel(base)
	r.active[jobID] = jobCancel
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		// Retain the ID until the terminal write finishes to reject duplicate
		// submissions, but stop advertising an active task before publishing it.
		finish := func() {
			runCleanup()
			r.mu.Lock()
			r.active[jobID] = nil
			r.mu.Unlock()
		}
		defer func() {
			if recover() != nil {
				finish()
				_ = r.jobs.Fail(context.Background(), jobID, apperrors.ERR_INTERNAL, "任务执行异常", nil)
			}
			jobCancel()
			r.mu.Lock()
			delete(r.active, jobID)
			r.mu.Unlock()
		}()

		select {
		case r.sem <- struct{}{}:
		case <-jobCtx.Done():
			finish()
			_ = r.jobs.AcknowledgeCancel(context.Background(), jobID)
			return
		}
		defer func() { <-r.sem }()

		if jobCtx.Err() != nil {
			finish()
			_ = r.jobs.AcknowledgeCancel(context.Background(), jobID)
			return
		}
		if err := r.jobs.Start(jobCtx, jobID); err != nil {
			finish()
			_ = r.jobs.AcknowledgeCancel(context.Background(), jobID)
			return
		}
		result, err := task(jobCtx)
		finish()
		if err != nil {
			if jobCtx.Err() != nil || stderrors.Is(err, context.Canceled) {
				_ = r.jobs.AcknowledgeCancel(context.Background(), jobID)
			} else if appErr, ok := apperrors.As(err); ok {
				_ = r.jobs.Fail(context.Background(), jobID, appErr.ErrorCode, appErr.Message, nil)
			} else {
				_ = r.jobs.Fail(context.Background(), jobID, apperrors.ERR_INTERNAL, err.Error(), nil)
			}
			return
		}
		_ = r.jobs.Succeed(context.Background(), jobID, result)
	}()
	return nil
}

// Tracks reports whether jobID has an active worker goroutine, including a
// queued job waiting for a concurrency slot.
func (r *Runner) Tracks(jobID uint) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[jobID] != nil
}

// Cancel requests cancellation of an active job context. The job row must
// already be transitioned to cancelling by the jobs service; the worker
// acknowledges the cancellation when it exits.
func (r *Runner) Cancel(jobID uint) bool {
	r.mu.Lock()
	cancel := r.active[jobID]
	r.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// Stop cancels all running jobs and waits for them to finish.
func (r *Runner) Stop() {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	if r.cancel != nil {
		r.cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

// Active reports how many jobs are currently tracked by the runner.
func (r *Runner) Active() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, cancel := range r.active {
		if cancel != nil {
			count++
		}
	}
	return count
}
