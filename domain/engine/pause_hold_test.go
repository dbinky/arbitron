package engine_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePauseHoldStore implements engine.PauseHoldStore over the cascade
// fixture's in-memory instance repo and spawn-link marker map.
type fakePauseHoldStore struct {
	mu          sync.Mutex
	repo        *mockInstanceRepo
	links       *fakeSpawnLinks
	holds       map[uuid.UUID]string
	refuse      map[uuid.UUID]error
	onRefuse    map[uuid.UUID]func()
	onPause     func(id uuid.UUID)
	clearErr    map[uuid.UUID]error
	holdReadErr map[uuid.UUID]error
	markErr     map[uuid.UUID]error
	fromHeldErr map[uuid.UUID]error
}

var _ engine.PauseHoldStore = (*fakePauseHoldStore)(nil)

func newFakePauseHoldStore(repo *mockInstanceRepo, links *fakeSpawnLinks) *fakePauseHoldStore {
	return &fakePauseHoldStore{
		repo:        repo,
		links:       links,
		holds:       map[uuid.UUID]string{},
		refuse:      map[uuid.UUID]error{},
		clearErr:    map[uuid.UUID]error{},
		holdReadErr: map[uuid.UUID]error{},
		markErr:     map[uuid.UUID]error{},
		fromHeldErr: map[uuid.UUID]error{},
	}
}

func (s *fakePauseHoldStore) state(id uuid.UUID) instance.State {
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()
	if inst, ok := s.repo.instances[id]; ok {
		return inst.State
	}
	return instance.StateFailed
}

func (s *fakePauseHoldStore) setState(id uuid.UUID, st instance.State) {
	s.repo.mu.Lock()
	if inst, ok := s.repo.instances[id]; ok {
		inst.State = st
		inst.UpdatedAt = time.Now()
	}
	s.repo.mu.Unlock()
}

func (s *fakePauseHoldStore) markOf(id uuid.UUID) (pauseMark, bool) {
	s.links.mu.Lock()
	defer s.links.mu.Unlock()
	m, ok := s.links.pauseMarks[id]
	return m, ok
}

func (s *fakePauseHoldStore) setMark(id uuid.UUID, by uuid.UUID, from instance.State) {
	s.links.mu.Lock()
	if s.links.pauseMarks == nil {
		s.links.pauseMarks = map[uuid.UUID]pauseMark{}
	}
	s.links.pauseMarks[id] = pauseMark{by: by, from: from}
	s.links.mu.Unlock()
}

func (s *fakePauseHoldStore) deleteMark(id uuid.UUID) {
	s.links.mu.Lock()
	delete(s.links.pauseMarks, id)
	s.links.mu.Unlock()
}

