package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// holdRead adapts a function to queue.Hold so a case can script the hold read.
type holdRead func(context.Context) bool

func (f holdRead) Held(ctx context.Context) bool { return f(ctx) }

// clockRead adapts a function to engine.ActivityClock.
type clockRead func(context.Context) (time.Time, error)

func (f clockRead) LatestInstanceUpdate(ctx context.Context) (time.Time, error) { return f(ctx) }

// reportInputs is one case's scripted inputs. Every collaborator records that it
// ran, so a case can assert both the values and the order of the reads; the
// recorder is mutex-guarded because the concurrency case calls the reporter from
// several goroutines.
type reportInputs struct {
	mu sync.Mutex

	calls     []string
	held      bool
	nowAt     time.Time
	last      time.Time
	clockErr  error
	walkerSet []engine.WalkerInfo
	turnSet   []uuid.UUID
	cleaning  bool
}

func (in *reportInputs) record(name string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.calls = append(in.calls, name)
}

func (in *reportInputs) snapshot() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return append([]string(nil), in.calls...)
}

// reporter builds the reporter under test over these inputs and hold.
func (in *reportInputs) reporter(hold queue.Hold) *engine.HoldReporter {
	return engine.NewHoldReporter(
		hold,
		func() { in.record("barrier") },
		func() []engine.WalkerInfo { in.record("walkers"); return in.walkerSet },
		func() []uuid.UUID { in.record("turns"); return in.turnSet },
		clockRead(func(context.Context) (time.Time, error) {
			in.record("clock")
			return in.last, in.clockErr
		}),
		func() bool { return in.cleaning },
		func() time.Time { in.record("now"); return in.nowAt },
	)
}

func (in *reportInputs) hold() queue.Hold {
	return holdRead(func(context.Context) bool { in.record("hold"); return in.held })
}

// forbiddenReporter builds a reporter whose every collaborator fails the test if
// a refused report reads it: an unauthorized caller must touch nothing at all.
func forbiddenReporter(t *testing.T) *engine.HoldReporter {
	t.Helper()
	fail := func(name string) { t.Fatalf("a refused report must not call %s", name) }
	return engine.NewHoldReporter(
		holdRead(func(context.Context) bool { fail("the hold"); return true }),
		func() { fail("the barrier") },
		func() []engine.WalkerInfo { fail("the walkers"); return nil },
		func() []uuid.UUID { fail("the turns"); return nil },
		clockRead(func(context.Context) (time.Time, error) { fail("the clock"); return time.Time{}, nil }),
		func() bool { fail("the cleanup activity"); return false },
		func() time.Time { fail("the clock now"); return time.Time{} },
	)
}

