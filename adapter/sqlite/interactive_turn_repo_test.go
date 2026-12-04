package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ instance.InteractiveTurnRepository = (*InteractiveTurnRepo)(nil)

func newTurnRepo(t *testing.T) (*InteractiveTurnRepo, testDB) {
	t.Helper()
	db := setupTestDB(t)
	return NewInteractiveTurnRepo(db.DB), db
}

func pendingTurn(instanceID uuid.UUID, created time.Time) *instance.InteractiveTurn {
	return &instance.InteractiveTurn{
		ID:              uuid.New(),
		InstanceID:      instanceID,
		NodeID:          "talk",
		NodeExecutionID: uuid.New(),
		Status:          instance.TurnPending,
		CreatedAt:       created,
	}
}

func secondNow() time.Time { return time.Now().UTC().Truncate(time.Second) }

func TestInteractiveTurnsMigration_TableExists(t *testing.T) {
	db := setupTestDB(t)
	var n int
	require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM interactive_turns`).Scan(&n))
	assert.Zero(t, n)
	var applied int
	require.NoError(t, db.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = 41`).Scan(&applied))
	assert.Equal(t, 1, applied)
}

func TestInteractiveTurnRepo_CreateThenGetPending(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	now := secondNow()
	turn := pendingTurn(inst, now)

	require.NoError(t, repo.Create(ctx, turn))

	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, turn.ID, got.ID)
	assert.Equal(t, inst, got.InstanceID)
	assert.Equal(t, "talk", got.NodeID)
	assert.Equal(t, turn.NodeExecutionID, got.NodeExecutionID)
	assert.Equal(t, instance.TurnPending, got.Status)
	assert.Nil(t, got.Reply)
	assert.False(t, got.SessionCompleted)
	assert.Nil(t, got.Output)
	assert.Empty(t, got.ErrorCode)
	assert.Empty(t, got.ErrorMessage)
	assert.True(t, now.Equal(got.CreatedAt))
	assert.Nil(t, got.CompletedAt)
}

func TestInteractiveTurnRepo_CreateRejectsNonPending(t *testing.T) {
	repo, db := newTurnRepo(t)
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	turn.Status = instance.TurnCompleted
	err := repo.Create(context.Background(), turn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `status must be "pending"`)
}

func TestInteractiveTurnRepo_CreateRejectsUnknownInstance(t *testing.T) {
	repo, _ := newTurnRepo(t)
	err := repo.Create(context.Background(), pendingTurn(uuid.New(), secondNow()))
	require.Error(t, err, "the instance foreign key must reject an orphan turn")
}

func TestInteractiveTurnRepo_CompleteRoundTrip(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))

	reply := "Sure, I can help."
	done := secondNow().Add(time.Second)
	turn.Status = instance.TurnCompleted
	turn.Reply = &reply
	turn.SessionCompleted = true
	turn.Output = map[string]any{"summary": "done"}
	turn.CompletedAt = &done
	require.NoError(t, repo.Complete(ctx, turn))

	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnCompleted, got.Status)
	require.NotNil(t, got.Reply)
	assert.Equal(t, reply, *got.Reply)
	assert.True(t, got.SessionCompleted)
	assert.Equal(t, map[string]any{"summary": "done"}, got.Output)
	require.NotNil(t, got.CompletedAt)
	assert.True(t, done.Equal(*got.CompletedAt))
	assert.Empty(t, got.ErrorCode)
}

func TestInteractiveTurnRepo_CompleteRequiresCompletedAt(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))
	turn.CompletedAt = nil
	require.Error(t, repo.Complete(ctx, turn))
	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, got.Status)
}

func TestInteractiveTurnRepo_FailRoundTrip(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))

	at := secondNow().Add(2 * time.Second)
	require.NoError(t, repo.Fail(ctx, turn.ID, "UPSTREAM_ERROR", "An error occurred processing your request", at))

	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnFailed, got.Status)
	assert.Equal(t, "UPSTREAM_ERROR", got.ErrorCode)
	assert.Equal(t, "An error occurred processing your request", got.ErrorMessage)
	assert.Nil(t, got.Reply)
	require.NotNil(t, got.CompletedAt)
	assert.True(t, at.Equal(*got.CompletedAt))
}

func TestInteractiveTurnRepo_FailRequiresCode(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))
	require.Error(t, repo.Fail(ctx, turn.ID, "", "no code", secondNow()))
}

func TestInteractiveTurnRepo_GetUnknownIsTurnNotFound(t *testing.T) {
	repo, db := newTurnRepo(t)
	inst := seedInstance(t, db, localUserID(t), "waiting")
	_, err := repo.Get(context.Background(), inst, uuid.New())
	assert.ErrorIs(t, err, instance.ErrTurnNotFound)
}

