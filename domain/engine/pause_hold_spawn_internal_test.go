package engine

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type phTestBus struct{}

func (phTestBus) Publish(uuid.UUID, Event) {}
func (phTestBus) Subscribe(uuid.UUID) (<-chan Event, func()) {
	ch := make(chan Event)
	close(ch)
	return ch, func() {}
}
func (phTestBus) SubscribeAll() (<-chan ScopedEvent, func()) {
	ch := make(chan ScopedEvent)
	close(ch)
	return ch, func() {}
}

type phTestQueueManager struct{}

func (phTestQueueManager) Enqueue(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return false, nil
}
func (phTestQueueManager) NotifyCapacityFreed(context.Context) {}

type phTestBlockingRepo struct {
	*adaptsqlite.InstanceRepo
	beforeGet func(id uuid.UUID)
}

func (r *phTestBlockingRepo) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	if r.beforeGet != nil {
		r.beforeGet(id)
	}
	return r.InstanceRepo.Get(ctx, id)
}

type phTestTrackingStore struct {
	*adaptsqlite.InstanceRepo
	mu     sync.Mutex
	calls  []string
	onMark func(id, by uuid.UUID, key string)
}

func (s *phTestTrackingStore) record(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, name)
	return append([]string(nil), s.calls...)
}

func (s *phTestTrackingStore) callLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *phTestTrackingStore) PauseHeld(ctx context.Context, id uuid.UUID, key string) error {
	s.record("PauseHeld")
	return s.InstanceRepo.PauseHeld(ctx, id, key)
}
func (s *phTestTrackingStore) ClearPauseHold(ctx context.Context, id uuid.UUID) (bool, error) {
	s.record("ClearPauseHold")
	return s.InstanceRepo.ClearPauseHold(ctx, id)
}
func (s *phTestTrackingStore) RestorePausedHeld(ctx context.Context, id uuid.UUID, key string, by *uuid.UUID, restore instance.PauseRestore) error {
	s.record("RestorePausedHeld")
	return s.InstanceRepo.RestorePausedHeld(ctx, id, key, by, restore)
}
func (s *phTestTrackingStore) PauseHoldOf(ctx context.Context, id uuid.UUID) (*string, error) {
	s.record("PauseHoldOf")
	return s.InstanceRepo.PauseHoldOf(ctx, id)
}
func (s *phTestTrackingStore) MarkCascadePausedHeld(ctx context.Context, id, by uuid.UUID, key string) (bool, error) {
	s.record("MarkCascadePausedHeld")
	ok, err := s.InstanceRepo.MarkCascadePausedHeld(ctx, id, by, key)
	if err == nil && ok && s.onMark != nil {
		s.onMark(id, by, key)
	}
	return ok, err
}
func (s *phTestTrackingStore) CascadePauseFromHeld(ctx context.Context, id, by uuid.UUID, key string) (instance.State, bool, error) {
	s.record("CascadePauseFromHeld")
	return s.InstanceRepo.CascadePauseFromHeld(ctx, id, by, key)
}

func newInternalPauseFixture(t *testing.T) (*Engine, *adaptsqlite.InstanceRepo, *sql.DB, uuid.UUID, context.Context) {
	t.Helper()
	db, err := adaptsqlite.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, adaptsqlite.RunMigrations(db))
	repo := adaptsqlite.NewInstanceRepo(db)
	owner, err := adaptsqlite.NewUserRepo(db).GetDefaultUser(context.Background())
	require.NoError(t, err)
	eng := NewEngine(nil, repo, nil, nil, nil, nil, phTestBus{}, phTestQueueManager{}, adaptsqlite.NewQueueRepo(db), "")
	eng.SetSpawnLinks(repo)
	eng.SetPauseHoldStore(repo)
	t.Cleanup(eng.Shutdown)
	ctx := identity.WithIdentity(context.Background(), identity.Identity{
		UserID: owner, Username: "local", Role: identity.RoleAdmin, Departments: []string{"default"},
	})
	return eng, repo, db, owner, ctx
}