func (s *fakePauseHoldStore) PauseHeld(_ context.Context, id uuid.UUID, key string) error {
	if s.onPause != nil {
		s.onPause(id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refusePause(id); err != nil {
		return err
	}
	st := s.state(id)
	if st != instance.StateRunning && st != instance.StateWaiting {
		return instance.ErrNotRunning
	}
	s.holds[id] = key
	s.deleteMark(id)
	s.setState(id, instance.StatePaused)
	return nil
}

func (s *fakePauseHoldStore) refusePause(id uuid.UUID) error {
	if err, ok := s.refuse[id]; ok && id == pauseRefusalTarget(s) {
		return err
	}
	return nil
}

// pauseRefusalTarget returns the id whose PauseHeld write is configured to
// lose. The test sets refuse[parent] to model a stale named pause.
func pauseRefusalTarget(s *fakePauseHoldStore) uuid.UUID {
	for id := range s.refuse {
		return id
	}
	return uuid.Nil
}

func (s *fakePauseHoldStore) MarkCascadePausedHeld(_ context.Context, id, by uuid.UUID, key string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.markErr[id]; err != nil {
		return false, err
	}
	st := s.state(id)
	if st != instance.StateRunning && st != instance.StateWaiting && st != instance.StateQueued {
		return false, nil
	}
	s.holds[id] = key
	s.setMark(id, by, st)
	s.setState(id, instance.StatePaused)
	return true, nil
}

func (s *fakePauseHoldStore) PauseHoldOf(_ context.Context, id uuid.UUID) (*string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.holdReadErr[id]; err != nil {
		return nil, err
	}
	key, ok := s.holds[id]
	if !ok {
		return nil, nil
	}
	return &key, nil
}

func (s *fakePauseHoldStore) CascadePauseFromHeld(_ context.Context, id, by uuid.UUID, key string) (instance.State, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fromHeldErr[id]; err != nil {
		return "", false, err
	}
	if s.state(id) != instance.StatePaused {
		return "", false, nil
	}
	if held, ok := s.holds[id]; !ok || held != key {
		return "", false, nil
	}
	m, ok := s.markOf(id)
	if !ok || m.by != by {
		return "", false, nil
	}
	return m.from, true, nil
}

func (s *fakePauseHoldStore) RestorePausedHeld(_ context.Context, id uuid.UUID, key string, by *uuid.UUID, restore instance.PauseRestore) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, ok := s.refuse[id]; ok {
		if hook, ok := s.onRefuse[id]; ok && hook != nil {
			hook()
		}
		return err
	}
	if s.state(id) != instance.StatePaused {
		return instance.ErrNotPaused
	}
	if held, ok := s.holds[id]; !ok || held != key {
		return instance.ErrNotPaused
	}
	m, marked := s.markOf(id)
	if by == nil {
		if marked {
			return instance.ErrNotPaused
		}
	} else if !marked || m.by != *by {
		return instance.ErrNotPaused
	}
	if restore.State != instance.StateRunning && restore.State != instance.StateWaiting &&
		restore.State != instance.StateQueued && restore.State != instance.StateFailed {
		return errors.New("unsupported restore state")
	}
	delete(s.holds, id)
	if by != nil {
		s.deleteMark(id)
	}
	s.repo.mu.Lock()
	inst, ok := s.repo.instances[id]
	if !ok {
		s.repo.mu.Unlock()
		return instance.ErrNotFound
	}
	inst.State = restore.State
	now := time.Now()
	inst.UpdatedAt = now
	switch restore.State {
	case instance.StateQueued:
		at := restore.QueuedAt
		inst.QueuedAt = &at
	case instance.StateFailed:
		failed := restore.FailedNodeID
		inst.FailedNodeID = &failed
		inst.CompletedAt = &now
	}
	s.repo.mu.Unlock()
	return nil
}

func (s *fakePauseHoldStore) ClearPauseHold(_ context.Context, id uuid.UUID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.clearErr[id]; err != nil {
		return false, err
	}
	if s.state(id) != instance.StatePaused {
		return false, nil
	}
	if _, ok := s.holds[id]; !ok {
		return false, nil
	}
	delete(s.holds, id)
	s.deleteMark(id)
	return true, nil
}

// onRefuse runs a test hook right before a refused restoring write returns.
func (s *fakePauseHoldStore) refuseHook(id uuid.UUID, fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onRefuse == nil {
		s.onRefuse = map[uuid.UUID]func(){}
	}
	s.onRefuse[id] = fn
}

// seedHeld seeds a paused row carrying key and optional cascade marker/prior
// state directly in the fake stores.
func (s *fakePauseHoldStore) seedHeld(id uuid.UUID, key string, by *uuid.UUID, from instance.State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holds[id] = key
	s.setState(id, instance.StatePaused)
	if by != nil {
		s.setMark(id, *by, from)
	}
}

func (s *fakePauseHoldStore) setHold(id uuid.UUID, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holds[id] = key
}

func (s *fakePauseHoldStore) holdOf(id uuid.UUID) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, ok := s.holds[id]
	return key, ok
}

func newPauseHoldFixture(t *testing.T) (*cascadeFixture, *fakePauseHoldStore) {
	t.Helper()
	c := newCascadeFixture(t)
	store := newFakePauseHoldStore(c.f.instanceRepo, c.links)
	c.f.engine.SetPauseHoldStore(store)
	return c, store
}

func setInstanceUpdatedAt(repo *mockInstanceRepo, id uuid.UUID, at time.Time) {
	repo.mu.Lock()
	if inst, ok := repo.instances[id]; ok {
		inst.UpdatedAt = at
	}
	repo.mu.Unlock()
}

func setInstanceState(repo *mockInstanceRepo, id uuid.UUID, st instance.State) {
	repo.mu.Lock()
	if inst, ok := repo.instances[id]; ok {
		inst.State = st
	}
	repo.mu.Unlock()
}

