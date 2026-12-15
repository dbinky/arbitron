package arbcli

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	errWatchDeadline = errors.New("arb: --timeout deadline reached")
	errInterrupted   = errors.New("arb: interrupted")
)

// watchContext derives the one context a waiting command uses for every step:
// the optional --timeout deadline and Env.Interrupt both cancel it, with a
// cause that stopError maps to exit 8 or 130.
func watchContext(parent context.Context, env *Env, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancelCause := context.WithCancelCause(parent)
	stopTimeout := func() {}
	if timeout > 0 {
		var c context.CancelFunc
		ctx, c = context.WithTimeoutCause(ctx, timeout, errWatchDeadline)
		stopTimeout = c
	}
	done := make(chan struct{})
	if env != nil && env.Interrupt != nil {
		go func() {
			select {
			case <-env.Interrupt:
				cancelCause(errInterrupted)
			case <-done:
			}
		}()
	}
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			close(done)
			stopTimeout()
			cancelCause(context.Canceled)
		})
	}
}

// stopError maps an error that happened after ctx ended: the deadline → exit 8
// (TIMEOUT), an interrupt → 130 (INTERRUPTED) or, for system watch, success.
// Errors while ctx is live pass through unchanged.
func stopError(ctx context.Context, err error, interruptIsSuccess bool) error {
	if err == nil || ctx.Err() == nil {
		return err
	}
	if errors.Is(context.Cause(ctx), errWatchDeadline) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &CLIError{Code: "TIMEOUT", Message: "--timeout reached before the outcome was known; nothing was cancelled on the server", Exit: ExitTimeout}
	}
	if interruptIsSuccess {
		return nil
	}
	return &CLIError{Code: "INTERRUPTED", Message: "interrupted; the run or turn continues on the server", Exit: ExitInterrupted}
}

// parseTimeoutFlag validates --timeout locally, before any request.
func parseTimeoutFlag(values map[string]string) (time.Duration, error) {
	raw, set := values["timeout"]
	if !set {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, compositeUsage(fmt.Sprintf("--timeout must be a positive duration such as 30s or 5m, got %q", raw))
	}
	return d, nil
}

func compositeNow(env *Env) time.Time {
	if env != nil && env.Now != nil {
		return env.Now().UTC()
	}
	return time.Now().UTC()
}

func compositeSleep(ctx context.Context, env *Env, d time.Duration) error {
	if env != nil && env.Sleep != nil {
		return env.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
