package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// TurnAdopter returns the output of a turn whose remote job is still live
// (or completed) after a server restart. *Hub implements it (P4 T12).
type TurnAdopter interface {
	AdoptTurn(ctx context.Context, job Job) (engine.AdoptedTurn, bool, error)
}

// SessionDrainer moves the sessions pinned to a draining runner at their turn
// boundaries and reports what is left.
type SessionDrainer interface {
	DrainSessions(ctx context.Context, id RunnerID) (pending int, blocked []DrainBlocker, err error)
}

// SessionRecoveryDeps are the controller's collaborators. Adopter is optional.
type SessionRecoveryDeps struct {
	Registry      Registry
	Ledger        Ledger
	Pins          PinnedSessionIndex
	Intents       engine.TurnIntentStore
	Recoverer     engine.SessionRecoverer
	Invocations   engine.InvocationStore
	Adopter       TurnAdopter
	Notifier      *PoolNotifier
	Clock         func() time.Time
	RetryInterval time.Duration
}

type sessionKey struct {
	run  uuid.UUID
	node string
}

type queuedMove struct {
	session PinnedSession
	reason  string
}

// SessionRecoveryController turns pool events into idempotent session moves,
// even while runs wait for human input, and resumes durable intents at startup.
type SessionRecoveryController struct {
	d       SessionRecoveryDeps
	mu      sync.Mutex
	queue   map[sessionKey]queuedMove
	blocked map[sessionKey]string // group with no eligible target
	retry   map[uuid.UUID]engine.TurnIntent
	kick    chan struct{}
	flushMu sync.Mutex
}

// NewSessionRecoveryController validates deps.
func NewSessionRecoveryController(d SessionRecoveryDeps) *SessionRecoveryController {
	if d.Registry == nil || d.Ledger == nil || d.Pins == nil || d.Intents == nil || d.Recoverer == nil || d.Invocations == nil || d.Notifier == nil {
		panic("runner: NewSessionRecoveryController requires Registry, Ledger, Pins, Intents, Recoverer, Invocations and Notifier")
	}
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.RetryInterval <= 0 {
		d.RetryInterval = 5 * time.Second
	}
	return &SessionRecoveryController{d: d, queue: map[sessionKey]queuedMove{}, blocked: map[sessionKey]string{},
		retry: map[uuid.UUID]engine.TurnIntent{}, kick: make(chan struct{}, 1)}
}

// HandlePoolEvent enqueues moves for the sessions an event affects. It never
// blocks (it is an EventRecorder listener).
func (c *SessionRecoveryController) HandlePoolEvent(ctx context.Context, ev PoolEvent) {
	var reason string
	var match func(PinnedSession) bool
	switch ev.Kind {
	case "runner.lost":
		reason, match = engine.MoveReasonRunnerLost, func(s PinnedSession) bool { return s.RunnerID == ev.RunnerID }
	case "runner.draining":
		reason, match = engine.MoveReasonDrain, func(s PinnedSession) bool { return s.RunnerID == ev.RunnerID }
	case "source.logged_out":
		reason, match = engine.MoveReasonLoggedOut, func(s PinnedSession) bool { return s.SourceID == ev.SourceID }
	case "source.health_changed":
		src, err := c.d.Registry.GetSource(ctx, ev.SourceID)
		if err != nil {
			slog.Warn("session recovery: read source", "source", ev.SourceID, "error", err)
			return
		}
		r, ok := sourceMoveReason(src.Health)
		if !ok {
			return
		}
		reason, match = r, func(s PinnedSession) bool { return s.SourceID == ev.SourceID }
	default:
		return // cordon, suspect, load: never move pins
	}
	pins, err := c.d.Pins.ListPinned(ctx)
	if err != nil {
		slog.Warn("session recovery: list pinned sessions", "error", err)
		return
	}
	for _, s := range pins {
		if match(s) {
			c.enqueue(s, reason)
		}
	}
	c.wake()
}