func TestResumeHold_ConditionalWrite(t *testing.T) {
	t.Run("named restore refused while row remains paused", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		child := c.timerRun(t)
		c.links.link(parent, child)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "hold-named"))

		store.mu.Lock()
		store.refuse[parent] = instance.ErrNotPaused
		store.mu.Unlock()
		beforeInterventions := c.interventions.count()
		beforeResumed := len(c.f.eventBus.eventsOfType(parent, "instance.resumed"))

		err := c.f.engine.ResumeHold(c.ctx, parent, "hold-named")
		require.ErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.ErrorIs(t, err, instance.ErrNotPaused)

		assert.Equal(t, instance.StatePaused, c.stateOf(t, parent))
		key, ok := store.holdOf(parent)
		assert.True(t, ok)
		assert.Equal(t, "hold-named", key)
		assert.Empty(t, c.f.engine.Walkers(), "a refused restore starts no walker")
		assert.Len(t, c.f.eventBus.eventsOfType(parent, "instance.resumed"), beforeResumed)
		assert.Equal(t, beforeInterventions, c.interventions.count(), "a refused restore records no intervention")
		assert.Equal(t, instance.StatePaused, c.stateOf(t, child), "a refused named restore cascades nothing")
		assert.Empty(t, c.f.eventBus.eventsOfType(child, "instance.resumed"))
	})

	t.Run("named restore refused after row left paused maps to ErrNotPaused", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "hold-left"))

		store.mu.Lock()
		store.refuse[run] = instance.ErrNotPaused
		store.mu.Unlock()
		store.refuseHook(run, func() {
			setInstanceState(c.f.instanceRepo, run, instance.StateCancelled)
		})

		err := c.f.engine.ResumeHold(c.ctx, run, "hold-left")
		require.ErrorIs(t, err, instance.ErrNotPaused)
		assert.NotErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.Equal(t, instance.StateCancelled, c.stateOf(t, run))
		assert.Empty(t, c.f.engine.Walkers())
	})

	t.Run("named storage error propagates", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "hold-err"))
		storageErr := errors.New("storage unavailable")
		store.mu.Lock()
		store.refuse[run] = storageErr
		store.mu.Unlock()

		err := c.f.engine.ResumeHold(c.ctx, run, "hold-err")
		require.ErrorIs(t, err, storageErr)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
	})

	t.Run("cascade restore refused leaves marker and no restore effects", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		queuedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		child := c.runWith(t, instance.StateQueued, func(i *instance.Instance) { i.QueuedAt = &queuedAt })
		c.links.link(parent, child)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "hold-cascade"))

		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, child, fixtureAt)
		beforeChildInterventions := len(mustInterventions(t, c, child))
		store.mu.Lock()
		store.refuse[child] = instance.ErrNotPaused
		store.mu.Unlock()

		require.NoError(t, c.f.engine.ResumeHold(c.ctx, parent, "hold-cascade"))

		assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
		assert.Equal(t, instance.StatePaused, c.stateOf(t, child))
		key, ok := store.holdOf(child)
		assert.True(t, ok, "the refused cascade write leaves the key intact")
		assert.Equal(t, "hold-cascade", key)
		mark, marked := store.markOf(child)
		assert.True(t, marked, "the refused cascade write leaves the marker intact")
		assert.Equal(t, parent, mark.by)
		assert.Equal(t, instance.StateQueued, mark.from)
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(child).UpdatedAt))
		assert.Empty(t, c.f.eventBus.eventsOfType(child, "instance.resumed"))
		assert.Equal(t, beforeChildInterventions, len(mustInterventions(t, c, child)),
			"a refused cascade restore records no resume intervention")
	})
}

func mustInterventions(t *testing.T, c *cascadeFixture, id uuid.UUID) []instance.Intervention {
	t.Helper()
	rows, err := c.interventions.ListByInstance(context.Background(), id)
	require.NoError(t, err)
	return rows
}

