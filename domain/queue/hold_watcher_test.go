package queue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// watcherQueueRepo keeps returning the first queued row that has not been
// started yet, unlike the cursor mock used by the manager tests. That lets an
// evaluation retry the same row after a failure.
type watcherQueueRepo struct {
	instance.QueueRepository
	mu                sync.Mutex
	rows              []*instance.Instance
	started           map[uuid.UUID]bool
	nextEligibleCalls int
	nextEligibleErrAt map[int]error
	nextEligibleHook  func(call int)
}

func newWatcherQueueRepo() *watcherQueueRepo {
	return &watcherQueueRepo{
		started:           make(map[uuid.UUID]bool),
		nextEligibleErrAt: make(map[int]error),
	}
}

func (r *watcherQueueRepo) addQueued(id, owner uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, &instance.Instance{ID: id, OwnerID: owner, State: instance.StateQueued})
}

func (r *watcherQueueRepo) markStarted(id uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.started[id] = true
}

func (r *watcherQueueRepo) CountRunning(context.Context) (int, error) {
	return 0, nil
}

func (r *watcherQueueRepo) CountRunningByOwner(context.Context, uuid.UUID) (int, error) {
	return 0, nil
}

func (r *watcherQueueRepo) NextEligible(context.Context, int, int) (*instance.Instance, error) {
	r.mu.Lock()
	r.nextEligibleCalls++
	call := r.nextEligibleCalls
	err := r.nextEligibleErrAt[call]
	hook := r.nextEligibleHook
	var next *instance.Instance
	for _, row := range r.rows {
		if !r.started[row.ID] {
			cp := *row
			next = &cp
			break
		}
	}
	r.mu.Unlock()

	if hook != nil {
		hook(call)
	}
	if err != nil {
		return nil, err
	}
	return next, nil
}

func (r *watcherQueueRepo) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nextEligibleCalls
}

func (r *watcherQueueRepo) startedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.started)
}

type watcherStarter struct {
	repo *watcherQueueRepo
}

func (s *watcherStarter) StartInstance(_ context.Context, id uuid.UUID) error {
	s.repo.markStarted(id)
	return nil
}

type watcherHarness struct {
	ctx     context.Context
	hold    *fakeHold
	queue   *watcherQueueRepo
	rows    *holdInstanceRepo
	starter *watcherStarter
	m       *Manager
	w       *HoldWatcher
}

func newWatcherHarness(t *testing.T) *watcherHarness {
	t.Helper()
	h := &watcherHarness{
		ctx:   context.Background(),
		hold:  &fakeHold{},
		queue: newWatcherQueueRepo(),
		rows:  newHoldInstanceRepo(),
	}
	h.starter = &watcherStarter{repo: h.queue}
	h.m = NewManager(h.queue, h.rows, holdTestConfig(10, 5), h.starter)
	h.m.SetHold(h.hold)
	h.w = NewHoldWatcher(h.hold, h.m, time.Hour)
	// Start requests one drain so the first clear sample is evaluated.
	h.w.requestRetry()
	return h
}

func (h *watcherHarness) seedQueued(t *testing.T, id, owner uuid.UUID) {
	t.Helper()
	h.queue.addQueued(id, owner)
	seedHoldRow(t, h.rows, id, owner, instance.StateQueued)
}

func (h *watcherHarness) alphaPending() bool {
	return h.m.heldSeqSnapshot() > h.m.ackSeqSnapshot()
}

func (h *watcherHarness) retryRequested() bool {
	h.w.mu.Lock()
	defer h.w.mu.Unlock()
	return h.w.retry
}

type watcherStep struct {
	name      string
	before    func(t *testing.T, h *watcherHarness)
	wantCalls int
	wantStart int
	wantRetry bool
	pending   bool
}

type watcherCase struct {
	name      string
	startHeld bool
	setup     func(t *testing.T, h *watcherHarness)
	steps     []watcherStep
}

