package queue

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeHold is a settable Hold whose observations are counted.
type fakeHold struct {
	mu    sync.Mutex
	held  bool
	calls int
}

func (h *fakeHold) Held(context.Context) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls++
	return h.held
}

func (h *fakeHold) set(held bool) {
	h.mu.Lock()
	h.held = held
	h.mu.Unlock()
}

func (h *fakeHold) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

// holdQueueRepo is a QueueRepository double that can raise the hold from inside
// each lookup the manager makes on the admission path.
type holdQueueRepo struct {
	instance.QueueRepository
	mu                      sync.Mutex
	running                 int
	ownerCounts             map[uuid.UUID]int
	eligible                []*instance.Instance
	next                    int
	countRunningHook        func()
	countRunningByOwnerHook func()
	nextEligibleHook        func()
}

func newHoldQueueRepo() *holdQueueRepo {
	return &holdQueueRepo{ownerCounts: make(map[uuid.UUID]int)}
}

func (r *holdQueueRepo) CountRunning(context.Context) (int, error) {
	r.mu.Lock()
	running, hook := r.running, r.countRunningHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	return running, nil
}

func (r *holdQueueRepo) CountRunningByOwner(_ context.Context, ownerID uuid.UUID) (int, error) {
	r.mu.Lock()
	running, hook := r.ownerCounts[ownerID], r.countRunningByOwnerHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	return running, nil
}

func (r *holdQueueRepo) NextEligible(context.Context, int, int) (*instance.Instance, error) {
	r.mu.Lock()
	if r.next >= len(r.eligible) {
		r.mu.Unlock()
		return nil, nil
	}
	inst := r.eligible[r.next]
	r.next++
	hook := r.nextEligibleHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	return inst, nil
}

// holdInstanceRepo keeps the persisted rows the tests use as their oracle.
type holdInstanceRepo struct {
	instance.InstanceRepository
	mu   sync.Mutex
	rows map[uuid.UUID]*instance.Instance
}

func newHoldInstanceRepo() *holdInstanceRepo {
	return &holdInstanceRepo{rows: make(map[uuid.UUID]*instance.Instance)}
}

func (r *holdInstanceRepo) Create(_ context.Context, inst *instance.Instance) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows[inst.ID] = inst
	return nil
}

func (r *holdInstanceRepo) Get(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	inst, ok := r.rows[id]
	if !ok {
		return nil, fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
	}
	return inst, nil
}

// holdStarter records starts and can raise the hold as a start lands.
type holdStarter struct {
	mu      sync.Mutex
	calls   []uuid.UUID
	onStart func(uuid.UUID)
}

func (s *holdStarter) StartInstance(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	s.calls = append(s.calls, id)
	hook := s.onStart
	s.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	return nil
}

func (s *holdStarter) callIDs() []uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]uuid.UUID, len(s.calls))
	copy(cp, s.calls)
	return cp
}

func holdTestConfig(globalCap, perUserCap int) *config.Config {
	return &config.Config{Queue: config.QueueConfig{GlobalCap: globalCap, PerUserCap: perUserCap}}
}

func seedHoldRow(t *testing.T, ir *holdInstanceRepo, id, owner uuid.UUID, state instance.State) {
	t.Helper()
	require.NoError(t, ir.Create(context.Background(), &instance.Instance{
		ID: id, OwnerID: owner, State: state,
	}))
}

func requireHoldPending(t *testing.T, m *Manager) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	require.Greater(t, m.heldSeq, m.ackSeq, "held observations must remain pending for the watcher")
}

func storedHoldState(t *testing.T, ir *holdInstanceRepo, id uuid.UUID) instance.State {
	t.Helper()
	inst, err := ir.Get(context.Background(), id)
	require.NoError(t, err)
	return inst.State
}

func TestManager_Hold_EnqueueStaysQueued(t *testing.T) {
	ctx := context.Background()
	id, owner := uuid.New(), uuid.New()
	qr := newHoldQueueRepo()
	ir := newHoldInstanceRepo()
	seedHoldRow(t, ir, id, owner, instance.StateQueued)
	starter := &holdStarter{}
	hold := &fakeHold{held: true}

	m := NewManager(qr, ir, holdTestConfig(10, 5), starter)
	m.SetHold(hold)

	started, err := m.Enqueue(ctx, id, owner)
	require.NoError(t, err)
	assert.False(t, started)
	assert.Empty(t, starter.callIDs(), "a held queue must start nothing")
	assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id))
	assert.Equal(t, 1, hold.callCount(), "Enqueue observes the hold once for a queued row")
	requireHoldPending(t, m)
}

