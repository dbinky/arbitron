// domain/runner/session_recovery_test.go
package runner_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type srPins struct {
	mu       sync.Mutex
	sessions []runner.PinnedSession
}

func (p *srPins) ListPinned(context.Context) ([]runner.PinnedSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]runner.PinnedSession(nil), p.sessions...), nil
}

func (p *srPins) unpin(runID uuid.UUID, nodeID, from string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.sessions[:0]
	for _, s := range p.sessions {
		if s.RunID != runID || s.NodeID != nodeID || string(s.RunnerID) != from {
			out = append(out, s)
		}
	}
	p.sessions = out
}

type srCall struct {
	RunID        uuid.UUID
	NodeID       string
	Reason, From string
	Invocation   uuid.UUID
}

// srRecoverer behaves like conversationHandler: a successful move unpins the
// session from `from`; busy/no-target are scripted per run.
type srRecoverer struct {
	mu       sync.Mutex
	pins     *srPins
	calls    []srCall
	busy     map[uuid.UUID]int // remaining busy answers
	noTarget map[uuid.UUID]string
	resumed  []engine.TurnIntent
	adopted  []*engine.AdoptedTurn
	resumeEr map[uuid.UUID]error
	order    *[]string
}

func (r *srRecoverer) RecoverSession(ctx context.Context, runID uuid.UUID, nodeID, reason, from string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, _ := engine.StepIdentityFromContext(ctx)
	r.calls = append(r.calls, srCall{runID, nodeID, reason, from, id.InvocationID})
	if r.busy[runID] > 0 {
		r.busy[runID]--
		return fmt.Errorf("lease: %w", instance.ErrInteractiveTurnInProgress)
	}
	if g, ok := r.noTarget[runID]; ok {
		return &engine.SessionWaitError{Kind: "capacity", Group: g, Model: "claude-opus-4-5"}
	}
	r.pins.unpin(runID, nodeID, from)
	return nil
}

func (r *srRecoverer) ResumePendingTurn(_ context.Context, in engine.TurnIntent, adopted *engine.AdoptedTurn) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.order != nil {
		*r.order = append(*r.order, "resume:"+in.Message)
	}
	if err := r.resumeEr[in.ID]; err != nil {
		return err
	}
	r.resumed = append(r.resumed, in)
	r.adopted = append(r.adopted, adopted)
	return nil
}

func (r *srRecoverer) callsFor(runID uuid.UUID) []srCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []srCall
	for _, c := range r.calls {
		if c.RunID == runID {
			out = append(out, c)
		}
	}
	return out
}

type srRegistry struct {
	runner.Registry
	snap    runner.PoolSnapshot
	sources map[runner.SourceID]runner.Source
}

func (r *srRegistry) Snapshot(context.Context) (runner.PoolSnapshot, error) { return r.snap, nil }
func (r *srRegistry) GetSource(_ context.Context, id runner.SourceID) (runner.Source, error) {
	s, ok := r.sources[id]
	if !ok {
		return runner.Source{}, runner.ErrSourceNotFound
	}
	return s, nil
}

type srLedger struct {
	runner.Ledger
	mu     sync.Mutex
	jobs   []runner.Job
	failed []runner.Fence
	order  *[]string
}

func (l *srLedger) ListByRun(_ context.Context, runID uuid.UUID) ([]runner.Job, error) {
	var out []runner.Job
	for _, j := range l.jobs {
		if j.Key.RunID == runID {
			out = append(out, j)
		}
	}
	return out, nil
}

func (l *srLedger) Fail(_ context.Context, f runner.Fence, _ runner.OutcomeClass) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failed = append(l.failed, f)
	if l.order != nil {
		*l.order = append(*l.order, "fail:"+f.JobID.String())
	}
	return nil
}

type srIntents struct {
	mu        sync.Mutex
	pending   []engine.TurnIntent
	completed []uuid.UUID
}

func (s *srIntents) Persist(context.Context, engine.TurnIntent) error { return nil }
func (s *srIntents) Complete(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completed = append(s.completed, id)
	return nil
}
func (s *srIntents) Pending(context.Context) ([]engine.TurnIntent, error) { return s.pending, nil }
func (s *srIntents) PendingFor(context.Context, string) (*engine.TurnIntent, error) {
	return nil, nil
}

type srInvocations struct{}

func (srInvocations) Begin(_ context.Context, runID uuid.UUID, nodeID string) (engine.Invocation, error) {
	return engine.Invocation{ID: uuid.NewSHA1(runID, []byte(nodeID)), RunID: runID, NodeID: nodeID, Visit: 1}, nil
}
func (srInvocations) Commit(context.Context, uuid.UUID) error { return nil }
func (srInvocations) Get(context.Context, uuid.UUID) (engine.Invocation, error) {
	return engine.Invocation{}, errors.New("unused")
}

type srAdopter struct {
	out map[uuid.UUID]engine.AdoptedTurn
}

func (a srAdopter) AdoptTurn(_ context.Context, job runner.Job) (engine.AdoptedTurn, bool, error) {
	t, ok := a.out[job.ID]
	return t, ok, nil
}

