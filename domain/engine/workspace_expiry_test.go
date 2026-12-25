package engine_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/variable"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type markCall struct {
	id         uuid.UUID
	cutoff, at time.Time
}

// recordingMarker is a WorkspaceExpiryMarker that records its calls.
type recordingMarker struct {
	mu     sync.Mutex
	calls  []markCall
	wrote  bool
	err    error
	onMark func()
}

// ExpireRunTree offers allow a tree holding just id, failed long before cutoff.
func (m *recordingMarker) ExpireRunTree(_ context.Context, id uuid.UUID, cutoff, at time.Time, allow func(instance.RunTree) bool) (bool, error) {
	ok := allow(instance.RunTree{Members: []instance.RunTreeMember{{ID: id, State: instance.StateFailed, UpdatedAt: cutoff.Add(-time.Hour)}}})
	if !ok {
		return false, nil
	}
	m.mu.Lock()
	m.calls = append(m.calls, markCall{id: id, cutoff: cutoff, at: at})
	m.mu.Unlock()
	if m.onMark != nil {
		m.onMark()
	}
	return m.wrote, m.err
}

func (m *recordingMarker) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.calls)
}

func TestSetWorkspaceExpiry_RejectsNil(t *testing.T) {
	f := newTestFixtures()
	assert.Panics(t, func() { f.engine.SetWorkspaceExpiry(nil) })
}

func TestExpireWorkspaceTree(t *testing.T) {
	ctx := context.Background()
	at := time.Now()
	cutoff := at.Add(-7 * 24 * time.Hour)

	t.Run("passes the run and both times to the marker and reports its answer", func(t *testing.T) {
		for _, wrote := range []bool{true, false} {
			f := newTestFixtures()
			m := &recordingMarker{wrote: wrote}
			f.engine.SetWorkspaceExpiry(m)
			id := uuid.New()

			got, err := f.engine.ExpireWorkspaceTree(ctx, id, cutoff, at, nil)
			require.NoError(t, err)
			assert.Equal(t, wrote, got)
			assert.Equal(t, []markCall{{id: id, cutoff: cutoff, at: at}}, m.calls)
		}
	})

	t.Run("without a marker it is an error", func(t *testing.T) {
		f := newTestFixtures()
		got, err := f.engine.ExpireWorkspaceTree(ctx, uuid.New(), cutoff, at, nil)
		require.Error(t, err)
		assert.False(t, got)
	})

	t.Run("a marker failure is returned and releases the lock", func(t *testing.T) {
		f := newTestFixtures()
		boom := errors.New("database unavailable")
		f.engine.SetWorkspaceExpiry(&recordingMarker{err: boom})
		got, err := f.engine.ExpireWorkspaceTree(ctx, uuid.New(), cutoff, at, nil)
		require.ErrorIs(t, err, boom)
		assert.False(t, got)
		assert.Empty(t, f.engine.Walkers(), "Walkers takes the same lock")
	})

	t.Run("a cancelled run whose walker has not exited is left alone", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(singleNodeWorkflow())
		started, release := make(chan struct{}), make(chan struct{})
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			close(started)
			<-release
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})
		m := &recordingMarker{wrote: true}
		f.engine.SetWorkspaceExpiry(m)

		id, _, err := f.engine.Trigger(ctx, "single-wf", nil, "normal")
		require.NoError(t, err)
		awaitSignal(t, started, "the node to start")
		require.NoError(t, f.engine.Cancel(bgAdmin(), id))

		got, err := f.engine.ExpireWorkspaceTree(ctx, id, cutoff, at, nil)
		require.NoError(t, err)
		assert.False(t, got)
		assert.Zero(t, m.callCount(), "nothing is written while a walker is live")

		other, err := f.engine.ExpireWorkspaceTree(ctx, uuid.New(), cutoff, at, nil)
		require.NoError(t, err)
		assert.True(t, other, "another run's walker does not matter")

		close(release)
		requireNoWalkersEventually(t, f.engine)
		got, err = f.engine.ExpireWorkspaceTree(ctx, id, cutoff, at, nil)
		require.NoError(t, err)
		assert.True(t, got, "the run can expire once its walker has exited")
	})

	// The failing walker is held in its exit while a retry runs to completion
	// and removes the id's current entry. Only the registrations set still
	// knows the first walker.
	t.Run("a predecessor known only by registration is left alone", func(t *testing.T) {
		f := newTestFixtures()
		f.workflowRepo.add(singleNodeWorkflow())
		var mu sync.Mutex
		runs := 0
		f.executor.onNode("A", func(context.Context, workflow.Node, *variable.VariableStore) (*engine.NodeResult, error) {
			mu.Lock()
			defer mu.Unlock()
			runs++
			if runs == 1 {
				return nil, errors.New("first attempt fails")
			}
			return &engine.NodeResult{Output: map[string]any{}}, nil
		})
		failed, release := make(chan struct{}), make(chan struct{})
		f.instanceRepo.onSetFailed = func(uuid.UUID) {
			close(failed)
			<-release
		}
		m := &recordingMarker{wrote: true}
		f.engine.SetWorkspaceExpiry(m)

		id, _, err := f.engine.Trigger(ctx, "single-wf", nil, "normal")
		require.NoError(t, err)
		awaitSignal(t, failed, "the first walker to fail")
		require.NoError(t, f.engine.Retry(bgAdmin(), id, nil))
		waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateCompleted)
		require.Eventually(t, func() bool { return len(f.engine.Walkers()) == 1 },
			5*time.Second, 5*time.Millisecond, "only the predecessor remains")

		got, err := f.engine.ExpireWorkspaceTree(ctx, id, cutoff, at, nil)
		require.NoError(t, err)
		assert.False(t, got)
		assert.Zero(t, m.callCount())

		close(release)
		requireNoWalkersEventually(t, f.engine)
	})
}