func TestManager_Hold_RunningRowStillTrue(t *testing.T) {
	ctx := context.Background()
	id, owner := uuid.New(), uuid.New()
	qr := newHoldQueueRepo()
	ir := newHoldInstanceRepo()
	seedHoldRow(t, ir, id, owner, instance.StateRunning)
	starter := &holdStarter{}
	hold := &fakeHold{held: true}

	m := NewManager(qr, ir, holdTestConfig(10, 5), starter)
	m.SetHold(hold)

	started, err := m.Enqueue(ctx, id, owner)
	require.NoError(t, err)
	assert.True(t, started, "an already-running row still reports as started")
	assert.Empty(t, starter.callIDs())
	assert.Equal(t, 0, hold.callCount(), "a row past queued is decided before the hold gate")
}

func TestManager_Hold_EvaluateStartsNothing(t *testing.T) {
	ctx := context.Background()
	owner := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	qr := newHoldQueueRepo()
	qr.eligible = []*instance.Instance{
		{ID: id1, OwnerID: owner, State: instance.StateQueued},
		{ID: id2, OwnerID: owner, State: instance.StateQueued},
	}
	ir := newHoldInstanceRepo()
	seedHoldRow(t, ir, id1, owner, instance.StateQueued)
	seedHoldRow(t, ir, id2, owner, instance.StateQueued)
	starter := &holdStarter{}
	hold := &fakeHold{held: true}

	m := NewManager(qr, ir, holdTestConfig(10, 5), starter)
	m.SetHold(hold)

	require.NoError(t, m.Evaluate(ctx))
	assert.Empty(t, starter.callIDs())
	assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id1))
	assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id2))
	requireHoldPending(t, m)

	// With the hold clear, the same queue drains exactly as before.
	hold.set(false)
	require.NoError(t, m.Evaluate(ctx))
	assert.Equal(t, []uuid.UUID{id1, id2}, starter.callIDs())
}

func TestManager_Hold_RaisedMidDrain(t *testing.T) {
	ctx := context.Background()
	owner := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	qr := newHoldQueueRepo()
	qr.eligible = []*instance.Instance{
		{ID: id1, OwnerID: owner, State: instance.StateQueued},
		{ID: id2, OwnerID: owner, State: instance.StateQueued},
	}
	ir := newHoldInstanceRepo()
	seedHoldRow(t, ir, id1, owner, instance.StateQueued)
	seedHoldRow(t, ir, id2, owner, instance.StateQueued)
	hold := &fakeHold{}
	starter := &holdStarter{onStart: func(uuid.UUID) { hold.set(true) }}

	m := NewManager(qr, ir, holdTestConfig(10, 5), starter)
	m.SetHold(hold)

	require.NoError(t, m.Evaluate(ctx))
	assert.Equal(t, []uuid.UUID{id1}, starter.callIDs(), "the hold raised after the first start stops the drain")
	assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id2))
	requireHoldPending(t, m)
}

func TestManager_Hold_RaisedDuringLookup(t *testing.T) {
	ctx := context.Background()

	t.Run("CountRunning", func(t *testing.T) {
		id, owner := uuid.New(), uuid.New()
		qr := newHoldQueueRepo()
		ir := newHoldInstanceRepo()
		seedHoldRow(t, ir, id, owner, instance.StateQueued)
		hold := &fakeHold{}
		qr.countRunningHook = func() { hold.set(true) }
		starter := &holdStarter{}

		m := NewManager(qr, ir, holdTestConfig(10, 5), starter)
		m.SetHold(hold)

		started, err := m.Enqueue(ctx, id, owner)
		require.NoError(t, err)
		assert.False(t, started)
		assert.Empty(t, starter.callIDs())
		assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id))
		requireHoldPending(t, m)
	})

	t.Run("CountRunningByOwner", func(t *testing.T) {
		id, owner := uuid.New(), uuid.New()
		qr := newHoldQueueRepo()
		ir := newHoldInstanceRepo()
		seedHoldRow(t, ir, id, owner, instance.StateQueued)
		hold := &fakeHold{}
		qr.countRunningByOwnerHook = func() { hold.set(true) }
		starter := &holdStarter{}

		m := NewManager(qr, ir, holdTestConfig(0, 5), starter)
		m.SetHold(hold)

		started, err := m.Enqueue(ctx, id, owner)
		require.NoError(t, err)
		assert.False(t, started)
		assert.Empty(t, starter.callIDs())
		assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id))
		requireHoldPending(t, m)
	})

	t.Run("NextEligible", func(t *testing.T) {
		owner := uuid.New()
		id := uuid.New()
		qr := newHoldQueueRepo()
		qr.eligible = []*instance.Instance{{ID: id, OwnerID: owner, State: instance.StateQueued}}
		ir := newHoldInstanceRepo()
		seedHoldRow(t, ir, id, owner, instance.StateQueued)
		hold := &fakeHold{}
		qr.nextEligibleHook = func() { hold.set(true) }
		starter := &holdStarter{}

		m := NewManager(qr, ir, holdTestConfig(10, 5), starter)
		m.SetHold(hold)

		require.NoError(t, m.Evaluate(ctx))
		assert.Empty(t, starter.callIDs())
		assert.Equal(t, instance.StateQueued, storedHoldState(t, ir, id))
		requireHoldPending(t, m)
	})
}