// TestHoldReporter pins the maintenance report the drain and the stalled-launch
// procedure read: authorization first in the service, then hold, barrier, a
// captured now, the walker and turn samples, and the activity clock.
func TestHoldReporter(t *testing.T) {
	base := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	t.Run("no identity is unauthenticated and samples nothing", func(t *testing.T) {
		report, err := forbiddenReporter(t).Report(context.Background())

		require.ErrorIs(t, err, identity.ErrUnauthenticated)
		assert.Equal(t, engine.HoldReport{}, report, "a refused report returns nothing")
	})

	t.Run("a non-admin is forbidden and samples nothing", func(t *testing.T) {
		report, err := forbiddenReporter(t).Report(userCtx(uuid.New()))

		require.ErrorIs(t, err, identity.ErrForbidden)
		assert.Equal(t, engine.HoldReport{}, report, "a refused report returns nothing")
	})

	t.Run("no hold configured", func(t *testing.T) {
		in := &reportInputs{nowAt: base, last: base.Add(-time.Minute)}
		report, err := in.reporter(nil).Report(bgAdmin())

		require.NoError(t, err)
		assert.False(t, report.Held)
		assert.False(t, report.Configured, "an unset flag file is not a configured hold")
		assert.NotContains(t, in.snapshot(), "hold")
	})

	t.Run("held reports the hold and runs the barrier", func(t *testing.T) {
		in := &reportInputs{nowAt: base, held: true, last: base.Add(-time.Minute)}
		report, err := in.reporter(in.hold()).Report(bgAdmin())

		require.NoError(t, err)
		assert.True(t, report.Held)
		assert.True(t, report.Configured)
		assert.Contains(t, in.snapshot(), "barrier")
	})

	t.Run("a live walker is reported and keeps the server busy", func(t *testing.T) {
		id := uuid.New()
		since := base.Add(-time.Minute)
		in := &reportInputs{
			nowAt:     base,
			last:      base.Add(-time.Hour),
			walkerSet: []engine.WalkerInfo{{InstanceID: id, NodeID: "A", NodeType: "script", Since: since}},
		}
		report, err := in.reporter(in.hold()).Report(bgAdmin())

		require.NoError(t, err)
		assert.Equal(t, in.walkerSet, report.Walkers)
		assert.Empty(t, report.Turns)
		assert.False(t, report.Quiet, "a walker is activity")
	})

	t.Run("a live turn is reported and keeps the server busy", func(t *testing.T) {
		id := uuid.New()
		in := &reportInputs{nowAt: base, last: base.Add(-time.Hour), turnSet: []uuid.UUID{id}}
		report, err := in.reporter(in.hold()).Report(bgAdmin())

		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{id}, report.Turns)
		assert.Empty(t, report.Walkers)
		assert.False(t, report.Quiet, "a turn is activity")
	})

	t.Run("the quiet interval starts one second after the stored update", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			last         time.Time
			quietSeconds int64
			quiet        bool
		}{
			{"10.0s ago is not quiet", base.Add(-10 * time.Second), 9, false},
			{"10.9s ago is not quiet", base.Add(-10*time.Second - 900*time.Millisecond), 9, false},
			{"exactly 11s ago is quiet", base.Add(-11 * time.Second), 10, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				in := &reportInputs{nowAt: base, last: tc.last}
				report, err := in.reporter(in.hold()).Report(bgAdmin())

				require.NoError(t, err)
				assert.True(t, report.LastInstanceUpdate.Equal(tc.last))
				assert.Equal(t, tc.quietSeconds, report.QuietSeconds)
				assert.Equal(t, tc.quiet, report.Quiet)
			})
		}
	})

	t.Run("a future update is never quiet", func(t *testing.T) {
		in := &reportInputs{nowAt: base, last: base.Add(time.Minute)}
		report, err := in.reporter(in.hold()).Report(bgAdmin())

		require.NoError(t, err)
		assert.Zero(t, report.QuietSeconds, "quiet seconds are never negative")
		assert.False(t, report.Quiet)
	})

	t.Run("an empty table starts its quiet interval at the first empty read", func(t *testing.T) {
		in := &reportInputs{nowAt: base}
		rep := in.reporter(in.hold())

		first, err := rep.Report(bgAdmin())
		require.NoError(t, err)
		assert.True(t, first.LastInstanceUpdate.IsZero(), "an empty table has no update")
		assert.Zero(t, first.QuietSeconds)
		assert.False(t, first.Quiet)

		in.nowAt = base.Add(9 * time.Second)
		nine, err := rep.Report(bgAdmin())
		require.NoError(t, err)
		assert.EqualValues(t, 9, nine.QuietSeconds)
		assert.False(t, nine.Quiet, "under ten quiet seconds is still busy")

		in.nowAt = base.Add(10 * time.Second)
		ten, err := rep.Report(bgAdmin())
		require.NoError(t, err)
		assert.EqualValues(t, 10, ten.QuietSeconds)
		assert.True(t, ten.Quiet)
	})

	t.Run("an empty table whose clock steps backwards never goes negative", func(t *testing.T) {
		in := &reportInputs{nowAt: base}
		rep := in.reporter(in.hold())

		_, err := rep.Report(bgAdmin())
		require.NoError(t, err)

		in.nowAt = base.Add(-5 * time.Second)
		report, err := rep.Report(bgAdmin())
		require.NoError(t, err)
		assert.Zero(t, report.QuietSeconds, "a clock that steps back must not report negative quiet")
		assert.False(t, report.Quiet)
	})

	t.Run("the report always returns non-nil sample lists", func(t *testing.T) {
		in := &reportInputs{nowAt: base, last: base.Add(-time.Minute)}
		report, err := in.reporter(in.hold()).Report(bgAdmin())

		require.NoError(t, err)
		assert.NotNil(t, report.Walkers, "walkers is never nil, even with no sample")
		assert.NotNil(t, report.Turns, "turns is never nil, even with no sample")
		assert.Empty(t, report.Walkers)
		assert.Empty(t, report.Turns)
	})

	t.Run("an empty table that gains a row restarts from that row", func(t *testing.T) {
		in := &reportInputs{nowAt: base}
		rep := in.reporter(in.hold())

		_, err := rep.Report(bgAdmin())
		require.NoError(t, err)

		in.nowAt = base.Add(20 * time.Second)
		in.last = base.Add(17 * time.Second) // a write 3s before this read
		withRow, err := rep.Report(bgAdmin())
		require.NoError(t, err)
		assert.EqualValues(t, 2, withRow.QuietSeconds)

		in.nowAt = base.Add(40 * time.Second)
		in.last = time.Time{} // the table is empty again
		empty, err := rep.Report(bgAdmin())
		require.NoError(t, err)
		assert.Zero(t, empty.QuietSeconds, "a non-empty read resets the empty-table start")
		assert.False(t, empty.Quiet)
	})

	t.Run("a clock error returns no partial report", func(t *testing.T) {
		boom := errors.New("database unavailable")
		in := &reportInputs{nowAt: base, last: base.Add(-time.Hour), clockErr: boom, turnSet: []uuid.UUID{uuid.New()}}
		report, err := in.reporter(in.hold()).Report(bgAdmin())

		require.ErrorIs(t, err, boom)
		assert.Equal(t, engine.HoldReport{}, report, "a failed clock never yields a partial report")
	})

	t.Run("the reads happen in a fixed order", func(t *testing.T) {
		in := &reportInputs{
			nowAt:     base,
			held:      true,
			last:      base.Add(-time.Minute),
			walkerSet: []engine.WalkerInfo{{InstanceID: uuid.New(), Since: base}},
			turnSet:   []uuid.UUID{uuid.New()},
		}
		_, err := in.reporter(in.hold()).Report(bgAdmin())
		require.NoError(t, err)
		assert.Equal(t,
			[]string{"hold", "barrier", "now", "walkers", "turns", "clock"},
			in.snapshot())
	})

	t.Run("a clear hold reads no barrier", func(t *testing.T) {
		in := &reportInputs{nowAt: base, last: base.Add(-time.Minute)}
		_, err := in.reporter(in.hold()).Report(bgAdmin())
		require.NoError(t, err)
		assert.Equal(t, []string{"hold", "now", "walkers", "turns", "clock"}, in.snapshot())
	})

	t.Run("a stall after the samples only under-states quiet", func(t *testing.T) {
		// A recent update: not quiet at the captured now, quiet 11s later.
		in := &reportInputs{nowAt: base, last: base.Add(-5 * time.Second)}
		rep := engine.NewHoldReporter(
			in.hold(),
			func() { t.Fatal("a clear hold must not run the barrier") },
			func() []engine.WalkerInfo {
				in.record("walkers")
				in.nowAt = in.nowAt.Add(11 * time.Second) // the report stalls after its samples
				return nil
			},
			func() []uuid.UUID { in.record("turns"); return nil },
			clockRead(func(context.Context) (time.Time, error) { in.record("clock"); return in.last, nil }),
			func() bool { return false },
			func() time.Time { in.record("now"); return in.nowAt },
		)

		report, err := rep.Report(bgAdmin())

		require.NoError(t, err)
		assert.EqualValues(t, 4, report.QuietSeconds, "quiet is measured from the captured now")
		assert.False(t, report.Quiet, "the stall must not turn a busy server quiet")
	})

	t.Run("concurrent reports are race-free", func(t *testing.T) {
		in := &reportInputs{nowAt: base} // an empty table: the empty-table start is shared
		rep := in.reporter(in.hold())
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				report, err := rep.Report(bgAdmin())
				if err == nil && report.QuietSeconds != 0 {
					err = errors.New("the first empty read is the quiet start")
				}
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
	})
}

// A workspace deletion has no walker, turn or instance write; only the cleanup
// sample keeps the report from calling the server quiet.
func TestHoldReporter_CleanupInFlightIsNotQuiet(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	in := &reportInputs{held: true, nowAt: now, last: now.Add(-time.Hour), cleaning: true}
	rep := in.reporter(in.hold())
	ctx := identity.WithIdentity(context.Background(), identity.Identity{UserID: uuid.New(), Role: identity.RoleAdmin})

	report, err := rep.Report(ctx)
	require.NoError(t, err)
	assert.False(t, report.Quiet)

	in.cleaning = false
	report, err = rep.Report(ctx)
	require.NoError(t, err)
	assert.True(t, report.Quiet)
}
