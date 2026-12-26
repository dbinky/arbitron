package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"
	"time"

	sqlitedriver "modernc.org/sqlite"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingConnector wraps the real modernc SQLite driver and records the
// statements actually executed against SQLite. The restore-key predicate is a
// storage contract, so the test observes the statement and its bound
// arguments, not a helper or a separate read.
type recordingConnector struct {
	base *sqlitedriver.Driver
	dsn  string
	rec  *sqlRecorder
}

func (c *recordingConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &recordingConn{Conn: conn, rec: c.rec}, nil
}

func (c *recordingConnector) Driver() driver.Driver { return c.base }

var _ driver.Connector = (*recordingConnector)(nil)

type recordedExec struct {
	query string
	args  []driver.NamedValue
}

type sqlRecorder struct {
	mu  sync.Mutex
	all []recordedExec
}

func (r *sqlRecorder) record(query string, args []driver.NamedValue) {
	cp := make([]driver.NamedValue, len(args))
	copy(cp, args)
	r.mu.Lock()
	r.all = append(r.all, recordedExec{query: query, args: cp})
	r.mu.Unlock()
}

func (r *sqlRecorder) reset() {
	r.mu.Lock()
	r.all = nil
	r.mu.Unlock()
}

func (r *sqlRecorder) updates() []recordedExec {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []recordedExec{}
	for _, rec := range r.all {
		if strings.Contains(strings.ToUpper(rec.query), "UPDATE INSTANCES") {
			out = append(out, rec)
		}
	}
	return out
}

type recordingConn struct {
	driver.Conn
	rec *sqlRecorder
}

func (c *recordingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.rec.record(query, args)
	execer, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return execer.ExecContext(ctx, query, args)
}

func (c *recordingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return queryer.QueryContext(ctx, query, args)
}

func (c *recordingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if bt, ok := c.Conn.(driver.ConnBeginTx); ok {
		return bt.BeginTx(ctx, opts)
	}
	return c.Conn.Begin()
}

func (c *recordingConn) CheckNamedValue(nv *driver.NamedValue) error {
	if checker, ok := c.Conn.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

func (c *recordingConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *recordingConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

var (
	_ driver.ExecerContext  = (*recordingConn)(nil)
	_ driver.QueryerContext = (*recordingConn)(nil)
	_ driver.ConnBeginTx    = (*recordingConn)(nil)
)

func newRecordingSQLite(t *testing.T) (*sql.DB, *sqlRecorder) {
	t.Helper()
	rec := &sqlRecorder{}
	connector := &recordingConnector{base: &sqlitedriver.Driver{}, dsn: ":memory:", rec: rec}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, RunMigrations(db))
	return db, rec
}

type heldRowSnapshot struct {
	State        string
	PauseHold    sql.NullString
	PausedBy     sql.NullString
	PausedFrom   sql.NullString
	QueuedAt     sql.NullString
	FailedNodeID sql.NullString
	CompletedAt  sql.NullString
	UpdatedAt    string
}

const fixtureUpdatedAt = "2001-02-03T04:05:06Z"

func heldRow(t *testing.T, db *sql.DB, id uuid.UUID) heldRowSnapshot {
	t.Helper()
	var snap heldRowSnapshot
	require.NoError(t, db.QueryRow(
		`SELECT state, pause_hold, paused_by_instance_id, paused_from_state, queued_at, failed_node_id, completed_at, updated_at
		   FROM instances WHERE id = ?`, id.String(),
	).Scan(
		&snap.State, &snap.PauseHold, &snap.PausedBy, &snap.PausedFrom,
		&snap.QueuedAt, &snap.FailedNodeID, &snap.CompletedAt, &snap.UpdatedAt,
	))
	return snap
}

func newHeldFixture(t *testing.T, db *sql.DB) uuid.UUID {
	t.Helper()
	repo := NewInstanceRepo(db)
	run := &instance.Instance{
		ID:               uuid.New(),
		OwnerID:          uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		WorkflowName:     "pause-hold-restore",
		State:            instance.StatePaused,
		Priority:         instance.PriorityNormal,
		ModelPins:        map[string]string{},
		ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}
	require.NoError(t, repo.Create(context.Background(), run))
	return run.ID
}

func setHeldFixture(t *testing.T, db *sql.DB, id uuid.UUID, key string, by *uuid.UUID, pausedFrom string) {
	t.Helper()
	var byArg any
	if by != nil {
		byArg = by.String()
	}
	var fromArg any
	if pausedFrom != "" {
		fromArg = pausedFrom
	}
	_, err := db.Exec(
		`UPDATE instances
		    SET state = 'paused',
		        pause_hold = ?,
		        paused_by_instance_id = ?,
		        paused_from_state = ?,
		        queued_at = '2025-01-02T03:04:05Z',
		        failed_node_id = 'fixture-node',
		        completed_at = NULL,
		        updated_at = ?
		  WHERE id = ?`,
		key, byArg, fromArg, fixtureUpdatedAt, id.String(),
	)
	require.NoError(t, err)
}

func testRestoreFor(target instance.State) instance.PauseRestore {
	switch target {
	case instance.StateQueued:
		return instance.PauseRestore{State: target, QueuedAt: time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)}
	case instance.StateFailed:
		return instance.PauseRestore{State: target, FailedNodeID: "restore-failed-node"}
	default:
		return instance.PauseRestore{State: target}
	}
}