func seedPauseRun(t *testing.T, repo *adaptsqlite.InstanceRepo, id, owner uuid.UUID, state instance.State, parent *uuid.UUID, queuedAt, waitingUntil *time.Time) {
	t.Helper()
	run := &instance.Instance{
		ID:               id,
		OwnerID:          owner,
		WorkflowName:     "pause-hold-internal",
		State:            state,
		Priority:         instance.PriorityNormal,
		ModelPins:        map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot,
		QueuedAt:         queuedAt,
		WaitingUntil:     waitingUntil,
	}
	if parent != nil {
		p := *parent
		node := "spawn-1"
		run.ParentInstanceID = &p
		run.ParentNodeID = &node
		run.SpawnMode = instance.SpawnModeWaitForChild
		run.SpawnDepth = 1
	}
	require.NoError(t, repo.Create(context.Background(), run))
}

type phHeldRow struct {
	state     string
	hold      sql.NullString
	by        sql.NullString
	from      sql.NullString
	queuedAt  sql.NullString
	updatedAt string
}

func readPHRow(t *testing.T, db *sql.DB, id uuid.UUID) phHeldRow {
	t.Helper()
	var row phHeldRow
	require.NoError(t, db.QueryRow(
		`SELECT state, pause_hold, paused_by_instance_id, paused_from_state, queued_at, updated_at FROM instances WHERE id = ?`,
		id.String(),
	).Scan(&row.state, &row.hold, &row.by, &row.from, &row.queuedAt, &row.updatedAt))
	return row
}