func TestHoldWatcher(t *testing.T) {
	cases := []watcherCase{
		{
			name: "first clear sample evaluates once",
			steps: []watcherStep{{
				name:      "clear",
				wantCalls: 1,
				wantRetry: false,
			}},
		},
		{
			name:      "first sample held then clear evaluates once",
			startHeld: true,
			steps: []watcherStep{
				{
					name:      "held",
					before:    func(_ *testing.T, h *watcherHarness) { h.hold.set(true) },
					wantCalls: 0,
					wantRetry: true,
				},
				{
					name:      "clear",
					before:    func(_ *testing.T, h *watcherHarness) { h.hold.set(false) },
					wantCalls: 1,
					wantRetry: false,
				},
			},
		},
		{
			name: "hold wholly between ticks drains once",
			steps: []watcherStep{
				{
					name:      "clear baseline",
					wantCalls: 1,
					wantRetry: false,
				},
				{
					name: "held enqueue then clear",
					before: func(t *testing.T, h *watcherHarness) {
						id, owner := uuid.New(), uuid.New()
						h.hold.set(true)
						h.seedQueued(t, id, owner)
						started, err := h.m.Enqueue(h.ctx, id, owner)
						require.NoError(t, err)
						require.False(t, started)
						require.True(t, h.alphaPending())
						h.hold.set(false)
					},
					wantCalls: 3,
					wantStart: 1,
					wantRetry: false,
					pending:   false,
				},
			},
		},
		{
			name: "repeated clear ticks with nothing pending do not evaluate again",
			steps: []watcherStep{
				{
					name:      "first clear",
					wantCalls: 1,
					wantRetry: false,
				},
				{
					name:      "second clear",
					wantCalls: 1,
					wantRetry: false,
				},
			},
		},
		{
			name: "evaluate error retries on next clear tick and disarms",
			setup: func(_ *testing.T, h *watcherHarness) {
				id, owner := uuid.New(), uuid.New()
				h.seedQueued(t, id, owner)
				h.queue.nextEligibleErrAt[1] = errors.New("boom")
			},
			steps: []watcherStep{
				{
					name:      "first clear errors",
					wantCalls: 1,
					wantRetry: true,
				},
				{
					name:      "next clear succeeds",
					wantCalls: 3,
					wantStart: 1,
					wantRetry: false,
				},
				{
					name:      "successful clear disarmed",
					wantCalls: 3,
					wantStart: 1,
					wantRetry: false,
				},
			},
		},
		{
			name: "evaluation that observes held is drained on the next clear tick",
			setup: func(_ *testing.T, h *watcherHarness) {
				id, owner := uuid.New(), uuid.New()
				h.seedQueued(t, id, owner)
				h.queue.nextEligibleHook = func(call int) {
					if call == 1 {
						h.hold.set(true)
					}
				}
			},
			steps: []watcherStep{
				{
					name:      "clear sample sees held inside the drain",
					wantCalls: 1,
					wantStart: 0,
					wantRetry: false,
					pending:   true,
				},
				{
					name:      "next clear drains the observation",
					before:    func(_ *testing.T, h *watcherHarness) { h.hold.set(false) },
					wantCalls: 3,
					wantStart: 1,
					wantRetry: false,
					pending:   false,
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newWatcherHarness(t)
			if tc.startHeld {
				h.hold.set(true)
			}
			if tc.setup != nil {
				tc.setup(t, h)
			}
			for _, step := range tc.steps {
				t.Run(step.name, func(t *testing.T) {
					if step.before != nil {
						step.before(t, h)
					}
					h.w.tick(h.ctx)
					assert.Equal(t, step.wantCalls, h.queue.calls(), "NextEligible calls")
					assert.Equal(t, step.wantStart, h.queue.startedCount(), "started rows")
					assert.Equal(t, step.wantRetry, h.retryRequested(), "retry request")
					assert.Equal(t, step.pending, h.alphaPending(), "pending held observations")
				})
			}
		})
	}
}

func TestHoldWatcher_CloseAndCancel(t *testing.T) {
	t.Run("Close returns", func(t *testing.T) {
		h := newWatcherHarness(t)
		h.w.Start(h.ctx)

		closed := make(chan struct{})
		go func() {
			h.w.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("Close did not return")
		}
	})

	t.Run("context cancellation returns", func(t *testing.T) {
		h := newWatcherHarness(t)
		ctx, cancel := context.WithCancel(context.Background())
		h.w.Start(ctx)
		cancel()

		select {
		case <-h.w.done:
		case <-time.After(2 * time.Second):
			t.Fatal("cancelled watcher did not return")
		}
		h.w.Close()
	})
}

func TestHoldWatcher_EvaluationErrorKeepsPendingObservations(t *testing.T) {
	h := newWatcherHarness(t)

	// A successful clear baseline disarms the start retry request.
	h.w.tick(h.ctx)
	require.Equal(t, 1, h.queue.calls())
	require.False(t, h.retryRequested())

	id, owner := uuid.New(), uuid.New()
	h.seedQueued(t, id, owner)
	h.hold.set(true)
	started, err := h.m.Enqueue(h.ctx, id, owner)
	require.NoError(t, err)
	require.False(t, started)
	require.True(t, h.alphaPending())

	h.hold.set(false)
	h.queue.nextEligibleErrAt[2] = errors.New("queue lookup failed")
	h.w.tick(h.ctx)
	assert.Equal(t, 2, h.queue.calls())
	assert.Zero(t, h.queue.startedCount())
	assert.True(t, h.alphaPending(), "a failed evaluation must acknowledge no held observation")

	// The still-pending observation drives the next clear tick even though no
	// explicit retry request was left behind by the failure.
	h.w.tick(h.ctx)
	assert.Equal(t, 4, h.queue.calls())
	assert.Equal(t, 1, h.queue.startedCount())
	assert.False(t, h.retryRequested())
	assert.False(t, h.alphaPending())
}

func TestHoldWatcher_TickerDrivesSamples(t *testing.T) {
	h := newWatcherHarness(t)
	ticks := make(chan time.Time, 4)
	var mu sync.Mutex
	tickerCalls := 0
	h.w.newTicker = func(time.Duration) (<-chan time.Time, func()) {
		mu.Lock()
		tickerCalls++
		mu.Unlock()
		return ticks, func() {}
	}

	h.w.Start(h.ctx)
	require.Eventually(t, func() bool { return h.queue.calls() == 1 }, time.Second, 5*time.Millisecond,
		"the first clear sample is taken immediately on Start")

	h.w.Start(h.ctx)
	mu.Lock()
	gotTickers := tickerCalls
	mu.Unlock()
	assert.Equal(t, 1, gotTickers, "a second Start must not install another ticker")

	// The initial clear sample also asks the manager to evaluate, which reads the
	// same hold once more. Count from that settled baseline for the next tick.
	baseCalls := h.hold.callCount()
	h.hold.set(true)
	ticks <- time.Now()
	require.Eventually(t, func() bool { return h.hold.callCount() > baseCalls }, time.Second, 5*time.Millisecond,
		"a tick takes another hold sample")
	assert.Equal(t, 1, h.queue.calls(), "a held sample evaluates nothing")

	h.hold.set(false)
	ticks <- time.Now()
	require.Eventually(t, func() bool { return h.queue.calls() == 2 }, time.Second, 5*time.Millisecond,
		"a clear sample after a held one evaluates the queue")

	h.w.Close()
	select {
	case <-h.w.done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop after Close")
	}
	h.w.Close()
}

func TestHoldWatcher_CloseBeforeStart(t *testing.T) {
	h := newWatcherHarness(t)

	closed := make(chan struct{})
	go func() {
		h.w.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close before Start did not return")
	}

	// Starting after an early Close must terminate rather than leave a loop
	// waiting for a ticker nobody will stop.
	h.w.Start(h.ctx)
	select {
	case <-h.w.done:
	case <-time.After(time.Second):
		t.Fatal("watcher started after Close did not stop")
	}
}