type srFixture struct {
	pins     *srPins
	rec      *srRecoverer
	reg      *srRegistry
	ledger   *srLedger
	intents  *srIntents
	ctrl     *runner.SessionRecoveryController
	notifier *runner.PoolNotifier
	order    []string
	a1, a2   uuid.UUID // pinned on mac-a (source mac-a/sub)
	b1       uuid.UUID // pinned on mac-b
}

func newSrFixture(t *testing.T, adopter runner.TurnAdopter) *srFixture {
	t.Helper()
	f := &srFixture{a1: uuid.New(), a2: uuid.New(), b1: uuid.New()}
	srcA := runner.SourceID("mac-a/sub")
	f.pins = &srPins{sessions: []runner.PinnedSession{
		{RunID: f.a1, NodeID: "talk", ExecutionID: uuid.New(), RunnerID: "mac-a", SourceID: srcA},
		{RunID: f.a2, NodeID: "talk", ExecutionID: uuid.New(), RunnerID: "mac-a", SourceID: srcA},
		{RunID: f.b1, NodeID: "talk", ExecutionID: uuid.New(), RunnerID: "mac-b", SourceID: "mac-b/sub"},
	}}
	f.rec = &srRecoverer{pins: f.pins, busy: map[uuid.UUID]int{}, noTarget: map[uuid.UUID]string{}, resumeEr: map[uuid.UUID]error{}, order: &f.order}
	f.reg = &srRegistry{
		snap: runner.PoolSnapshot{Runners: []runner.Runner{
			{ID: "mac-a", Liveness: runner.Liveness("online")}, {ID: "mac-b", Liveness: runner.Liveness("online")}},
			Sources: []runner.Source{
				{ID: srcA, RunnerID: "mac-a", Health: runner.SourceHealth{Auth: runner.AuthState("ok"), Capacity: runner.CapacityState("available")}},
				{ID: "mac-b/sub", RunnerID: "mac-b", Health: runner.SourceHealth{Auth: runner.AuthState("ok"), Capacity: runner.CapacityState("available")}}}},
		sources: map[runner.SourceID]runner.Source{
			srcA: {ID: srcA, RunnerID: "mac-a", Health: runner.SourceHealth{Auth: runner.AuthState("ok"), Capacity: runner.CapacityState("exhausted")}},
		},
	}
	f.ledger = &srLedger{order: &f.order}
	f.intents = &srIntents{}
	f.notifier = runner.NewPoolNotifier()
	f.ctrl = runner.NewSessionRecoveryController(runner.SessionRecoveryDeps{
		Registry: f.reg, Ledger: f.ledger, Pins: f.pins, Intents: f.intents, Recoverer: f.rec,
		Invocations: srInvocations{}, Adopter: adopter, Notifier: f.notifier, Clock: time.Now, RetryInterval: 20 * time.Millisecond,
	})
	return f
}

func TestSessionRecovery_IdleRunnerLossTriggersRecoveryWithoutUserMessage(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.lost", RunnerID: "mac-a"})
	f.ctrl.Flush(ctx)

	for _, run := range []uuid.UUID{f.a1, f.a2} {
		calls := f.rec.callsFor(run)
		require.Len(t, calls, 1)
		assert.Equal(t, "runner_lost", calls[0].Reason)
		assert.Equal(t, "mac-a", calls[0].From)
		assert.Equal(t, "talk", calls[0].NodeID)
		assert.Equal(t, uuid.NewSHA1(run, []byte("talk")), calls[0].Invocation, "the move runs under the node visit's open invocation")
	}
	assert.Empty(t, f.rec.callsFor(f.b1), "sessions pinned elsewhere are untouched")
	assert.Empty(t, f.rec.resumed, "no message is sent")
}

func TestSessionRecovery_SourceEventsMapToMoveReasons(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "source.health_changed", SourceID: "mac-a/sub"})
	f.ctrl.Flush(ctx)
	require.Len(t, f.rec.callsFor(f.a1), 1)
	assert.Equal(t, "exhausted", f.rec.callsFor(f.a1)[0].Reason)

	g := newSrFixture(t, nil)
	g.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "source.logged_out", SourceID: "mac-a/sub"})
	g.ctrl.Flush(ctx)
	require.Len(t, g.rec.callsFor(g.a1), 1)
	assert.Equal(t, "logged_out", g.rec.callsFor(g.a1)[0].Reason)
}

func TestSessionRecovery_HealthyHealthChangeAndUnrelatedEventsDoNothing(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.reg.sources["mac-a/sub"] = runner.Source{ID: "mac-a/sub", RunnerID: "mac-a",
		Health: runner.SourceHealth{Auth: runner.AuthState("ok"), Capacity: runner.CapacityState("available")}}
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "source.health_changed", SourceID: "mac-a/sub"})
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.cordoned", RunnerID: "mac-a"}) // load/cordon never moves pins
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.suspect", RunnerID: "mac-a"})
	f.ctrl.Flush(ctx)
	assert.Empty(t, f.rec.calls)
}