func TestPauseIfParentPaused_Serialized(t *testing.T) {
	for _, pausedByAncestor := range []bool{false, true} {
		name := "parent paused directly"
		if pausedByAncestor {
			name = "parent paused by ancestor"
		}
		t.Run(name, func(t *testing.T) {
			eng, realRepo, db, owner, ctx := newInternalPauseFixture(t)
			future := time.Now().Add(time.Hour)
			parentID := uuid.New()
			childID := uuid.New()
			holderID := parentID
			if pausedByAncestor {
				holderID = uuid.New()
				seedPauseRun(t, realRepo, holderID, owner, instance.StateWaiting, nil, nil, &future)
				seedPauseRun(t, realRepo, parentID, owner, instance.StateWaiting, &holderID, nil, &future)
				require.NoError(t, eng.PauseHold(ctx, holderID, "hold-key"))
			} else {
				seedPauseRun(t, realRepo, parentID, owner, instance.StateWaiting, nil, nil, &future)
				require.NoError(t, eng.PauseHold(ctx, parentID, "hold-key"))
			}
			queuedAt := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
			seedPauseRun(t, realRepo, childID, owner, instance.StateQueued, &parentID, &queuedAt, nil)

			store := &phTestTrackingStore{InstanceRepo: realRepo}
			markEntered := make(chan struct{})
			releaseMark := make(chan struct{})
			var markOnce sync.Once
			store.onMark = func(id, by uuid.UUID, key string) {
				if id != childID {
					return
				}
				markOnce.Do(func() { close(markEntered) })
				<-releaseMark
			}
			eng.SetPauseHoldStore(store)

			parentReadBlocked := make(chan struct{})
			releaseParentRead := make(chan struct{})
			var parentReadOnce sync.Once
			wrapper := &phTestBlockingRepo{
				InstanceRepo: realRepo,
				beforeGet: func(id uuid.UUID) {
					if id != parentID {
						return
					}
					parentReadOnce.Do(func() {
						close(parentReadBlocked)
						<-releaseParentRead
					})
				},
			}
			eng.instances = wrapper

			startupDone := make(chan struct{})
			go func() {
				eng.pauseIfParentPaused(ctx, parentID, childID)
				close(startupDone)
			}()
			select {
			case <-parentReadBlocked:
			case <-time.After(5 * time.Second):
				t.Fatal("startup never blocked on the parent read")
			}

			resumeDone := make(chan error, 1)
			go func() { resumeDone <- eng.ResumeHold(ctx, holderID, "hold-key") }()
			select {
			case <-resumeDone:
				t.Fatal("resume completed while startup held the lock")
			case <-time.After(150 * time.Millisecond):
			}
			assert.Empty(t, store.callLog(), "the keyed resume cannot reach the store while startup blocks on the parent read")

			close(releaseParentRead)
			select {
			case <-markEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("startup never wrote the keyed child pause")
			}
			// The startup write succeeded while it still holds interventionMu.
			// The concurrent resume must not have reached the store yet.
			callsAtMark := store.callLog()
			assert.Equal(t, []string{"PauseHoldOf", "MarkCascadePausedHeld"}, callsAtMark,
				"the keyed resume cannot reach the store before startup releases the lock")
			select {
			case <-resumeDone:
				t.Fatal("resume completed while startup held the lock")
			case <-time.After(150 * time.Millisecond):
			}
			assert.Equal(t, callsAtMark, store.callLog(), "the resume made no store call while startup held the lock")

			written := readPHRow(t, db, childID)
			assert.Equal(t, string(instance.StatePaused), written.state)
			assert.Equal(t, sql.NullString{String: "hold-key", Valid: true}, written.hold,
				"startup writes the parent's key on the late child")
			assert.Equal(t, sql.NullString{String: holderID.String(), Valid: true}, written.by,
				"startup writes the pausing ancestor's marker (the parent itself when paused directly)")
			assert.Equal(t, sql.NullString{String: string(instance.StateQueued), Valid: true}, written.from)

			close(releaseMark)
			select {
			case <-startupDone:
			case <-time.After(5 * time.Second):
				t.Fatal("startup did not finish")
			}
			select {
			case err := <-resumeDone:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("the keyed resume did not finish after startup released the lock")
			}

			restored := readPHRow(t, db, childID)
			assert.Equal(t, string(instance.StateQueued), restored.state)
			assert.False(t, restored.hold.Valid, "the resume clears the child's key")
			assert.False(t, restored.by.Valid, "the resume consumes the child's marker")
			assert.False(t, restored.from.Valid, "the resume consumes the child's saved state")
			require.True(t, restored.queuedAt.Valid)
			gotQueuedAt, err := time.Parse(time.RFC3339, restored.queuedAt.String)
			require.NoError(t, err)
			assert.True(t, queuedAt.Equal(gotQueuedAt), "the child returns to its original queue timestamp")
		})
	}
}

type phPauseTerminalHandler struct {
	calls  atomic.Int32
	eng    *Engine
	ctx    context.Context
	target uuid.UUID
	done   chan error
}

func (h *phPauseTerminalHandler) OnTaskTerminal(context.Context, uuid.UUID) {
	h.calls.Add(1)
	select {
	case h.done <- h.eng.Pause(h.ctx, h.target):
	default:
	}
}

