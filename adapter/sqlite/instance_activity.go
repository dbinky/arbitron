package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// latestInstanceUpdateSQL reads the activity clock: the newest write to any
// instance row. Hand-written rather than sqlc-generated because the aggregate
// must survive the empty-result-set case (over zero rows MAX returns NULL, not
// a time); keeping it here means no generated query and no migration is needed
// for one read the report owns.
//
// updated_at is stored as a fixed-width UTC RFC3339-style string (see
// timeToString and the strftime stamps the setters use), so MAX() on the TEXT
// column is chronological.
const latestInstanceUpdateSQL = `SELECT MAX(updated_at) FROM instances`

// LatestInstanceUpdate implements engine.ActivityClock. An empty instances
// table gives the zero time: the clock has never seen activity.
func (r *InstanceRepo) LatestInstanceUpdate(ctx context.Context) (time.Time, error) {
	var latest sql.NullString
	if err := r.db.QueryRowContext(ctx, latestInstanceUpdateSQL).Scan(&latest); err != nil {
		return time.Time{}, fmt.Errorf("reading latest instance update: %w", err)
	}
	at, err := nullStringToTimePtr(latest)
	if err != nil {
		return time.Time{}, fmt.Errorf("reading latest instance update: %w", err)
	}
	if at == nil {
		return time.Time{}, nil
	}
	return *at, nil
}