func sourceMoveReason(h SourceHealth) (string, bool) {
	if h.Auth == AuthLoggedOut {
		return engine.MoveReasonLoggedOut, true
	}
	if h.Capacity == CapacityExhausted {
		return engine.MoveReasonExhausted, true
	}
	return "", false
}

func (c *SessionRecoveryController) enqueue(s PinnedSession, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue[sessionKey{s.RunID, s.NodeID}] = queuedMove{session: s, reason: reason}
}

func (c *SessionRecoveryController) wake() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// Flush attempts every queued move and retryable intent once. Busy sessions
// (turn in flight) and sessions without a target stay queued.
func (c *SessionRecoveryController) Flush(ctx context.Context) {
	c.flushMu.Lock()
	defer c.flushMu.Unlock()
	c.mu.Lock()
	moves := make([]queuedMove, 0, len(c.queue))
	for _, m := range c.queue {
		moves = append(moves, m)
	}
	c.mu.Unlock()
	for _, m := range moves {
		c.attemptMove(ctx, m)
	}
}

func (c *SessionRecoveryController) attemptMove(ctx context.Context, m queuedMove) {
	key := sessionKey{m.session.RunID, m.session.NodeID}
	inv, err := c.d.Invocations.Begin(ctx, m.session.RunID, m.session.NodeID)
	if err != nil {
		slog.Warn("session recovery: invocation", "run", m.session.RunID, "error", err)
		return
	}
	mctx := engine.ContextWithStepIdentity(ctx, engine.StepIdentity{RunID: m.session.RunID, NodeID: m.session.NodeID,
		InvocationID: inv.ID, OperationID: "session-move", Kind: engine.OperationTurn, Attempt: 1})
	err = c.d.Recoverer.RecoverSession(mctx, m.session.RunID, m.session.NodeID, m.reason, string(m.session.RunnerID))
	c.mu.Lock()
	defer c.mu.Unlock()
	var wait *engine.SessionWaitError
	switch {
	case err == nil:
		delete(c.queue, key)
		delete(c.blocked, key)
	case errors.Is(err, instance.ErrInteractiveTurnInProgress):
		// Turn in flight: retried at the boundary (next wake or tick).
	case errors.As(err, &wait):
		c.blocked[key] = wait.Group
	default:
		slog.Warn("session recovery: move failed", "run", m.session.RunID, "reason", m.reason, "error", err)
	}
}

// DrainSessions implements SessionDrainer.
func (c *SessionRecoveryController) DrainSessions(ctx context.Context, id RunnerID) (int, []DrainBlocker, error) {
	pins, err := c.d.Pins.ListPinned(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("session drain: list pinned: %w", err)
	}
	for _, s := range pins {
		if s.RunnerID == id {
			c.enqueue(s, engine.MoveReasonDrain)
		}
	}
	c.Flush(ctx)
	pins, err = c.d.Pins.ListPinned(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("session drain: list pinned: %w", err)
	}
	pending := 0
	var blocked []DrainBlocker
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range pins {
		if s.RunnerID != id {
			continue
		}
		pending++
		if g, ok := c.blocked[sessionKey{s.RunID, s.NodeID}]; ok {
			run := s.RunID
			blocked = append(blocked, DrainBlocker{Kind: "session", RunID: &run, Group: g, Reason: "no eligible runner serves the session's model group"})
		}
	}
	return pending, blocked, nil
}

// Start runs the worker: it flushes on enqueue, on every pool change and
// every RetryInterval, until ctx ends.
func (c *SessionRecoveryController) Start(ctx context.Context) {
	wake, cancel := c.d.Notifier.Subscribe()
	go func() {
		defer cancel()
		t := time.NewTicker(c.d.RetryInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.kick:
			case <-wake:
			case <-t.C:
			}
			c.Flush(ctx)
		}
	}()
}