func TestPauseHold_NoStore(t *testing.T) {
	c := newCascadeFixture(t)
	running := c.timerRun(t)
	paused := c.run(t, instance.StatePaused)
	fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	setInstanceUpdatedAt(c.f.instanceRepo, running, fixtureAt)
	setInstanceUpdatedAt(c.f.instanceRepo, paused, fixtureAt)

	err := c.f.engine.PauseHold(c.ctx, running, "hold")
	require.Error(t, err)
	assert.Equal(t, instance.StateWaiting, c.stateOf(t, running))
	assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(running).UpdatedAt))

	err = c.f.engine.ResumeHold(c.ctx, paused, "hold")
	require.Error(t, err)
	assert.ErrorIs(t, err, instance.ErrNotPaused)
	assert.Equal(t, instance.StatePaused, c.stateOf(t, paused))
	assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(paused).UpdatedAt))
	assert.Zero(t, c.interventions.count())
	assert.Empty(t, c.f.eventBus.eventsOfType(running, "instance.paused"))
	assert.Empty(t, c.f.eventBus.eventsOfType(paused, "instance.resumed"))
}

func TestInterventions_Serialized(t *testing.T) {
	for _, competitor := range []string{"pause", "resume"} {
		t.Run(competitor, func(t *testing.T) {
			c, store := newPauseHoldFixture(t)
			run := c.timerRun(t)
			entered := make(chan struct{})
			release := make(chan struct{})
			store.mu.Lock()
			store.onPause = func(uuid.UUID) {
				close(entered)
				<-release
			}
			store.mu.Unlock()

			var getCalls atomic.Int32
			competingGet := make(chan struct{})
			var closeGet sync.Once
			c.f.instanceRepo.beforeGet = func(uuid.UUID) {
				if getCalls.Add(1) >= 2 {
					closeGet.Do(func() { close(competingGet) })
				}
			}

			pauseDone := make(chan error, 1)
			go func() { pauseDone <- c.f.engine.PauseHold(c.ctx, run, "serialized") }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("keyed pause never reached its write")
			}

			competeDone := make(chan error, 1)
			go func() {
				if competitor == "pause" {
					competeDone <- c.f.engine.Pause(c.ctx, run)
				} else {
					competeDone <- c.f.engine.Resume(c.ctx, run)
				}
			}()

			select {
			case <-competingGet:
				t.Fatal("competing call reached the repository while the keyed pause still held interventionMu")
			case <-time.After(150 * time.Millisecond):
			}
			close(release)

			select {
			case err := <-pauseDone:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("keyed pause did not finish")
			}
			select {
			case err := <-competeDone:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("competing call did not finish")
			}
			assert.Equal(t, int32(2), getCalls.Load(), "the competing call waits for the lock before its repository access")
			if competitor == "pause" {
				assert.Equal(t, instance.StatePaused, c.stateOf(t, run), "the competing pause observed the held pause")
				_, held := store.holdOf(run)
				assert.False(t, held, "plain repause claims the held pause")
			} else {
				assert.Equal(t, instance.StateWaiting, c.stateOf(t, run), "the competing resume acted on the released pause")
			}
		})
	}
}

func TestLosingPause_LeavesDescendantMarks(t *testing.T) {
	c, store := newPauseHoldFixture(t)
	parent := c.timerRun(t)
	child := c.run(t, instance.StateQueued)
	c.links.link(parent, child)
	fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	setInstanceUpdatedAt(c.f.instanceRepo, parent, fixtureAt)
	setInstanceUpdatedAt(c.f.instanceRepo, child, fixtureAt)
	store.mu.Lock()
	store.refuse[parent] = instance.ErrNotRunning
	store.mu.Unlock()

	err := c.f.engine.PauseHold(c.ctx, parent, "losing-key")
	require.ErrorIs(t, err, instance.ErrNotRunning)

	assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
	assert.Equal(t, instance.StateQueued, c.stateOf(t, child))
	assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(parent).UpdatedAt))
	assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(child).UpdatedAt), "the losing pause writes no descendant")
	_, marked := store.markOf(child)
	assert.False(t, marked)
	_, held := store.holdOf(child)
	assert.False(t, held)
	assert.Zero(t, c.interventions.count())
	assert.Empty(t, c.f.eventBus.eventsOfType(parent, "instance.paused"))
}

