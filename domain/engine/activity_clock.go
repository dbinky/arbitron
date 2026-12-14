package engine

import (
	"context"
	"time"
)

// ActivityClock reports when any instance last changed. Promotion's drain and
// the stalled-launch procedure take it as the server's activity signal: a
// quiet server (no walker, no turn, no recent write) is safe to replace.
//
// The only implementation is *sqlite.InstanceRepo, which answers with
// MAX(instances.updated_at); an empty table gives the zero time.
type ActivityClock interface {
	LatestInstanceUpdate(ctx context.Context) (time.Time, error)
}
