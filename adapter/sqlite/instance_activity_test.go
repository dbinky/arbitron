package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stampInstance forces one row's updated_at, the column the activity clock
// reads.
func stampInstance(t *testing.T, db testDB, id uuid.UUID, at time.Time) {
	t.Helper()
	_, err := db.DB.Exec(`UPDATE instances SET updated_at = ? WHERE id = ?`, timeToString(at), uuidToString(id))
	require.NoError(t, err)
}

// TestInstanceRepo_LatestInstanceUpdate pins the activity clock: the newest
// updated_at across every instance, and the zero time when there are none.
func TestInstanceRepo_LatestInstanceUpdate(t *testing.T) {
	ctx := context.Background()

	t.Run("empty table gives the zero time", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewInstanceRepo(db.DB)

		got, err := repo.LatestInstanceUpdate(ctx)
		require.NoError(t, err)
		assert.True(t, got.IsZero(), "an empty instances table has no activity, got %v", got)
	})

	t.Run("the later of two seeded updates wins", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewInstanceRepo(db.DB)
		owner := localUserID(t)

		first := seedInstance(t, db, owner, "completed")
		second := seedInstance(t, db, owner, "completed")
		early := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
		late := early.Add(90 * time.Second)
		stampInstance(t, db, first, early)
		stampInstance(t, db, second, late)

		got, err := repo.LatestInstanceUpdate(ctx)
		require.NoError(t, err)
		assert.True(t, got.Equal(late), "want the later update %v, got %v", late, got)

		// Moving the other row past it changes the answer: the clock follows
		// the newest write, not the newest row.
		newest := late.Add(time.Minute)
		stampInstance(t, db, first, newest)
		got, err = repo.LatestInstanceUpdate(ctx)
		require.NoError(t, err)
		assert.True(t, got.Equal(newest), "want the newest update %v, got %v", newest, got)
	})

	t.Run("a closed database returns the read error", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewInstanceRepo(db.DB)
		require.NoError(t, db.DB.Close())

		got, err := repo.LatestInstanceUpdate(ctx)
		require.Error(t, err, "a failed read must not look like an idle clock")
		assert.Contains(t, err.Error(), "reading latest instance update")
		assert.True(t, got.IsZero())
	})

	t.Run("a malformed stored timestamp is an error, not silent zero", func(t *testing.T) {
		db := setupTestDB(t)
		repo := NewInstanceRepo(db.DB)
		id := seedInstance(t, db, localUserID(t), "completed")
		_, err := db.DB.Exec(`UPDATE instances SET updated_at = 'not-a-time' WHERE id = ?`, uuidToString(id))
		require.NoError(t, err)

		got, err := repo.LatestInstanceUpdate(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reading latest instance update")
		assert.True(t, got.IsZero())
	})
}