func TestCascadeResume_LeavesHeldChildPaused(t *testing.T) {
	t.Run("independently held child under plain parent pause and resume", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		child := c.timerRun(t)
		c.links.link(parent, child)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, child, "child-key"))

		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, child, fixtureAt)
		before := c.f.instanceRepo.get(child)
		beforeHold, _ := store.holdOf(child)

		require.NoError(t, c.f.engine.Pause(c.ctx, parent))
		assert.Equal(t, instance.StatePaused, c.stateOf(t, parent))
		assertRowUnchanged(t, c, store, child, before, beforeHold, fixtureAt, false, "")

		require.NoError(t, c.f.engine.Resume(c.ctx, parent))
		assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
		assertRowUnchanged(t, c, store, child, before, beforeHold, fixtureAt, false, "")
	})

	t.Run("earlier keyed cascade child with different key under later keyed parent pause and resume", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		queuedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		child := c.runWith(t, instance.StateQueued, func(i *instance.Instance) { i.QueuedAt = &queuedAt })
		c.links.link(parent, child)
		store.seedHeld(child, "old-key", &parent, instance.StateQueued)

		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, child, fixtureAt)
		before := c.f.instanceRepo.get(child)
		beforeHold, _ := store.holdOf(child)

		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "new-key"))
		assert.Equal(t, instance.StatePaused, c.stateOf(t, parent))
		assertRowUnchanged(t, c, store, child, before, beforeHold, fixtureAt, true, instance.StateQueued)

		require.NoError(t, c.f.engine.ResumeHold(c.ctx, parent, "new-key"))
		assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
		assertRowUnchanged(t, c, store, child, before, beforeHold, fixtureAt, true, instance.StateQueued)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, child), "the different-key child stays paused")
	})
}

func assertRowUnchanged(t *testing.T, c *cascadeFixture, store *fakePauseHoldStore, id uuid.UUID, before *instance.Instance, beforeHold string, fixtureAt time.Time, wantMarked bool, wantFrom instance.State) {
	t.Helper()
	got := c.f.instanceRepo.get(id)
	require.NotNil(t, got)
	assert.Equal(t, before.State, got.State)
	assert.True(t, fixtureAt.Equal(got.UpdatedAt), "updated_at must be untouched")
	if before.QueuedAt != nil {
		require.NotNil(t, got.QueuedAt)
		assert.True(t, before.QueuedAt.Equal(*got.QueuedAt))
	}
	held, ok := store.holdOf(id)
	assert.True(t, ok)
	assert.Equal(t, beforeHold, held)
	mark, marked := store.markOf(id)
	assert.Equal(t, wantMarked, marked)
	if wantMarked {
		assert.Equal(t, wantFrom, mark.from)
	}
}

func TestRepause_ClaimsHeldPause(t *testing.T) {
	t.Run("named pause", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "named-hold"))
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)
		beforeInterventions := c.interventions.count()

		require.NoError(t, c.f.engine.Pause(c.ctx, run))

		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
		_, held := store.holdOf(run)
		assert.False(t, held, "the plain repause drops the hold key")
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt), "repause leaves updated_at unchanged")
		assert.Equal(t, beforeInterventions+1, c.interventions.count(), "repause records its pause intervention")
	})

	t.Run("keyed cascade descendant", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		child := c.run(t, instance.StateQueued)
		c.links.link(parent, child)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "cascade-hold"))
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, child, fixtureAt)
		beforeInterventions := c.interventions.count()

		require.NoError(t, c.f.engine.Pause(c.ctx, child))

		assert.Equal(t, instance.StatePaused, c.stateOf(t, child))
		_, held := store.holdOf(child)
		assert.False(t, held)
		_, marked := store.markOf(child)
		assert.False(t, marked, "claiming the keyed descendant clears its cascade marker")
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(child).UpdatedAt))
		assert.Equal(t, beforeInterventions+1, c.interventions.count())

		require.NoError(t, c.f.engine.Resume(c.ctx, parent))
		assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
		assert.Equal(t, instance.StatePaused, c.stateOf(t, child),
			"the now operator-paused child stays paused through its ancestor's resume")
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(child).UpdatedAt))
	})
}

