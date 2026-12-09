package engine_test

import (
	"context"
	"sync"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resumeRaceLinks schedules a competing operation at the storage boundary
// right after Resume's authorized paused read: Resume's first spawn-link read
// is CascadePausedBy. Everything else is the real SQLite repository.
type resumeRaceLinks struct {
	instance.SpawnLinkRepository
	once        sync.Once
	afterAuthRd func()
	afterClaim  func()
}

func (l *resumeRaceLinks) CascadePausedBy(ctx context.Context, id uuid.UUID) (*uuid.UUID, error) {
	if l.afterAuthRd != nil {
		l.once.Do(l.afterAuthRd)
	}
	return l.SpawnLinkRepository.CascadePausedBy(ctx, id)
}

// ClaimCascadePause lets the cascade-queued path race AFTER the marker claim,
// so the competing cancel lands between the claim and the queue restoration.
func (l *resumeRaceLinks) ClaimCascadePause(ctx context.Context, id, by uuid.UUID) (instance.State, bool, error) {
	from, claimed, err := l.SpawnLinkRepository.ClaimCascadePause(ctx, id, by)
	if l.afterClaim != nil {
		l.once.Do(l.afterClaim)
	}
	return from, claimed, err
}

// resumeRestorePath is one way a paused run can be restored. seed shapes the
// paused row; wantRestored is the state an uncontended Resume produces.
type resumeRestorePath struct {
	name         string
	seed         func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID)
	wantRestored instance.State
	// raceAfterClaim schedules the cancel after the cascade claim instead of
	// after the authorized read, so restoreFromPause's queue branch is reached.
	raceAfterClaim bool
}

func resumeRestorePaths() []resumeRestorePath {
	future := func() *time.Time { at := time.Now().Add(time.Hour); return &at }
	past := func() *time.Time { at := time.Now().Add(-time.Minute); return &at }
	token := func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
		tok, hash := "tok-"+id.String(), "hash"
		require.NoError(t, repo.SetWebhookFields(ctx, id, &tok, &hash))
	}
	pause := func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
		require.NoError(t, repo.UpdateState(ctx, id, instance.StatePaused))
	}
	return []resumeRestorePath{
		{name: "running", wantRestored: instance.StateRunning,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				pause(t, ctx, repo, id)
			}},
		{name: "timer-pending", wantRestored: instance.StateWaiting,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				require.NoError(t, repo.SetWaiting(ctx, id, future()))
				pause(t, ctx, repo, id)
			}},
		{name: "timer-expired", wantRestored: instance.StateQueued,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				require.NoError(t, repo.SetWaiting(ctx, id, past()))
				pause(t, ctx, repo, id)
			}},
		{name: "webhook-pending", wantRestored: instance.StateWaiting,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				require.NoError(t, repo.SetWaiting(ctx, id, future()))
				token(t, ctx, repo, id)
				pause(t, ctx, repo, id)
			}},
		{name: "webhook-received", wantRestored: instance.StateQueued,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				require.NoError(t, repo.SetWaiting(ctx, id, future()))
				token(t, ctx, repo, id)
				pause(t, ctx, repo, id)
				require.NoError(t, repo.SetWebhookReceived(ctx, id, time.Now()))
			}},
		{name: "webhook-expired", wantRestored: instance.StateFailed,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				require.NoError(t, repo.SetWaiting(ctx, id, past()))
				token(t, ctx, repo, id)
				pause(t, ctx, repo, id)
			}},
		{name: "cascade-queued", wantRestored: instance.StateQueued, raceAfterClaim: true,
			seed: func(t *testing.T, ctx context.Context, repo *adaptsqlite.InstanceRepo, id uuid.UUID) {
				require.NoError(t, repo.UpdateState(ctx, id, instance.StateQueued))
				ok, err := repo.MarkCascadePaused(ctx, id, uuid.New())
				require.NoError(t, err)
				require.True(t, ok)
			}},
	}
}

type resumeRaceFixture struct {
	ctx   context.Context
	repo  *adaptsqlite.InstanceRepo
	links *resumeRaceLinks
	bus   *mockEventBus
	eng   *engine.Engine
	id    uuid.UUID
}

