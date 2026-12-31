package engine

import (
	"context"
	"sync"
	"time"
)

// ResolutionTurnBudget carries the two-phase budget of one autonomous
// resolution turn: a first deadline covering preparation and the first
// registration wait, and a fresh full turn deadline started only after an
// actual registration wait succeeds.
type ResolutionTurnBudget struct {
	timeout       time.Duration
	firstDeadline time.Time
	lifetime      context.Context

	mu           sync.Mutex
	active       context.Context
	activeCancel context.CancelFunc
	firstCancel  context.CancelFunc
	handedOff    bool
}

func newResolutionTurnBudget(timeout time.Duration, firstDeadline time.Time, lifetime, active context.Context, activeCancel context.CancelFunc) *ResolutionTurnBudget {
	return &ResolutionTurnBudget{
		timeout: timeout, firstDeadline: firstDeadline, lifetime: lifetime,
		active: active, activeCancel: activeCancel, firstCancel: activeCancel,
	}
}

// Timeout is the configured autonomous turn duration T.
func (b *ResolutionTurnBudget) Timeout() time.Duration {
	if b == nil {
		return 0
	}
	return b.timeout
}

// FirstDeadline is the absolute t0 + T deadline captured at turn entry.
func (b *ResolutionTurnBudget) FirstDeadline() time.Time {
	if b == nil {
		return time.Time{}
	}
	return b.firstDeadline
}

// Lifetime is the independent caller/lease lifetime, without the first-phase
// deadline, so a fresh post-registration turn stays attached to both.
func (b *ResolutionTurnBudget) Lifetime() context.Context {
	if b == nil {
		return nil
	}
	return b.lifetime
}

// ActiveContext is the currently owned turn context. The dispatcher replaces
// it after a successful registration wait; the bridge reads it after StreamChat
// so both use the same deadline.
func (b *ResolutionTurnBudget) ActiveContext() context.Context {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.active
}

// Handoff installs the fresh post-registration context and retires the initial
// deadline. It succeeds at most once per turn; a duplicate handoff cancels the
// unused context and leaves the already-installed deadline intact.
func (b *ResolutionTurnBudget) Handoff(ctx context.Context, cancel context.CancelFunc) bool {
	if b == nil || ctx == nil {
		if cancel != nil {
			cancel()
		}
		return false
	}
	b.mu.Lock()
	if b.handedOff {
		b.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return false
	}
	oldActiveCancel := b.activeCancel
	b.active = ctx
	b.activeCancel = cancel
	b.firstCancel = nil
	b.handedOff = true
	b.mu.Unlock()
	if oldActiveCancel != nil {
		oldActiveCancel()
	}
	return true
}

// Cancel releases the active deadline and the initial deadline on every exit.
func (b *ResolutionTurnBudget) Cancel() {
	if b == nil {
		return
	}
	b.mu.Lock()
	first := b.firstCancel
	active := b.activeCancel
	b.firstCancel = nil
	b.activeCancel = nil
	b.mu.Unlock()
	if active != nil {
		active()
	}
	if first != nil {
		first()
	}
}

type resolutionTurnBudgetKey struct{}

// ContextWithResolutionTurnBudget stamps the engine-owned resolution budget on
// the autonomous stream's context.
func ContextWithResolutionTurnBudget(ctx context.Context, b *ResolutionTurnBudget) context.Context {
	return context.WithValue(ctx, resolutionTurnBudgetKey{}, b)
}

// ResolutionTurnBudgetFromContext returns the engine-owned resolution budget,
// when the context belongs to an autonomous resolution turn.
func ResolutionTurnBudgetFromContext(ctx context.Context) (*ResolutionTurnBudget, bool) {
	if ctx == nil {
		return nil, false
	}
	b, ok := ctx.Value(resolutionTurnBudgetKey{}).(*ResolutionTurnBudget)
	return b, ok && b != nil
}