func TestRepause_NoKeyLeavesTimestamp(t *testing.T) {
	c, store := newPauseHoldFixture(t)
	leaf := c.run(t, instance.StatePaused)
	fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	setInstanceUpdatedAt(c.f.instanceRepo, leaf, fixtureAt)

	err := c.f.engine.Pause(c.ctx, leaf)
	require.ErrorIs(t, err, instance.ErrNotRunning)
	assert.Equal(t, instance.StatePaused, c.stateOf(t, leaf))
	_, held := store.holdOf(leaf)
	assert.False(t, held)
	assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(leaf).UpdatedAt), "a no-effect repause writes nothing")
	assert.Zero(t, c.interventions.count())
}

// pauseByErrorLinks overrides CascadePausedBy to model a failing marker read
// while every other spawn-link operation delegates to the fixture.
type pauseByErrorLinks struct {
	*fakeSpawnLinks
	err error
}

func (l pauseByErrorLinks) CascadePausedBy(context.Context, uuid.UUID) (*uuid.UUID, error) {
	return nil, l.err
}

func TestPauseHold_RejectsBadInput(t *testing.T) {
	t.Run("empty key writes nothing", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		child := c.run(t, instance.StateQueued)
		c.links.link(run, child)
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)
		setInstanceUpdatedAt(c.f.instanceRepo, child, fixtureAt)

		err := c.f.engine.PauseHold(c.ctx, run, "")
		require.Error(t, err)

		assert.Equal(t, instance.StateWaiting, c.stateOf(t, run))
		assert.Equal(t, instance.StateQueued, c.stateOf(t, child))
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(child).UpdatedAt))
		_, held := store.holdOf(run)
		assert.False(t, held)
		assert.Zero(t, c.interventions.count())
		assert.Empty(t, c.f.eventBus.eventsOfType(run, "instance.paused"))
		assert.Empty(t, c.f.engine.Walkers())
	})

	t.Run("queued run refused", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		queued := c.run(t, instance.StateQueued)
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, queued, fixtureAt)

		err := c.f.engine.PauseHold(c.ctx, queued, "hold")
		require.ErrorIs(t, err, instance.ErrNotRunning)
		assert.Equal(t, instance.StateQueued, c.stateOf(t, queued))
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(queued).UpdatedAt))
		_, held := store.holdOf(queued)
		assert.False(t, held)
		assert.Zero(t, c.interventions.count())
	})

	t.Run("nil store rejected", func(t *testing.T) {
		c := newCascadeFixture(t)
		assert.Panics(t, func() { c.f.engine.SetPauseHoldStore(nil) })
	})
}

func TestResumeHold_RejectsMismatchedInputs(t *testing.T) {
	t.Run("non-paused run", func(t *testing.T) {
		c, _ := newPauseHoldFixture(t)
		run := c.timerRun(t)
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)

		err := c.f.engine.ResumeHold(c.ctx, run, "hold")
		require.ErrorIs(t, err, instance.ErrNotPaused)
		assert.NotErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.Equal(t, instance.StateWaiting, c.stateOf(t, run))
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.Zero(t, c.interventions.count())
	})

	t.Run("paused without a key", func(t *testing.T) {
		c, _ := newPauseHoldFixture(t)
		run := c.run(t, instance.StatePaused)
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)

		err := c.f.engine.ResumeHold(c.ctx, run, "hold")
		require.ErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.ErrorIs(t, err, instance.ErrNotPaused)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.Zero(t, c.interventions.count())
	})

	t.Run("empty key on a held run", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "held-key"))
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)
		beforeInterventions := c.interventions.count()
		beforeResumed := len(c.f.eventBus.eventsOfType(run, "instance.resumed"))

		err := c.f.engine.ResumeHold(c.ctx, run, "")
		require.ErrorIs(t, err, engine.ErrPauseHoldReplaced)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
		key, ok := store.holdOf(run)
		assert.True(t, ok)
		assert.Equal(t, "held-key", key)
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.Equal(t, beforeInterventions, c.interventions.count())
		assert.Len(t, c.f.eventBus.eventsOfType(run, "instance.resumed"), beforeResumed)
	})

	t.Run("hold read error propagates", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "held-key"))
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)
		readErr := errors.New("hold read failed")
		store.mu.Lock()
		store.holdReadErr[run] = readErr
		store.mu.Unlock()
		beforeInterventions := c.interventions.count()

		err := c.f.engine.ResumeHold(c.ctx, run, "held-key")
		require.ErrorIs(t, err, readErr)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
		key, ok := store.holdOf(run)
		assert.True(t, ok)
		assert.Equal(t, "held-key", key)
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.Equal(t, beforeInterventions, c.interventions.count())
	})

	t.Run("cascade marker read error propagates", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "held-key"))
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)
		markerErr := errors.New("marker read failed")
		c.f.engine.SetSpawnLinks(pauseByErrorLinks{fakeSpawnLinks: c.links, err: markerErr})
		beforeInterventions := c.interventions.count()

		err := c.f.engine.ResumeHold(c.ctx, run, "held-key")
		require.ErrorIs(t, err, markerErr)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
		key, ok := store.holdOf(run)
		assert.True(t, ok)
		assert.Equal(t, "held-key", key)
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.Equal(t, beforeInterventions, c.interventions.count())
	})
}

