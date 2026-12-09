package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/arbitron/arbitron/adapter/sqlite/generated"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// QueueRepo implements instance.QueueRepository backed by SQLite.
type QueueRepo struct {
	db      *sql.DB
	queries *generated.Queries
}

// NewQueueRepo creates a QueueRepo using the given database connection.
func NewQueueRepo(db *sql.DB) *QueueRepo {
	return &QueueRepo{
		db:      db,
		queries: generated.New(db),
	}
}

func (r *QueueRepo) CountRunning(ctx context.Context) (int, error) {
	count, err := r.queries.CountRunning(ctx)
	if err != nil {
		return 0, fmt.Errorf("counting running instances: %w", err)
	}
	return int(count), nil
}

func (r *QueueRepo) CountRunningByOwner(ctx context.Context, ownerID uuid.UUID) (int, error) {
	count, err := r.queries.CountRunningByOwner(ctx, uuidToString(ownerID))
	if err != nil {
		return 0, fmt.Errorf("counting running instances by owner: %w", err)
	}
	return int(count), nil
}

func (r *QueueRepo) CountQueued(ctx context.Context) (int, error) {
	count, err := r.queries.CountQueued(ctx)
	if err != nil {
		return 0, fmt.Errorf("counting queued instances: %w", err)
	}
	return int(count), nil
}

func (r *QueueRepo) CountWaiting(ctx context.Context) (int, error) {
	count, err := r.queries.CountWaiting(ctx)
	if err != nil {
		return 0, fmt.Errorf("counting waiting instances: %w", err)
	}
	return int(count), nil
}

// These three queue projections use the shared full-row column list so depth
// and group-task links cannot be silently dropped by stale generated queries.
// Keep predicates and ordering in lockstep with queries/queue.sql.
const nextEligibleWithLinkSQL = `SELECT ` + instanceColumnsWithLink + ` FROM instances i
WHERE i.state = 'queued'
  AND (?1 = 0 OR (SELECT COUNT(*) FROM instances WHERE state = 'running') < ?1)
  AND (?2 = 0 OR (SELECT COUNT(*) FROM instances WHERE state = 'running' AND owner_id = i.owner_id) < ?2)
ORDER BY
  CASE i.priority
    WHEN 'high' THEN 1
    WHEN 'normal' THEN 2
    WHEN 'low' THEN 3
  END,
  i.queued_at ASC
LIMIT 1`

const listWaitingWithTimerWithLinkSQL = `SELECT ` + instanceColumnsWithLink +
	` FROM instances WHERE state = 'waiting' AND waiting_until IS NOT NULL AND webhook_token IS NULL`

const listWaitingWithWebhookWithLinkSQL = `SELECT ` + instanceColumnsWithLink +
	` FROM instances WHERE state = 'waiting' AND webhook_token IS NOT NULL`

func (r *QueueRepo) NextEligible(ctx context.Context, globalCap int, perUserCap int) (*instance.Instance, error) {
	row := r.db.QueryRowContext(ctx, nextEligibleWithLinkSQL, int64(globalCap), int64(perUserCap))
	inst, raw, err := scanInstanceRowWithLink(row)
	if err != nil && raw.ID == "" {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("getting next eligible instance: %w", err)
	}
	// A corrupt pin record is reported, not written: the queue manager has the
	// engine fail it through the complete terminal path, then asks again, so
	// one bad run cannot wedge the queue.
	if pinRecordCorrupt(raw) != nil {
		id, perr := parseUUID(raw.ID)
		if perr != nil {
			return nil, fmt.Errorf("getting next eligible instance: %w", perr)
		}
		return nil, &instance.CorruptPinsError{IDs: []uuid.UUID{id}}
	}
	if err != nil {
		return nil, fmt.Errorf("getting next eligible instance: %w", err)
	}
	return inst, nil
}

func (r *QueueRepo) SetQueued(ctx context.Context, id uuid.UUID, queuedAt time.Time) error {
	err := r.queries.SetQueued(ctx, generated.SetQueuedParams{
		ID:       uuidToString(id),
		QueuedAt: stringToNullString(timeToString(queuedAt)),
	})
	if err != nil {
		return fmt.Errorf("setting instance queued: %w", err)
	}
	return nil
}

