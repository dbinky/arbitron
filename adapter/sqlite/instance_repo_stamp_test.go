package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInstanceRepo_StampsAtWrite pins the honest-timestamp rule for the three
// setters that touch updated_at by hand: the stamp is taken when the statement
// executes, not in Go before the write queues behind the single connection. A
// stamp taken at call time can land seconds old when the pool is busy, and the
// activity clock would then under-state how recently the server changed.
//
// Each subtest holds the one connection in an open transaction, starts the
// setter, waits until it is queued for the connection and a second boundary
// has passed since the call, records the release time, and only then lets the
// write run. A Go-side stamp from call time names an earlier second than the
// release; a stamp taken at execution cannot.
func TestInstanceRepo_StampsAtWrite(t *testing.T) {
	until := time.Now().UTC().Add(time.Hour)
	token := "webhook-token"
	hash := "webhook-secret-hash"

	cases := []struct {
		name   string
		setter func(ctx context.Context, repo *InstanceRepo, id uuid.UUID) error
	}{
		{
			name: "SetWaiting with a deadline",
			setter: func(ctx context.Context, repo *InstanceRepo, id uuid.UUID) error {
				return repo.SetWaiting(ctx, id, &until)
			},
		},
		{
			name: "SetWaiting without a deadline",
			setter: func(ctx context.Context, repo *InstanceRepo, id uuid.UUID) error {
				return repo.SetWaiting(ctx, id, nil)
			},
		},
		{
			name: "SetWebhookFields",
			setter: func(ctx context.Context, repo *InstanceRepo, id uuid.UUID) error {
				return repo.SetWebhookFields(ctx, id, &token, &hash)
			},
		},
		{
			name: "SetWebhookReceived",
			setter: func(ctx context.Context, repo *InstanceRepo, id uuid.UUID) error {
				return repo.SetWebhookReceived(ctx, id, time.Now().UTC())
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTestDB(t)
			repo := NewInstanceRepo(db.DB)
			id := seedInstance(t, db, localUserID(t), "running")
			assertStampedAtWrite(t, db, id, func(ctx context.Context) error {
				return tc.setter(ctx, repo, id)
			})
		})
	}
}

// assertStampedAtWrite runs setter while the single connection is held by an
// open transaction, so its UPDATE cannot start, then checks that the persisted
// updated_at is not earlier than the recorded release second.
func assertStampedAtWrite(t *testing.T, db testDB, id uuid.UUID, setter func(context.Context) error) {
	t.Helper()
	ctx := context.Background()

	tx, err := db.DB.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	waitBaseline := db.DB.Stats().WaitCount

	calledAt := time.Now()
	errCh := make(chan error, 1)
	go func() { errCh <- setter(ctx) }()

	// The setter is seen waiting: only then is it guaranteed to have passed its
	// own Go-side stamp (if it has one) and be blocked on the connection.
	require.Eventually(t, func() bool {
		return db.DB.Stats().WaitCount > waitBaseline
	}, 5*time.Second, 5*time.Millisecond, "the setter never queued for the connection")

	// A second boundary between the call and the release makes a call-time
	// stamp observably older than the release second.
	for !time.Now().Truncate(time.Second).After(calledAt.Truncate(time.Second)) {
		time.Sleep(time.Millisecond)
	}
	releasedAt := time.Now()

	require.NoError(t, tx.Rollback())

	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the setter did not return after the connection was released")
	}

	var stored string
	require.NoError(t, db.DB.QueryRow(`SELECT updated_at FROM instances WHERE id = ?`, uuidToString(id)).Scan(&stored))
	got, err := parseTime(stored)
	require.NoError(t, err)

	assert.False(t, got.Before(releasedAt.Truncate(time.Second)),
		"updated_at %s predates the write's release at %s: the stamp was taken before the connection was held",
		got.Format(time.RFC3339), releasedAt.Truncate(time.Second).Format(time.RFC3339))
}