func TestPauseHold_CascadeStorageErrors(t *testing.T) {
	t.Run("mark failure stops branch and continues siblings", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		bad := c.run(t, instance.StateQueued)
		grand := c.run(t, instance.StateQueued)
		good := c.run(t, instance.StateQueued)
		c.links.link(parent, bad)
		c.links.link(bad, grand)
		c.links.link(parent, good)
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, bad, fixtureAt)
		setInstanceUpdatedAt(c.f.instanceRepo, grand, fixtureAt)
		markErr := errors.New("mark failed")
		store.mu.Lock()
		store.markErr[bad] = markErr
		store.mu.Unlock()

		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "key"))

		assert.Equal(t, instance.StatePaused, c.stateOf(t, parent))
		assert.Equal(t, instance.StateQueued, c.stateOf(t, bad))
		assert.Equal(t, instance.StateQueued, c.stateOf(t, grand), "the failed branch is not descended")
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(bad).UpdatedAt))
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(grand).UpdatedAt))
		_, badHeld := store.holdOf(bad)
		assert.False(t, badHeld)
		_, badMarked := store.markOf(bad)
		assert.False(t, badMarked)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, good),
			"a failing branch does not stop its sibling")
		key, goodHeld := store.holdOf(good)
		assert.True(t, goodHeld)
		assert.Equal(t, "key", key)
		assert.Equal(t, 2, c.interventions.count(), "parent and good child record interventions only")
	})

	t.Run("cascade read failure stops branch and continues siblings", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		badChild := c.timerRun(t)
		badGrand := c.timerRun(t)
		goodChild := c.timerRun(t)
		c.links.link(parent, badChild)
		c.links.link(badChild, badGrand)
		c.links.link(parent, goodChild)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "key"))

		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, badChild, fixtureAt)
		setInstanceUpdatedAt(c.f.instanceRepo, badGrand, fixtureAt)
		beforeBadChild := c.f.instanceRepo.get(badChild)
		beforeBadGrand := c.f.instanceRepo.get(badGrand)
		readErr := errors.New("cascade read failed")
		store.mu.Lock()
		store.fromHeldErr[badChild] = readErr
		store.mu.Unlock()

		require.NoError(t, c.f.engine.ResumeHold(c.ctx, parent, "key"))

		assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
		assert.Equal(t, beforeBadChild, c.f.instanceRepo.get(badChild),
			"the failed read branch stays paused with its key and marker")
		assert.Equal(t, beforeBadGrand, c.f.instanceRepo.get(badGrand),
			"the failed branch is not descended even for a matching grandchild")
		assert.Equal(t, instance.StateWaiting, c.stateOf(t, goodChild),
			"a failing branch does not stop its sibling")
		_, goodHeld := store.holdOf(goodChild)
		assert.False(t, goodHeld)
		_, goodMarked := store.markOf(goodChild)
		assert.False(t, goodMarked)
	})

	t.Run("missing match continues through the branch", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		parent := c.timerRun(t)
		queuedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		mid := c.runWith(t, instance.StateQueued, func(i *instance.Instance) { i.QueuedAt = &queuedAt })
		leaf := c.runWith(t, instance.StateQueued, func(i *instance.Instance) { i.QueuedAt = &queuedAt })
		c.links.link(parent, mid)
		c.links.link(mid, leaf)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, parent, "key"))
		store.setHold(mid, "different-key")

		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, mid, fixtureAt)
		beforeMid := c.f.instanceRepo.get(mid)
		beforeHold, _ := store.holdOf(mid)

		require.NoError(t, c.f.engine.ResumeHold(c.ctx, parent, "key"))

		assert.Equal(t, instance.StateWaiting, c.stateOf(t, parent))
		assertRowUnchanged(t, c, store, mid, beforeMid, beforeHold, fixtureAt, true, instance.StateQueued)
		assert.Equal(t, instance.StateQueued, c.stateOf(t, leaf),
			"the walk continues past a non-matching paused child")
		_, leafHeld := store.holdOf(leaf)
		assert.False(t, leafHeld)
		_, leafMarked := store.markOf(leaf)
		assert.False(t, leafMarked)
	})

	t.Run("clear hold failure during repause propagates", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		run := c.timerRun(t)
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "key"))
		fixtureAt := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
		setInstanceUpdatedAt(c.f.instanceRepo, run, fixtureAt)
		clearErr := errors.New("clear failed")
		store.mu.Lock()
		store.clearErr[run] = clearErr
		store.mu.Unlock()
		beforeInterventions := c.interventions.count()
		beforePaused := len(c.f.eventBus.eventsOfType(run, "instance.paused"))

		err := c.f.engine.Pause(c.ctx, run)
		require.ErrorIs(t, err, clearErr)
		assert.Equal(t, instance.StatePaused, c.stateOf(t, run))
		key, ok := store.holdOf(run)
		assert.True(t, ok)
		assert.Equal(t, "key", key)
		assert.True(t, fixtureAt.Equal(c.f.instanceRepo.get(run).UpdatedAt))
		assert.Equal(t, beforeInterventions, c.interventions.count())
		assert.Len(t, c.f.eventBus.eventsOfType(run, "instance.paused"), beforePaused)
	})
}