func TestInteractiveTurnRepo_GetRequiresMatchingInstance(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	owner := localUserID(t)
	a := seedInstance(t, db, owner, "waiting")
	b := seedInstance(t, db, owner, "waiting")
	turn := pendingTurn(a, secondNow())
	require.NoError(t, repo.Create(ctx, turn))

	_, err := repo.Get(ctx, b, turn.ID)
	assert.ErrorIs(t, err, instance.ErrTurnNotFound, "a turn id must not be readable under another instance")
}

func TestInteractiveTurnRepo_OutcomeIsWriteOnce(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))

	first := "first reply"
	done := secondNow()
	turn.Status = instance.TurnCompleted
	turn.Reply = &first
	turn.CompletedAt = &done
	require.NoError(t, repo.Complete(ctx, turn))

	second := "second reply"
	again := *turn
	again.Reply = &second
	err := repo.Complete(ctx, &again)
	assert.ErrorIs(t, err, instance.ErrTurnNotFound, "a finished turn cannot be completed again")
	err = repo.Fail(ctx, turn.ID, "INTERNAL_ERROR", "late failure", secondNow())
	assert.ErrorIs(t, err, instance.ErrTurnNotFound, "a finished turn cannot be failed")

	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnCompleted, got.Status)
	assert.Equal(t, first, *got.Reply)
	assert.Empty(t, got.ErrorCode)
}

func TestInteractiveTurnRepo_FailedOutcomeIsWriteOnce(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))
	at := secondNow()
	require.NoError(t, repo.Fail(ctx, turn.ID, "UPSTREAM_ERROR", "original failure", at))

	reply := "late reply"
	turn.Reply, turn.CompletedAt = &reply, &at
	assert.ErrorIs(t, repo.Complete(ctx, turn), instance.ErrTurnNotFound)
	assert.ErrorIs(t, repo.Fail(ctx, turn.ID, "INTERNAL_ERROR", "replacement", at.Add(time.Second)), instance.ErrTurnNotFound)
	n, err := repo.FailPending(ctx, "TURN_INTERRUPTED", "replacement", at.Add(time.Second))
	require.NoError(t, err)
	assert.Zero(t, n)
	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnFailed, got.Status)
	assert.Equal(t, "UPSTREAM_ERROR", got.ErrorCode)
	assert.Equal(t, "original failure", got.ErrorMessage)
	assert.Nil(t, got.Reply)
	require.NotNil(t, got.CompletedAt)
	assert.True(t, at.Equal(*got.CompletedAt))
}

func TestInteractiveTurnRepo_CompleteUnderWrongInstanceIsRejected(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	owner := localUserID(t)
	a := seedInstance(t, db, owner, "waiting")
	b := seedInstance(t, db, owner, "waiting")
	turn := pendingTurn(a, secondNow())
	require.NoError(t, repo.Create(ctx, turn))

	reply := "x"
	done := secondNow()
	wrong := *turn
	wrong.InstanceID = b
	wrong.Reply = &reply
	wrong.CompletedAt = &done
	assert.ErrorIs(t, repo.Complete(ctx, &wrong), instance.ErrTurnNotFound)
	got, err := repo.Get(ctx, a, turn.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnPending, got.Status)
}

func TestInteractiveTurnRepo_FailUnknownIsTurnNotFound(t *testing.T) {
	repo, _ := newTurnRepo(t)
	err := repo.Fail(context.Background(), uuid.New(), "INTERNAL_ERROR", "x", secondNow())
	assert.True(t, errors.Is(err, instance.ErrTurnNotFound))
}

func TestInteractiveTurnRepo_FailPendingTouchesOnlyPending(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	p1 := pendingTurn(inst, secondNow())
	p2 := pendingTurn(inst, secondNow())
	done := pendingTurn(inst, secondNow())
	for _, tr := range []*instance.InteractiveTurn{p1, p2, done} {
		require.NoError(t, repo.Create(ctx, tr))
	}
	reply := "kept"
	at := secondNow()
	done.Status = instance.TurnCompleted
	done.Reply = &reply
	done.CompletedAt = &at
	require.NoError(t, repo.Complete(ctx, done))

	n, err := repo.FailPending(ctx, "TURN_INTERRUPTED", "interrupted", secondNow())
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	for _, id := range []uuid.UUID{p1.ID, p2.ID} {
		got, err := repo.Get(ctx, inst, id)
		require.NoError(t, err)
		assert.Equal(t, instance.TurnFailed, got.Status)
		assert.Equal(t, "TURN_INTERRUPTED", got.ErrorCode)
		assert.Equal(t, "interrupted", got.ErrorMessage)
		assert.NotNil(t, got.CompletedAt)
	}
	got, err := repo.Get(ctx, inst, done.ID)
	require.NoError(t, err)
	assert.Equal(t, instance.TurnCompleted, got.Status)
	assert.Equal(t, "kept", *got.Reply)

	n, err = repo.FailPending(ctx, "TURN_INTERRUPTED", "interrupted", secondNow())
	require.NoError(t, err)
	assert.Zero(t, n, "a second recovery pass finds nothing pending")
}

