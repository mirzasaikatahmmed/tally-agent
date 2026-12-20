// Package supervisor keeps the agent alive. The background task runs a supervisor, which starts the agent's worker and starts it again
// when it exits to restart or update. It does not depend on Windows Task Scheduler to bring the agent back, which is slow and unreliable.
package supervisor

import (
	"context"
	"time"
)

// Exit codes of the worker that the supervisor understands.
const (
	// Stopped means the worker was asked to stop: the supervisor ends too.
	Stopped = 0
	// Restart means the worker updated itself or was restarted from the window: start it again at once.
	Restart = 3
	// AlreadyRunning means another agent already runs on this computer: the supervisor ends.
	AlreadyRunning = 5
)

// Options tune the supervisor; tests make the waits short.
type Options struct {
	// CrashWait is how long to wait before starting a worker that crashed.
	CrashWait time.Duration
	Log       func(format string, args ...any)
	Sleep     func(ctx context.Context, d time.Duration)
}

// Run starts the worker with start and keeps starting it until it exits with Stopped or AlreadyRunning, or ctx ends.
// start runs one worker to its end and returns its exit code. It returns the exit code the program itself should use.
func Run(ctx context.Context, start func(ctx context.Context) (int, error), opts Options) int {
	if opts.Sleep == nil {
		opts.Sleep = sleep
	}
	for ctx.Err() == nil {
		code, err := start(ctx)
		switch {
		case ctx.Err() != nil:
			return Stopped
		case err != nil:
			opts.Log("Could not start the agent: %v. Trying again in %s.", err, opts.CrashWait)
			opts.Sleep(ctx, opts.CrashWait)
		case code == Restart:
			opts.Log("Restarting the agent.")
		case code == Stopped || code == AlreadyRunning:
			return code
		default:
			opts.Log("The agent stopped unexpectedly (exit code %d). Starting it again in %s.", code, opts.CrashWait)
			opts.Sleep(ctx, opts.CrashWait)
		}
	}
	return Stopped
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