func TestSessionRecovery_DuplicateEventsCoalesceAndSucceededMovesAreNotRepeated(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.lost", RunnerID: "mac-a"})
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.lost", RunnerID: "mac-a"})
	f.ctrl.Flush(ctx)
	f.ctrl.Flush(ctx)
	assert.Len(t, f.rec.callsFor(f.a1), 1)
}

func TestSessionRecovery_NoTargetStaysQueuedUntilCapacityReturns(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.rec.noTarget[f.a1] = "anthropic_subscription:anthropic"
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.lost", RunnerID: "mac-a"})
	f.ctrl.Flush(ctx)
	assert.Len(t, f.rec.callsFor(f.a1), 1)

	f.rec.mu.Lock()
	delete(f.rec.noTarget, f.a1) // capacity returned
	f.rec.mu.Unlock()
	f.ctrl.Flush(ctx)
	assert.Len(t, f.rec.callsFor(f.a1), 2, "retried after the wait")
	f.ctrl.Flush(ctx)
	assert.Len(t, f.rec.callsFor(f.a1), 2, "done once moved")
}

func TestSessionRecovery_DrainMovesSessionAtTurnBoundaryAndReportsBlocked(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.rec.busy[f.a1] = 1                                      // a1 is mid-turn
	f.rec.noTarget[f.a2] = "anthropic_subscription:anthropic" // a2 has nowhere to go

	pending, blocked, err := f.ctrl.DrainSessions(ctx, "mac-a")
	require.NoError(t, err)
	assert.Equal(t, 2, pending)
	require.Len(t, blocked, 1)
	assert.Equal(t, "session", blocked[0].Kind)
	assert.Equal(t, f.a2, *blocked[0].RunID)
	assert.Equal(t, "anthropic_subscription:anthropic", blocked[0].Group, "the missing group is named")
	assert.Equal(t, "drain", f.rec.callsFor(f.a1)[0].Reason)

	// The in-flight turn ended: the deferred move runs at the boundary.
	pending, blocked, err = f.ctrl.DrainSessions(ctx, "mac-a")
	require.NoError(t, err)
	assert.Equal(t, 1, pending)
	assert.Len(t, blocked, 1)
	assert.Len(t, f.rec.callsFor(f.a1), 2)
	assert.Empty(t, f.rec.callsFor(f.b1))
}

func TestSessionRecovery_DrainingEventMovesSessions(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx := context.Background()
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.draining", RunnerID: "mac-a"})
	f.ctrl.Flush(ctx)
	require.Len(t, f.rec.callsFor(f.a1), 1)
	assert.Equal(t, "drain", f.rec.callsFor(f.a1)[0].Reason)
}

func TestSessionRecovery_StartLoopRetriesOnPoolWake(t *testing.T) {
	f := newSrFixture(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.rec.noTarget[f.a1] = "g"
	f.ctrl.Start(ctx)
	f.ctrl.HandlePoolEvent(ctx, runner.PoolEvent{Kind: "runner.lost", RunnerID: "mac-a"})
	require.Eventually(t, func() bool { return len(f.rec.callsFor(f.a1)) >= 1 }, time.Second, 5*time.Millisecond)
	f.rec.mu.Lock()
	delete(f.rec.noTarget, f.a1)
	f.rec.mu.Unlock()
	f.notifier.Notify()
	require.Eventually(t, func() bool {
		f.pins.mu.Lock()
		defer f.pins.mu.Unlock()
		for _, s := range f.pins.sessions {
			if s.RunID == f.a1 {
				return false
			}
		}
		return true
	}, time.Second, 5*time.Millisecond, "the worker retried after the pool changed")
}

func TestSessionRecovery_RecordedLossReachesPinnedSessionSink(t *testing.T) {
	f := newSrFixture(t, nil)
	rec := runner.NewEventRecorder(&mvEventLog{}, &mvBus{}, 100, time.Now)
	rec.AddListener(f.ctrl.HandlePoolEvent)
	rec.Record(context.Background(), runner.PoolEvent{Kind: "runner.lost", RunnerID: "mac-a"})
	f.ctrl.Flush(context.Background())
	pins, err := f.pins.ListPinned(context.Background())
	require.NoError(t, err)
	require.Len(t, pins, 1, "both affected sessions moved, not the unrelated session")
	assert.Equal(t, f.b1, pins[0].RunID)
	assert.Equal(t, "runner_lost", f.rec.callsFor(f.a1)[0].Reason)
}

func TestEventRecorder_ListenersReceiveRecordedEvents(t *testing.T) {
	rec := runner.NewEventRecorder(&mvEventLog{}, &mvBus{}, 100, time.Now)
	var got []string
	rec.AddListener(func(_ context.Context, ev runner.PoolEvent) { got = append(got, ev.Kind) })
	rec.Record(context.Background(), runner.PoolEvent{ID: uuid.New(), At: time.Now(), Kind: "runner.lost", RunnerID: "mac-a"})
	assert.Equal(t, []string{"runner.lost"}, got)
}