func TestRetry_ExpiredWorkspace(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	owner, viewer, id := uuid.New(), uuid.New(), uuid.New()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
	expired, current := time.Now(), "before"
	f.instanceRepo.mu.Lock()
	f.instanceRepo.instances[id].WorkspaceExpiredAt = &expired
	f.instanceRepo.instances[id].CurrentNodeID = &current // differs from the failed node
	f.instanceRepo.mu.Unlock()
	dis := newDismissalRecorder()
	require.NoError(t, dis.Dismiss(context.Background(), viewer, id))
	f.engine.SetDismissals(dis)
	before, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)

	err = f.engine.Retry(adminCtx(owner), id, map[string]any{"name": "new"})
	require.ErrorIs(t, err, instance.ErrWorkspaceExpired)
	assert.Contains(t, err.Error(), "workspace expired; use rerun")

	after, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, before, after, "nothing on the row changed")
	assert.Zero(t, dis.clearedCount(id), "dismissals are kept")
	assert.Zero(t, engine.RetryGenerationEntries(f.engine), "the retry generation did not advance")
	assert.Zero(t, f.eventBus.eventCount(id), "no event is published")
	assert.Empty(t, f.engine.Walkers())
	assert.Empty(t, f.executor.getCalls())
}

// Only a failed run is told to rerun because of its workspace; any other state
// keeps its own refusal.
func TestRetry_ExpiredWorkspaceKeepsStateRefusal(t *testing.T) {
	f := newTestFixtures()
	owner, id, now := uuid.New(), uuid.New(), time.Now()
	seedFailedRetryable(t, f, id, owner, singleNodeWorkflow(), nil)
	f.instanceRepo.mu.Lock()
	f.instanceRepo.instances[id].State = instance.StateCancelled
	f.instanceRepo.instances[id].WorkspaceExpiredAt = &now
	f.instanceRepo.mu.Unlock()

	err := f.engine.Retry(adminCtx(owner), id, nil)
	assert.ErrorIs(t, err, instance.ErrNotFailed)
	assert.NotErrorIs(t, err, instance.ErrWorkspaceExpired)
}

func TestRerun_ExpiredWorkspace(t *testing.T) {
	f := newTestFixtures()
	wf := singleNodeWorkflow()
	f.workflowRepo.add(wf)
	owner, id, expired := uuid.New(), uuid.New(), time.Now()
	seedFailedRetryable(t, f, id, owner, wf, map[string]any{"name": "old"})
	f.instanceRepo.mu.Lock()
	f.instanceRepo.instances[id].WorkspaceExpiredAt = &expired
	f.instanceRepo.mu.Unlock()

	newID, err := f.engine.Rerun(adminCtx(owner), id)
	require.NoError(t, err)
	assert.NotEqual(t, id, newID)
	rerun := waitForInstance(t, f.instanceRepo, newID, 5*time.Second, instance.StateCompleted)
	assert.Nil(t, rerun.WorkspaceExpiredAt, "the new run has its own workspace")
	source, err := f.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.NotNil(t, source.WorkspaceExpiredAt, "the mark on the source is permanent")
}

// expiryRaceFixture is an engine over a real SQLite store.
type expiryRaceFixture struct {
	ctx   context.Context
	db    *sql.DB
	repo  *adaptsqlite.InstanceRepo
	owner uuid.UUID
}