func TestTerminalCallbackOutsideLock(t *testing.T) {
	eng, repo, db, owner, ctx := newInternalPauseFixture(t)
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	unrelated := uuid.New()
	seedPauseRun(t, repo, unrelated, owner, instance.StateWaiting, nil, nil, &future)

	node := "hook"
	pastToken := "hold-webhook-token"
	hash := "hold-webhook-hash"
	parentID := uuid.New()
	parentNode := "group-node"
	groupRunID := uuid.New()
	taskKey := "task-1"
	groupKind := instance.GroupTaskKindWorkflow
	groupTask := &instance.Instance{
		ID:                uuid.New(),
		OwnerID:           owner,
		WorkflowName:      "hold-group-task",
		State:             instance.StatePaused,
		Priority:          instance.PriorityNormal,
		ModelPins:         map[string]string{},
		ModelPinsVersion:  instance.ModelPinsVersionSnapshot,
		CurrentNodeID:     &node,
		WaitingUntil:      &past,
		WebhookToken:      &pastToken,
		WebhookSecretHash: &hash,
		ParentInstanceID:  &parentID,
		ParentNodeID:      &parentNode,
		SpawnMode:         instance.SpawnModeGroupTask,
		SpawnDepth:        1,
		GroupRunID:        &groupRunID,
		GroupTaskKey:      &taskKey,
		GroupTaskKind:     groupKind,
	}
	nowText := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`INSERT INTO group_runs (
		id, parent_instance_id, node_id, attempt, form, completion_rule, unfinished_behavior,
		gather_mode, state, created_at, updated_at
	) VALUES (?, ?, ?, 1, 'branches', 'all_succeed', 'wait_for_remaining', 'results', 'running', ?, ?)`,
		groupRunID.String(), parentID.String(), parentNode, nowText, nowText)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO group_tasks (
		group_run_id, position, task_key, kind, child_instance_id, updated_at
	) VALUES (?, 0, ?, 'workflow', ?, ?)`,
		groupRunID.String(), taskKey, groupTask.ID.String(), nowText)
	require.NoError(t, err)
	require.NoError(t, repo.Create(context.Background(), groupTask))

	handler := &phPauseTerminalHandler{eng: eng, ctx: ctx, target: unrelated, done: make(chan error, 1)}
	eng.SetGroupTerminalHandler(handler)

	resumeDone := make(chan error, 1)
	go func() { resumeDone <- eng.Resume(ctx, groupTask.ID) }()
	select {
	case err := <-resumeDone:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Resume deadlocked while the terminal handler re-entered Pause")
	}
	select {
	case err := <-handler.done:
		require.NoError(t, err, "the group handler's Pause must succeed outside the intervention lock")
	case <-time.After(3 * time.Second):
		t.Fatal("the group terminal handler did not run its pause")
	}
	assert.Equal(t, int32(1), handler.calls.Load())
	gotTask, err := repo.Get(ctx, groupTask.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, gotTask.State)
	gotUnrelated, err := repo.Get(ctx, unrelated)
	require.NoError(t, err)
	assert.Equal(t, instance.StatePaused, gotUnrelated.State)
}

type phFailingHoldReadStore struct {
	*adaptsqlite.InstanceRepo
	err error
}

func (s phFailingHoldReadStore) PauseHoldOf(context.Context, uuid.UUID) (*string, error) {
	return nil, s.err
}

func TestPauseIfParentPaused_StoreReadFailureLeavesChildQueued(t *testing.T) {
	eng, repo, db, owner, ctx := newInternalPauseFixture(t)
	future := time.Now().Add(time.Hour)
	parentID := uuid.New()
	seedPauseRun(t, repo, parentID, owner, instance.StateWaiting, nil, nil, &future)
	require.NoError(t, eng.PauseHold(ctx, parentID, "hold-key"))

	queuedAt := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	childID := uuid.New()
	seedPauseRun(t, repo, childID, owner, instance.StateQueued, &parentID, &queuedAt, nil)
	eng.SetPauseHoldStore(phFailingHoldReadStore{
		InstanceRepo: repo,
		err:          errors.New("hold read failed"),
	})

	eng.pauseIfParentPaused(ctx, parentID, childID)

	row := readPHRow(t, db, childID)
	assert.Equal(t, string(instance.StateQueued), row.state)
	assert.False(t, row.hold.Valid, "a failing hold read writes no key")
	assert.False(t, row.by.Valid, "a failing hold read writes no cascade marker")
	assert.False(t, row.from.Valid)
	require.True(t, row.queuedAt.Valid)
	gotQueuedAt, err := time.Parse(time.RFC3339, row.queuedAt.String)
	require.NoError(t, err)
	assert.True(t, queuedAt.Equal(gotQueuedAt))
}