// SetQueuedIfWaiting implements instance.QueueRepository.
//
// The `state = 'waiting'` predicate is the whole point: it makes the re-queue
// atomic against the spawn executor's competing claim on the same row, so a
// parent cannot end up queued while a run goroutine is already executing it.
// Hand-written (not sqlc-generated) because the generated SetQueued is :exec and
// discards the row count this needs.
func (r *QueueRepo) SetQueuedIfWaiting(ctx context.Context, id uuid.UUID, queuedAt time.Time) (bool, error) {
	const q = `UPDATE instances
  SET state = 'queued', queued_at = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ')
  WHERE id = ? AND state = 'waiting'`
	res, err := r.db.ExecContext(ctx, q, stringToNullString(timeToString(queuedAt)), uuidToString(id))
	if err != nil {
		return false, fmt.Errorf("re-queueing waiting instance: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("re-queueing waiting instance: %w", err)
	}
	return n > 0, nil
}

// SetQueuedIfWaitingAtNode implements instance.NodeAddressedWaker.
//
// It is SetQueuedIfWaiting with the node conjunct ClaimWaitingParent already
// uses: the parent is re-queued ONLY IF it is still `waiting` AND its
// current node is nodeID. A group coordinator waking "the parent waiting at
// group node G" must not re-queue a parent that has since moved on and is
// waiting somewhere else (a later spawn or group node, a timer, a webhook) —
// that parent would resume at the wrong node. Because the predicate also
// requires `waiting`, a cancelled, failed or completed parent is never
// resurrected, and the same ONE conditional UPDATE makes this wake mutually
// exclusive with the executor's ClaimWaitingParent on the same row.
//
// A false return is the normal "somebody else moved it / it is not waiting
// here" outcome, not an error. An empty nodeID is refused: no waiting parent
// can legitimately be addressed by it, and silently matching nothing would
// hide a caller bug.
func (r *QueueRepo) SetQueuedIfWaitingAtNode(ctx context.Context, id uuid.UUID, nodeID string, queuedAt time.Time) (bool, error) {
	if nodeID == "" {
		return false, fmt.Errorf("re-queueing waiting instance %s: node id is required", id)
	}
	const q = `UPDATE instances
  SET state = 'queued', queued_at = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ')
  WHERE id = ? AND state = 'waiting' AND current_node_id = ?`
	res, err := r.db.ExecContext(ctx, q, stringToNullString(timeToString(queuedAt)), uuidToString(id), nodeID)
	if err != nil {
		return false, fmt.Errorf("re-queueing instance %s waiting at node %q: %w", id, nodeID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("re-queueing instance %s waiting at node %q: %w", id, nodeID, err)
	}
	return n > 0, nil
}

// CompleteInteractiveWaitAtNode implements instance.InteractiveWaitCompleter.
//
// In ONE transaction it stores the run's variables and re-queues it (the
// interactive session's UpdateVariables + UpdateState(queued) as a single
// conditional UPDATE) and persists the session's node execution, so the
// conversation/output and the run's continuation either both land or neither
// does. A run an operator cancelled or paused (or that has otherwise left
// nodeID) while a turn streamed keeps its state, variables, conversation and
// output: the guard refuses (false) before anything else is written, and a
// failed node-execution write rolls the run update back. queued_at is left as
// is, exactly as the unconditional pair did.
func (r *QueueRepo) CompleteInteractiveWaitAtNode(ctx context.Context, id uuid.UUID, nodeID string, variables map[string]any, exec *instance.NodeExecution) (bool, error) {
	if err := checkInteractiveTurn(id, nodeID, exec); err != nil {
		return false, fmt.Errorf("completing interactive wait of %s: %w", id, err)
	}
	varsJSON, err := toJSONString(variables)
	if err != nil {
		return false, fmt.Errorf("completing interactive wait of %s: marshalling variables: %w", id, err)
	}
	return r.guardedInteractiveWrite(ctx, id, nodeID, exec, `UPDATE instances
  SET variables = ?, state = 'queued', updated_at = strftime('%Y-%m-%dT%H:%M:%SZ')
  WHERE id = ? AND state = 'waiting' AND current_node_id = ?`, varsJSON, uuidToString(id), nodeID)
}

// PersistInteractiveTurnAtNode implements instance.InteractiveWaitCompleter for
// a reply that does not complete the session: the node execution is written
// only while the run is waiting, or paused, at nodeID, atomically with that
// check. A pause lets an in-flight turn finish and record its reply (owner
// decision G-37); a cancelled run, or one that left nodeID, is refused.
func (r *QueueRepo) PersistInteractiveTurnAtNode(ctx context.Context, id uuid.UUID, nodeID string, exec *instance.NodeExecution) (bool, error) {
	if err := checkInteractiveTurn(id, nodeID, exec); err != nil {
		return false, fmt.Errorf("persisting interactive turn of %s: %w", id, err)
	}
	// A no-op UPDATE takes the write lock and evaluates the guard in the same
	// statement, leaving the run row's content (including updated_at) as is.
	return r.guardedInteractiveWrite(ctx, id, nodeID, exec, `UPDATE instances
  SET updated_at = updated_at
  WHERE id = ? AND state IN ('waiting', 'paused') AND current_node_id = ?`, uuidToString(id), nodeID)
}

func checkInteractiveTurn(id uuid.UUID, nodeID string, exec *instance.NodeExecution) error {
	switch {
	case nodeID == "":
		return errors.New("node id is required")
	case exec == nil:
		return errors.New("node execution is required")
	case exec.InstanceID != id || exec.NodeID != nodeID:
		return fmt.Errorf("node execution %s belongs to instance %s node %q, not instance %s node %q", exec.ID, exec.InstanceID, exec.NodeID, id, nodeID)
	}
	return nil
}

// guardedInteractiveWrite runs guard (the run-row UPDATE whose WHERE clause is
// the "still waiting at nodeID" predicate) and then writes exec, in one
// transaction. Nothing is committed unless the guard matched AND the node
// execution was written.
func (r *QueueRepo) guardedInteractiveWrite(ctx context.Context, id uuid.UUID, nodeID string, exec *instance.NodeExecution, guard string, args ...any) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("interactive turn of %s at node %q: begin: %w", id, nodeID, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after a successful Commit

	res, err := tx.ExecContext(ctx, guard, args...)
	if err != nil {
		return false, fmt.Errorf("interactive turn of %s at node %q: %w", id, nodeID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("interactive turn of %s at node %q: %w", id, nodeID, err)
	}
	if n == 0 {
		return false, nil
	}
	if err := updateNodeExecutionIn(ctx, tx, exec); err != nil {
		return false, fmt.Errorf("interactive turn of %s at node %q: %w", id, nodeID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("interactive turn of %s at node %q: commit: %w", id, nodeID, err)
	}
	return true, nil
}

// ListWaitingWithTimer returns the healthy rows plus an
// *instance.CorruptPinsError when any row's pin record is corrupt.
func (r *QueueRepo) ListWaitingWithTimer(ctx context.Context) ([]instance.Instance, error) {
	return executionList(ctx, r.db, listWaitingWithTimerWithLinkSQL, "listing waiting instances with timer")
}

// ListWaitingWithWebhook returns the healthy rows plus an
// *instance.CorruptPinsError when any row's pin record is corrupt.
func (r *QueueRepo) ListWaitingWithWebhook(ctx context.Context) ([]instance.Instance, error) {
	return executionList(ctx, r.db, listWaitingWithWebhookWithLinkSQL, "listing waiting instances with webhook")
}

// executionList runs an execution read, keeping the healthy rows alongside a
// corrupt-pin report and wrapping every other failure.
func executionList(ctx context.Context, db *sql.DB, q, what string) ([]instance.Instance, error) {
	instances, err := queryExecutionInstancesWithLink(ctx, db, q)
	var corrupt *instance.CorruptPinsError
	if errors.As(err, &corrupt) {
		return instances, corrupt
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return instances, nil
}

// ListQueued returns all currently-queued instances ordered by priority
// (high → normal → low) then QueuedAt FIFO within a priority — the same
// ordering NextEligible uses. An empty queue returns an empty slice.
func (r *QueueRepo) ListQueued(ctx context.Context) ([]instance.Instance, error) {
	rows, err := r.queries.ListQueued(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing queued instances: %w", err)
	}
	return executionInstances(ctx, r.db, rows)
}
