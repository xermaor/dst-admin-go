package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"
)

const defaultMaxOutputBytes = 1 << 20 // 1 MiB per stream

// Output is the captured result of a finished process.
type Output struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner executes external commands and captures their output.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (Output, error)
}

type runner struct {
	maxOutputBytes int
}

// NewRunner returns a Runner that captures at most maxOutputBytes from each
// of stdout and stderr. A non-positive limit selects 1 MiB.
func NewRunner(maxOutputBytes int) Runner {
	if maxOutputBytes <= 0 {
		maxOutputBytes = defaultMaxOutputBytes
	}
	return &runner{maxOutputBytes: maxOutputBytes}
}

// limitedBuffer retains at most limit bytes. Writes beyond the limit are
// discarded while still reporting full consumption so that process output
// pipes keep draining and the child cannot deadlock.
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := l.limit - l.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
			l.truncated = true
		}
		l.buf.Write(p)
	} else if len(p) > 0 {
		l.truncated = true
	}
	return n, nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}

func (r *runner) Run(ctx context.Context, name string, args ...string) (Output, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	stdout := &limitedBuffer{limit: r.maxOutputBytes}
	stderr := &limitedBuffer{limit: r.maxOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// Prevent Wait from blocking forever if a killed process leaves children
	// holding the output pipes open.
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	out := Output{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return out, nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			out.ExitCode = exitErr.ExitCode()
		}
		return out, fmt.Errorf("process: run %q: %w", name, ctxErr)
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		out.ExitCode = exitErr.ExitCode()
		return out, fmt.Errorf("process: %q exited with code %d: %w", name, out.ExitCode, err)
	}
	return out, fmt.Errorf("process: start %q: %w", name, err)
}

var _ io.Writer = (*limitedBuffer)(nil)