func newResumeRaceFixture(t *testing.T, path resumeRestorePath) *resumeRaceFixture {
	t.Helper()
	ctx := context.Background()
	db, err := adaptsqlite.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, adaptsqlite.RunMigrations(db))
	repo := adaptsqlite.NewInstanceRepo(db)
	owner, err := adaptsqlite.NewUserRepo(db).GetDefaultUser(ctx)
	require.NoError(t, err)
	ctx = identity.WithIdentity(ctx, identity.Identity{UserID: owner, Role: identity.RoleUser})
	node := "n1"
	run := &instance.Instance{
		ID: uuid.New(), OwnerID: owner, WorkflowName: "resume-race", State: instance.StateRunning,
		Priority: instance.PriorityNormal, ModelPins: map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot, CurrentNodeID: &node,
	}
	require.NoError(t, repo.Create(ctx, run))
	path.seed(t, ctx, repo, run.ID)
	seeded, err := repo.Get(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, instance.StatePaused, seeded.State)

	links := &resumeRaceLinks{SpawnLinkRepository: repo}
	bus := newMockEventBus()
	eng := engine.NewEngine(nil, repo, nil, nil, nil, nil, bus, newMockQueueManager(), adaptsqlite.NewQueueRepo(db), "")
	eng.SetSpawnLinks(links)
	t.Cleanup(eng.Shutdown)
	return &resumeRaceFixture{ctx: ctx, repo: repo, links: links, bus: bus, eng: eng, id: run.ID}
}

// TestResumeCancelRace_PreservesWinningCancellation is G-17's boundary: a
// cancellation that lands after Resume's authorized paused read must survive.
// Resume refuses with ErrNotPaused, starts no walker, publishes no resume (or
// failure) event, and leaves the cancelled row exactly as cancel wrote it, on
// every restoration path.
func TestResumeCancelRace_PreservesWinningCancellation(t *testing.T) {
	for _, path := range resumeRestorePaths() {
		t.Run(path.name, func(t *testing.T) {
			f := newResumeRaceFixture(t, path)
			var winning *instance.Instance
			cancel := func() {
				require.NoError(t, f.eng.Cancel(f.ctx, f.id))
				var err error
				winning, err = f.repo.Get(f.ctx, f.id)
				require.NoError(t, err)
				require.Equal(t, instance.StateCancelled, winning.State)
			}
			if path.raceAfterClaim {
				f.links.afterClaim = cancel
			} else {
				f.links.afterAuthRd = cancel
			}

			err := f.eng.Resume(f.ctx, f.id)
			assert.ErrorIs(t, err, instance.ErrNotPaused, "a resume that lost to cancel must be refused")
			assert.Empty(t, f.eng.Walkers(), "a lost resume must not start a walker")
			f.eng.Shutdown()

			got, err := f.repo.Get(f.ctx, f.id)
			require.NoError(t, err)
			assert.Equal(t, winning, got, "a stale resume must preserve the entire winning cancelled row")
			assert.Empty(t, f.bus.eventsOfType(f.id, "instance.resumed"))
			assert.Empty(t, f.bus.eventsOfType(f.id, engine.EventTypeInstanceFailed))
		})
	}
}

// TestResumeCancelRace_UncontendedResumeRestores is the control for the race
// fixture: with no competing cancel, each seeded path restores to the state its
// wait implies, so the race assertions above are not vacuous.
func TestResumeCancelRace_UncontendedResumeRestores(t *testing.T) {
	for _, path := range resumeRestorePaths() {
		if path.wantRestored == instance.StateRunning {
			continue // a fresh walker needs a workflow; covered by the engine's resume tests
		}
		t.Run(path.name, func(t *testing.T) {
			f := newResumeRaceFixture(t, path)
			require.NoError(t, f.eng.Resume(f.ctx, f.id))
			got, err := f.repo.Get(f.ctx, f.id)
			require.NoError(t, err)
			assert.Equal(t, path.wantRestored, got.State)
			if path.wantRestored == instance.StateFailed {
				assert.NotEmpty(t, f.bus.eventsOfType(f.id, engine.EventTypeInstanceFailed))
			} else {
				assert.Len(t, f.bus.eventsOfType(f.id, "instance.resumed"), 1)
			}
		})
	}
}