func newExpiryRaceFixture(t *testing.T) *expiryRaceFixture {
	t.Helper()
	db, err := adaptsqlite.Open(filepath.Join(t.TempDir(), "expiry.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, adaptsqlite.RunMigrations(db))
	owner, err := adaptsqlite.NewUserRepo(db).GetDefaultUser(context.Background())
	require.NoError(t, err)
	return &expiryRaceFixture{
		ctx: identity.WithIdentity(context.Background(), identity.Identity{UserID: owner, Role: identity.RoleUser}),
		db:  db, repo: adaptsqlite.NewInstanceRepo(db), owner: owner,
	}
}

// engine builds an engine over instances and marker, both backed by the
// fixture's database.
func (f *expiryRaceFixture) engine(t *testing.T, instances instance.InstanceRepository, marker instance.WorkspaceExpiryMarker) *engine.Engine {
	t.Helper()
	eng := engine.NewEngine(nil, instances, adaptsqlite.NewNodeExecutionRepo(f.db), newMockSnapshotRepo(), nil,
		map[workflow.NodeType]engine.NodeExecutor{workflow.NodeTypeScript: newMockExecutor()},
		newMockEventBus(), newMockQueueManager(), adaptsqlite.NewQueueRepo(f.db), "")
	eng.SetWorkspaceExpiry(marker)
	t.Cleanup(eng.Shutdown)
	return eng
}

// oldFailedRun stores a failed run last changed 30 days ago.
func (f *expiryRaceFixture) oldFailedRun(t *testing.T) uuid.UUID {
	t.Helper()
	node := "A"
	run := &instance.Instance{
		ID: uuid.New(), OwnerID: f.owner, WorkflowName: "single-wf", State: instance.StateRunning,
		WorkflowSnapshot: snapshotMap(t, *singleNodeWorkflow()), Variables: map[string]any{},
		Priority: instance.PriorityNormal, ModelPins: map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot, CurrentNodeID: &node,
	}
	require.NoError(t, f.repo.Create(f.ctx, run))
	require.NoError(t, f.repo.SetFailed(f.ctx, run.ID, node))
	_, err := f.db.ExecContext(f.ctx, `UPDATE instances SET updated_at = ? WHERE id = ?`,
		time.Now().UTC().Add(-30*24*time.Hour).Format(time.RFC3339), run.ID.String())
	require.NoError(t, err)
	return run.ID
}

// gatedInstances pauses a retry between its locked re-read and its first write.
type gatedInstances struct {
	instance.InstanceRepository
	beforeCursor func()
}

func (g *gatedInstances) UpdateCurrentNode(ctx context.Context, id uuid.UUID, node string) error {
	if g.beforeCursor != nil {
		g.beforeCursor()
	}
	return g.InstanceRepository.UpdateCurrentNode(ctx, id, node)
}

// gatedMarker pauses an expiry between its walker check and its write.
type gatedMarker struct {
	instance.WorkspaceExpiryMarker
	before func()
}

func (g *gatedMarker) ExpireRunTree(ctx context.Context, id uuid.UUID, cutoff, at time.Time, allow func(instance.RunTree) bool) (bool, error) {
	g.before()
	return g.WorkspaceExpiryMarker.ExpireRunTree(ctx, id, cutoff, at, allow)
}

type expiryResult struct {
	marked bool
	err    error
}

// An expiry that arrives while a retry is inside its locked section waits for
// it and then does nothing, although the row still looked expirable.
func TestRetryHoldsOffExpiry(t *testing.T) {
	f := newExpiryRaceFixture(t)
	id := f.oldFailedRun(t)
	inside, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	repo := &gatedInstances{InstanceRepository: f.repo, beforeCursor: func() {
		once.Do(func() { close(inside); <-release })
	}}
	eng := f.engine(t, repo, adaptsqlite.NewWorkspaceRetentionRepo(f.db))

	retried := make(chan error, 1)
	go func() { retried <- eng.Retry(f.ctx, id, nil) }()
	awaitSignal(t, inside, "the retry to pass its checks")

	expired := make(chan expiryResult, 1)
	go func() {
		marked, err := eng.ExpireWorkspaceTree(f.ctx, id, time.Now().Add(-7*24*time.Hour), time.Now(), nil)
		expired <- expiryResult{marked, err}
	}()
	select {
	case got := <-expired:
		t.Errorf("expiry did not wait for the retry: %+v", got)
		close(release)
		<-retried
		return
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	require.NoError(t, awaitRetry(t, retried, "the retry"))
	got := <-expired
	require.NoError(t, got.err)
	assert.False(t, got.marked)
	eng.Shutdown()
	inst, err := f.repo.Get(f.ctx, id)
	require.NoError(t, err)
	assert.Nil(t, inst.WorkspaceExpiredAt)
}

// A retry that arrives while an expiry is inside its locked section waits for
// it and then refuses, although its first read saw an unmarked run.
func TestExpiryHoldsOffRetry(t *testing.T) {
	f := newExpiryRaceFixture(t)
	id := f.oldFailedRun(t)
	inside, release := make(chan struct{}), make(chan struct{})
	eng := f.engine(t, f.repo, &gatedMarker{
		WorkspaceExpiryMarker: adaptsqlite.NewWorkspaceRetentionRepo(f.db),
		before:                func() { close(inside); <-release },
	})

	expired := make(chan expiryResult, 1)
	go func() {
		marked, err := eng.ExpireWorkspaceTree(f.ctx, id, time.Now().Add(-7*24*time.Hour), time.Now(), nil)
		expired <- expiryResult{marked, err}
	}()
	awaitSignal(t, inside, "the expiry to pass its walker check")

	retried := make(chan error, 1)
	go func() { retried <- eng.Retry(f.ctx, id, nil) }()
	select {
	case err := <-retried:
		t.Errorf("retry did not wait for the expiry: %v", err)
		close(release)
		<-expired
		return
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	got := <-expired
	require.NoError(t, got.err)
	assert.True(t, got.marked)
	assert.ErrorIs(t, awaitRetry(t, retried, "the retry"), instance.ErrWorkspaceExpired)
}

// signalledInstances reports when a run was first read.
type signalledInstances struct {
	instance.InstanceRepository
	firstRead sync.Map // map[uuid.UUID]chan struct{}, removed once closed
}

func (s *signalledInstances) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	inst, err := s.InstanceRepository.Get(ctx, id)
	if ch, ok := s.firstRead.LoadAndDelete(id); ok {
		close(ch.(chan struct{}))
	}
	return inst, err
}

// Retry reads the run once before it takes the lock, so an expiry released at
// the same instant nearly always gets there first. Every other iteration
// releases the expiry when that read is done instead, so both orders happen.
func TestRetryAndExpireRace(t *testing.T) {
	const iterations = 200
	f := newExpiryRaceFixture(t)
	repo := &signalledInstances{InstanceRepository: f.repo}
	eng := f.engine(t, repo, adaptsqlite.NewWorkspaceRetentionRepo(f.db))
	retryWins, expiryWins := 0, 0
	for i := range iterations {
		id := f.oldFailedRun(t)
		start := make(chan struct{})
		startExpiry := start
		if i%2 == 1 {
			startExpiry = make(chan struct{})
			repo.firstRead.Store(id, startExpiry)
		}
		retried, expired := make(chan error, 1), make(chan expiryResult, 1)
		go func() {
			<-start
			retried <- eng.Retry(f.ctx, id, nil)
		}()
		go func() {
			<-startExpiry
			marked, err := eng.ExpireWorkspaceTree(f.ctx, id, time.Now().Add(-7*24*time.Hour), time.Now(), nil)
			expired <- expiryResult{marked, err}
		}()
		close(start)
		retryErr, expiry := awaitRetry(t, retried, "the retry"), <-expired
		require.NoError(t, expiry.err)

		inst, err := f.repo.Get(f.ctx, id)
		require.NoError(t, err)
		if expiry.marked {
			expiryWins++
			require.ErrorIs(t, retryErr, instance.ErrWorkspaceExpired, "iteration %d: both won", i)
			require.NotNil(t, inst.WorkspaceExpiredAt)
			require.Equal(t, instance.StateFailed, inst.State)
			continue
		}
		retryWins++
		require.NoError(t, retryErr, "iteration %d: neither won", i)
		require.Nil(t, inst.WorkspaceExpiredAt)
	}
	t.Logf("retry won %d, expiry won %d of %d", retryWins, expiryWins, iterations)
	assert.Positive(t, retryWins, "the race never let the retry win")
	assert.Positive(t, expiryWins, "the race never let the expiry win")
}

// childOf makes a new old failed run the child of parent.
func (f *expiryRaceFixture) childOf(t *testing.T, parent uuid.UUID) uuid.UUID {
	t.Helper()
	id := f.oldFailedRun(t)
	_, err := f.db.ExecContext(f.ctx, `UPDATE instances SET parent_instance_id = ? WHERE id = ?`, parent.String(), id.String())
	require.NoError(t, err)
	return id
}

func (f *expiryRaceFixture) marked(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	inst, err := f.repo.Get(f.ctx, id)
	require.NoError(t, err)
	return inst.WorkspaceExpiredAt != nil
}

func expireTree(f *expiryRaceFixture, eng *engine.Engine, id uuid.UUID, turns map[uuid.UUID]bool) (bool, error) {
	return eng.ExpireWorkspaceTree(f.ctx, id, time.Now().Add(-7*24*time.Hour), time.Now(), turns)
}

// Retry reads only its own run's mark, so expiry has to mark the whole tree.
func TestExpireWorkspaceTree_RetryOfAnotherMember(t *testing.T) {
	t.Run("after the commit every member is refused", func(t *testing.T) {
		f := newExpiryRaceFixture(t)
		parent := f.oldFailedRun(t) // the engine does not care whether it has a directory
		child := f.childOf(t, parent)
		eng := f.engine(t, f.repo, adaptsqlite.NewWorkspaceRetentionRepo(f.db))

		marked, err := expireTree(f, eng, child, nil)
		require.NoError(t, err)
		require.True(t, marked)
		assert.ErrorIs(t, eng.Retry(f.ctx, parent, nil), instance.ErrWorkspaceExpired)
		assert.ErrorIs(t, eng.Retry(f.ctx, child, nil), instance.ErrWorkspaceExpired)
	})

	t.Run("a retry that gets in first keeps the whole tree unmarked", func(t *testing.T) {
		f := newExpiryRaceFixture(t)
		parent := f.oldFailedRun(t)
		child := f.childOf(t, parent)
		inside, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		repo := &gatedInstances{InstanceRepository: f.repo, beforeCursor: func() {
			once.Do(func() { close(inside); <-release })
		}}
		eng := f.engine(t, repo, adaptsqlite.NewWorkspaceRetentionRepo(f.db))
		retried := make(chan error, 1)
		go func() { retried <- eng.Retry(f.ctx, child, nil) }()
		awaitSignal(t, inside, "the retry to pass its checks")

		expired := make(chan expiryResult, 1)
		go func() {
			marked, err := expireTree(f, eng, parent, nil)
			expired <- expiryResult{marked, err}
		}()
		close(release)

		require.NoError(t, awaitRetry(t, retried, "the retry"))
		got := <-expired
		require.NoError(t, got.err)
		assert.False(t, got.marked)
		eng.Shutdown()
		assert.False(t, f.marked(t, parent))
		assert.False(t, f.marked(t, child))
	})

	t.Run("an interactive turn on any member keeps the whole tree", func(t *testing.T) {
		f := newExpiryRaceFixture(t)
		parent := f.oldFailedRun(t)
		child := f.childOf(t, parent)
		eng := f.engine(t, f.repo, adaptsqlite.NewWorkspaceRetentionRepo(f.db))
		turns := map[uuid.UUID]bool{child: true}

		marked, err := expireTree(f, eng, parent, turns)
		require.NoError(t, err)
		assert.False(t, marked)
		assert.False(t, f.marked(t, parent))
		assert.Equal(t, map[uuid.UUID]bool{child: true}, turns, "the caller's set is not changed")
	})

	t.Run("a failed write leaves no member marked", func(t *testing.T) {
		f := newExpiryRaceFixture(t)
		parent := f.oldFailedRun(t)
		child := f.childOf(t, parent)
		_, err := f.db.ExecContext(f.ctx, `CREATE TRIGGER refuse_mark BEFORE UPDATE OF workspace_expired_at ON instances
 WHEN NEW.id = '`+child.String()+`' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
		require.NoError(t, err)
		eng := f.engine(t, f.repo, adaptsqlite.NewWorkspaceRetentionRepo(f.db))

		marked, err := expireTree(f, eng, parent, nil)
		require.Error(t, err)
		assert.False(t, marked)
		assert.False(t, f.marked(t, parent), "the parent's mark is rolled back")
		assert.False(t, f.marked(t, child))
	})
}

type failingNotifier struct{ calls int }

func (n *failingNotifier) Notify(context.Context, *notification.Notification) error {
	n.calls++
	return errors.New("webhook unreachable")
}

// The live event does not depend on the external delivery succeeding.
func TestDeliverNotification_PublishesWhenExternalDeliveryFails(t *testing.T) {
	f := newTestFixtures()
	external := &failingNotifier{}
	f.engine.SetExternalNotifier(external)

	f.engine.DeliverNotification(context.Background(), &notification.Notification{
		ID: uuid.New(), Type: notification.TypeWorkspacesExpiring, Message: "warning",
	})

	assert.Equal(t, 1, external.calls)
	assert.Equal(t, 1, f.eventBus.eventCount(uuid.Nil))
}