func TestInteractiveTurnRepo_DeleteFinishedBeforeKeepsPendingAndRecent(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	now := secondNow()
	old := now.Add(-8 * 24 * time.Hour)
	recent := now.Add(-1 * 24 * time.Hour)

	oldDone := pendingTurn(inst, old)
	oldFailed := pendingTurn(inst, old)
	recentDone := pendingTurn(inst, recent)
	oldPending := pendingTurn(inst, old)
	for _, tr := range []*instance.InteractiveTurn{oldDone, oldFailed, recentDone, oldPending} {
		require.NoError(t, repo.Create(ctx, tr))
	}
	r := "r"
	oldDone.Reply, oldDone.CompletedAt = &r, &old
	require.NoError(t, repo.Complete(ctx, oldDone))
	require.NoError(t, repo.Fail(ctx, oldFailed.ID, "UPSTREAM_ERROR", "x", old))
	recentDone.Reply, recentDone.CompletedAt = &r, &recent
	require.NoError(t, repo.Complete(ctx, recentDone))

	n, err := repo.DeleteFinishedBefore(ctx, now.Add(-7*24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	_, err = repo.Get(ctx, inst, oldDone.ID)
	assert.ErrorIs(t, err, instance.ErrTurnNotFound)
	_, err = repo.Get(ctx, inst, oldFailed.ID)
	assert.ErrorIs(t, err, instance.ErrTurnNotFound)
	_, err = repo.Get(ctx, inst, recentDone.ID)
	assert.NoError(t, err, "a turn finished after the cutoff is retained")
	got, err := repo.Get(ctx, inst, oldPending.ID)
	require.NoError(t, err, "a pending turn is never deleted by retention")
	assert.Equal(t, instance.TurnPending, got.Status)
}

func TestInteractiveTurnRepo_DeleteFinishedBeforeRetainsExactCutoff(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	cutoff := secondNow()
	for _, failed := range []bool{false, true} {
		turn := pendingTurn(inst, cutoff.Add(-time.Hour))
		require.NoError(t, repo.Create(ctx, turn))
		if failed {
			require.NoError(t, repo.Fail(ctx, turn.ID, "UPSTREAM_ERROR", "kept", cutoff))
		} else {
			turn.CompletedAt = &cutoff
			require.NoError(t, repo.Complete(ctx, turn))
		}
		n, err := repo.DeleteFinishedBefore(ctx, cutoff)
		require.NoError(t, err)
		assert.Zero(t, n)
		_, err = repo.Get(ctx, inst, turn.ID)
		require.NoError(t, err, "finished exactly at cutoff is not strictly before cutoff")
	}
}

func TestInteractiveTurnRepo_ClosedDatabaseReturnsError(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	at := secondNow()
	turn := pendingTurn(inst, at)
	require.NoError(t, repo.Create(ctx, turn))
	got, err := repo.Get(ctx, inst, turn.ID)
	require.NoError(t, err)
	require.Equal(t, turn, got, "prove this independently opened database works before closing it")
	require.NoError(t, db.DB.Close())

	checkError := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		assert.NotErrorIs(t, err, instance.ErrTurnNotFound, "storage unavailable is not a missing turn")
		assert.Contains(t, err.Error(), "database is closed")
	}
	t.Run("Create", func(t *testing.T) {
		checkError(t, repo.Create(ctx, pendingTurn(inst, at)))
	})
	t.Run("Get", func(t *testing.T) {
		got, err := repo.Get(ctx, inst, turn.ID)
		checkError(t, err)
		assert.Nil(t, got, "no fabricated turn result on database failure")
	})
	t.Run("Complete", func(t *testing.T) {
		reply := "reply"
		turn.Reply, turn.CompletedAt = &reply, &at
		turn.Output = map[string]any{"summary": "done"}
		checkError(t, repo.Complete(ctx, turn))
	})
	t.Run("Fail", func(t *testing.T) {
		checkError(t, repo.Fail(ctx, turn.ID, "UPSTREAM_ERROR", "failed", at))
	})
	t.Run("FailPending", func(t *testing.T) {
		n, err := repo.FailPending(ctx, "TURN_INTERRUPTED", "interrupted", at)
		checkError(t, err)
		assert.Zero(t, n, "no claimed recovery writes on database failure")
	})
	t.Run("DeleteFinishedBefore", func(t *testing.T) {
		n, err := repo.DeleteFinishedBefore(ctx, at)
		checkError(t, err)
		assert.Zero(t, n, "no claimed retention deletes on database failure")
	})
}

func TestInteractiveTurnRepo_CascadesWithInstance(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	inst := seedInstance(t, db, localUserID(t), "waiting")
	turn := pendingTurn(inst, secondNow())
	require.NoError(t, repo.Create(ctx, turn))

	_, err := db.DB.Exec(`DELETE FROM instances WHERE id = ?`, uuidToString(inst))
	require.NoError(t, err)
	_, err = repo.Get(ctx, inst, turn.ID)
	assert.ErrorIs(t, err, instance.ErrTurnNotFound)
}
