package supervisor

import (
	"context"
	"errors"
	"testing"
	"time"
)

func run(t *testing.T, codes []int, errs ...error) (exit int, starts int, waits int) {
	t.Helper()
	opts := Options{CrashWait: time.Second, Log: func(string, ...any) {}, Sleep: func(context.Context, time.Duration) { waits++ }}
	exit = Run(t.Context(), func(context.Context) (int, error) {
		defer func() { starts++ }()
		if starts < len(errs) && errs[starts] != nil {
			return 0, errs[starts]
		}
		return codes[starts], nil
	}, opts)
	return exit, starts, waits
}

func TestRestartCodeStartsTheWorkerAgainAtOnce(t *testing.T) {
	exit, starts, waits := run(t, []int{Restart, Restart, Stopped})
	if exit != Stopped || starts != 3 || waits != 0 {
		t.Fatalf("exit=%d starts=%d waits=%d", exit, starts, waits)
	}
}

func TestStopAndAlreadyRunningEndTheSupervisor(t *testing.T) {
	if exit, starts, _ := run(t, []int{AlreadyRunning}); exit != AlreadyRunning || starts != 1 {
		t.Fatalf("exit=%d starts=%d", exit, starts)
	}
	if exit, starts, _ := run(t, []int{Stopped}); exit != Stopped || starts != 1 {
		t.Fatalf("exit=%d starts=%d", exit, starts)
	}
}

func TestCrashesAreRetriedAfterAWait(t *testing.T) {
	exit, starts, waits := run(t, []int{1, 2, Stopped})
	if exit != Stopped || starts != 3 || waits != 2 {
		t.Fatalf("exit=%d starts=%d waits=%d", exit, starts, waits)
	}
}

func TestAWorkerThatCannotStartIsRetried(t *testing.T) {
	exit, starts, waits := run(t, []int{0, 0}, errors.New("file busy"))
	if exit != Stopped || starts != 2 || waits != 1 {
		t.Fatalf("exit=%d starts=%d waits=%d", exit, starts, waits)
	}
}

func TestCancelledContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if exit := Run(ctx, func(context.Context) (int, error) { t.Fatal("must not start"); return 0, nil }, Options{Log: func(string, ...any) {}}); exit != Stopped {
		t.Fatalf("exit=%d", exit)
	}
}