func TestResumeHold_RestoresExpiredWaitEdges(t *testing.T) {
	t.Run("expired timer returns to queue", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		past := time.Now().Add(-time.Minute)
		run := c.runWith(t, instance.StateWaiting, func(i *instance.Instance) { i.WaitingUntil = &past })
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "timer-hold"))
		require.NoError(t, c.f.engine.ResumeHold(c.ctx, run, "timer-hold"))

		got := c.f.instanceRepo.get(run)
		assert.Equal(t, instance.StateQueued, got.State)
		assert.NotNil(t, got.QueuedAt)
		assert.NotNil(t, got.WaitingUntil, "waiting_until survives the re-queue")
		_, held := store.holdOf(run)
		assert.False(t, held)
	})

	t.Run("webhook received while paused returns to queue", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		token := "webhook-token-received"
		receivedAt := time.Now().Add(-time.Second)
		run := c.runWith(t, instance.StateWaiting, func(i *instance.Instance) {
			i.WebhookToken = &token
			i.WebhookReceivedAt = &receivedAt
		})
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "webhook-hold"))
		require.NoError(t, c.f.engine.ResumeHold(c.ctx, run, "webhook-hold"))

		got := c.f.instanceRepo.get(run)
		assert.Equal(t, instance.StateQueued, got.State)
		assert.NotNil(t, got.QueuedAt)
		_, held := store.holdOf(run)
		assert.False(t, held)
	})

	t.Run("expired webhook fails the run", func(t *testing.T) {
		c, store := newPauseHoldFixture(t)
		token := "webhook-token-expired"
		past := time.Now().Add(-time.Minute)
		nodeID := "webhook-node"
		run := c.runWith(t, instance.StateWaiting, func(i *instance.Instance) {
			i.WebhookToken = &token
			i.WaitingUntil = &past
			i.CurrentNodeID = &nodeID
		})
		require.NoError(t, c.f.engine.PauseHold(c.ctx, run, "webhook-hold"))
		beforeInterventions := c.interventions.count()
		require.NoError(t, c.f.engine.ResumeHold(c.ctx, run, "webhook-hold"))

		got := c.f.instanceRepo.get(run)
		assert.Equal(t, instance.StateFailed, got.State)
		require.NotNil(t, got.FailedNodeID)
		assert.Equal(t, nodeID, *got.FailedNodeID)
		_, held := store.holdOf(run)
		assert.False(t, held)
		assert.Equal(t, beforeInterventions+1, c.interventions.count(),
			"a successful restoring write that fails the run records the resume")
	})
}