// boundArgForPredicate returns the argument bound to the placeholder at the
// start of predicate in the executed statement. It deliberately walks every
// placeholder before the predicate so a key supplied out of position fails.
func boundArgForPredicate(t *testing.T, rec recordedExec, predicate string) driver.Value {
	t.Helper()
	idx := strings.Index(rec.query, predicate)
	require.NotEqual(t, -1, idx, "statement must contain %q:\n%s", predicate, rec.query)
	placeholder := strings.Count(rec.query[:idx], "?")
	require.Less(t, placeholder, len(rec.args), "statement has no bound argument for %q:\n%s", predicate, rec.query)
	return rec.args[placeholder].Value
}

func TestRestorePausedHeld_UpdateChecksKey(t *testing.T) {
	ctx := context.Background()
	targets := []instance.State{
		instance.StateRunning,
		instance.StateWaiting,
		instance.StateQueued,
		instance.StateFailed,
	}
	for _, target := range targets {
		t.Run(string(target), func(t *testing.T) {
			for _, form := range []string{"named", "cascade"} {
				t.Run(form, func(t *testing.T) {
					db, rec := newRecordingSQLite(t)
					repo := NewInstanceRepo(db)
					id := newHeldFixture(t, db)
					ancestor := uuid.New()
					var by *uuid.UUID
					if form == "cascade" {
						by = &ancestor
					}
					pausedFrom := ""
					if form == "cascade" {
						pausedFrom = string(instance.StateQueued)
					}
					setHeldFixture(t, db, id, "key-match", by, pausedFrom)

					restore := testRestoreFor(target)
					rec.reset()
					err := repo.RestorePausedHeld(ctx, id, "key-match", by, restore)
					require.NoError(t, err)

					updates := rec.updates()
					require.Len(t, updates, 1, "exactly one restoring UPDATE")
					update := updates[0]
					where := update.query[strings.Index(update.query, "WHERE"):]
					assert.Contains(t, where, "state = 'paused'", "the restore checks the paused state in its WHERE")
					assert.Contains(t, where, "pause_hold = ?", "the restore checks key equality in its WHERE")
					assert.Equal(t, "key-match", boundArgForPredicate(t, update, "pause_hold = ?"),
						"the requested key is bound to the key predicate")
					if form == "cascade" {
						assert.Contains(t, where, "paused_by_instance_id = ?", "the cascade restore checks the ancestor marker")
						assert.Equal(t, ancestor.String(), boundArgForPredicate(t, update, "paused_by_instance_id = ?"),
							"the expected ancestor is bound to the marker predicate")
					} else {
						assert.Contains(t, where, "paused_by_instance_id IS NULL", "the named restore requires no cascade marker")
					}

					after := heldRow(t, db, id)
					assert.Equal(t, string(target), after.State)
					assert.False(t, after.PauseHold.Valid, "a successful state exit clears the key")
					assert.False(t, after.PausedBy.Valid, "the cascade marker is consumed")
					assert.False(t, after.PausedFrom.Valid, "the saved state is consumed")
					assert.NotEqual(t, fixtureUpdatedAt, after.UpdatedAt)
					switch target {
					case instance.StateQueued:
						assert.True(t, after.QueuedAt.Valid)
						gotAt, err := time.Parse(time.RFC3339, after.QueuedAt.String)
						require.NoError(t, err)
						assert.True(t, restore.QueuedAt.Equal(gotAt), "the saved queue timestamp is written")
					case instance.StateFailed:
						assert.Equal(t, sql.NullString{String: "restore-failed-node", Valid: true}, after.FailedNodeID)
						assert.True(t, after.CompletedAt.Valid, "the failed-node write records completion")
					}
				})
			}
		})
	}

	t.Run("wrong key leaves row intact", func(t *testing.T) {
		for _, form := range []string{"named", "cascade"} {
			t.Run(form, func(t *testing.T) {
				db, rec := newRecordingSQLite(t)
				repo := NewInstanceRepo(db)
				id := newHeldFixture(t, db)
				ancestor := uuid.New()
				var by *uuid.UUID
				if form == "cascade" {
					by = &ancestor
				}
				setHeldFixture(t, db, id, "right-key", by, string(instance.StateQueued))
				before := heldRow(t, db, id)

				rec.reset()
				err := repo.RestorePausedHeld(ctx, id, "wrong-key", by, testRestoreFor(instance.StateQueued))
				require.ErrorIs(t, err, instance.ErrNotPaused)
				assert.NotEmpty(t, rec.updates(), "the restoring UPDATE is attempted")
				assert.Equal(t, before, heldRow(t, db, id),
					"state, key, marker, saved state, queue time and updated_at are unchanged")
			})
		}
	})

	t.Run("wrong ancestor leaves row intact", func(t *testing.T) {
		db, rec := newRecordingSQLite(t)
		repo := NewInstanceRepo(db)
		id := newHeldFixture(t, db)
		ancestor := uuid.New()
		wrong := uuid.New()
		setHeldFixture(t, db, id, "right-key", &ancestor, string(instance.StateQueued))
		before := heldRow(t, db, id)

		rec.reset()
		err := repo.RestorePausedHeld(ctx, id, "right-key", &wrong, testRestoreFor(instance.StateQueued))
		require.ErrorIs(t, err, instance.ErrNotPaused)
		require.Len(t, rec.updates(), 1)
		assert.Equal(t, before, heldRow(t, db, id),
			"state, key, marker, saved state, queue time and updated_at are unchanged")
	})
}
