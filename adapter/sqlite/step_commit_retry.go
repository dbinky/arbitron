package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/arbitron/arbitron/adapter/sqlite/generated"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

var _ engine.RetryProgressStore = (*StepCommitRepo)(nil)

// LoadRetryProgress returns the persisted retry position of an invocation;
// an invocation with no journaled failure is at attempt 1.
func (r *StepCommitRepo) LoadRetryProgress(ctx context.Context, invocationID uuid.UUID) (engine.RetryProgress, error) {
	p, _, _, err := r.LoadRetryState(ctx, invocationID)
	return p, err
}

// LoadRetryState returns the retry position of an invocation together with its
// reopened budget (nil: the manifest retry count applies) and reopen count,
// all read from one statement.
func (r *StepCommitRepo) LoadRetryState(ctx context.Context, invocationID uuid.UUID) (engine.RetryProgress, *int, int, error) {
	none := engine.RetryProgress{}
	row, err := readRetryState(ctx, generated.New(r.db), invocationID)
	if err != nil {
		return none, nil, 0, err
	}
	p := engine.RetryProgress{InvocationID: invocationID, Attempt: 1}
	if !row.RetryAttempt.Valid { // no journaled failure
		return p, nil, 0, nil
	}
	p.Attempt = int(row.RetryAttempt.Int64)
	p.Exhausted = row.RetryExhausted.Int64 != 0
	if p.RetryNotBefore, err = nullStringToTimePtr(row.RetryDeadline); err != nil {
		return none, nil, 0, err
	}
	budget, err := parseRetryBudget(row.RetryBudget)
	if err != nil {
		return none, nil, 0, err
	}
	if row.RetryLastExecutionID.Valid {
		runID, err := parseUUID(row.RetryRunID)
		if err != nil {
			return none, nil, 0, err
		}
		execID, err := parseUUID(row.RetryLastExecutionID.String)
		if err != nil {
			return none, nil, 0, err
		}
		if p.LastExecution, err = loadNodeExecution(ctx, r.db, runID, execID); err != nil {
			return none, nil, 0, err
		}
	}
	return p, budget, int(row.RetryReopened.Int64), nil
}

func parseRetryBudget(v any) (*int, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case int64:
		n := int(v)
		return &n, nil
	default:
		return nil, fmt.Errorf("reading retry budget: unexpected type %T", v)
	}
}

func readRetryState(ctx context.Context, q *generated.Queries, invocationID uuid.UUID) (generated.ReadRetryStateRow, error) {
	row, err := q.ReadRetryState(ctx, uuidToString(invocationID))
	if errors.Is(err, sql.ErrNoRows) {
		return row, fmt.Errorf("%w: %s", engine.ErrInvocationNotFound, invocationID)
	}
	if err != nil {
		return row, fmt.Errorf("reading retry progress: %w", err)
	}
	return row, nil
}

// NextRetryAttempt returns the attempt an open invocation runs next, from its
// own journal only: 1 with no failure, the persisted position while live, and
// one past it when exhausted (eligible only once the budget is reopened).
func (r *StepCommitRepo) NextRetryAttempt(ctx context.Context, invocationID uuid.UUID) (int, error) {
	row, err := readRetryState(ctx, generated.New(r.db), invocationID)
	if err != nil {
		return 0, err
	}
	switch {
	case !row.RetryAttempt.Valid:
		return 1, nil
	case row.RetryExhausted.Int64 != 0:
		return int(row.RetryAttempt.Int64) + 1, nil
	}
	return int(row.RetryAttempt.Int64), nil
}

// ReopenRetryBudget grants an exhausted, open invocation additionalAttempts
// more attempts, the first of which is immediately eligible. Failure receipts
// and executions are untouched. Anything else is a conflict and writes nothing.
func (r *StepCommitRepo) ReopenRetryBudget(ctx context.Context, invocationID uuid.UUID, additionalAttempts int) error {
	inv := uuidToString(invocationID)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("retry reopen: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// First statement takes the SQLite write lock before any read.
	if _, err := tx.ExecContext(ctx, `UPDATE node_invocations SET id = id WHERE id = ?`, inv); err != nil {
		return fmt.Errorf("retry reopen: lock: %w", err)
	}
	q := generated.New(tx)
	row, err := readRetryState(ctx, q, invocationID)
	if err != nil {
		return err
	}
	if additionalAttempts < 1 || row.RetryCommittedAt.Valid || row.RetryExhausted.Int64 == 0 {
		return fmt.Errorf("%w: cannot reopen invocation %s by %d attempts (committed=%t, exhausted=%t)",
			engine.ErrRetryProgressConflict, invocationID, additionalAttempts,
			row.RetryCommittedAt.Valid, row.RetryExhausted.Int64 != 0)
	}
	budget, err := parseRetryBudget(row.RetryBudget)
	if err != nil {
		return fmt.Errorf("retry reopen: %w", err)
	}
	// SQLite would turn an overflowing sum into a REAL that no read accepts.
	base := row.RetryAttempt.Int64
	if budget != nil {
		base = int64(*budget)
	}
	if int64(additionalAttempts) > math.MaxInt64-base {
		return fmt.Errorf("%w: reopening invocation %s by %d attempts overflows its budget of %d",
			engine.ErrRetryProgressConflict, invocationID, additionalAttempts, base)
	}
	n, err := q.ReopenRetryProgress(ctx, generated.ReopenRetryProgressParams{
		AdditionalAttempts: int64(additionalAttempts), ReopenInvocationID: inv,
	})
	if err != nil {
		return fmt.Errorf("retry reopen: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("%w: invocation %s was not reopened", engine.ErrRetryProgressConflict, invocationID)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("retry reopen: commit: %w", err)
	}
	return nil
}

// CommitRetryFailure writes the failed execution, its failure receipt and the
// next retry position (attempt+1 with retryAt, or exhaustion when retryAt is
// nil) in one transaction, after a CAS on the exact invocation/run/node/attempt.
// An identical replay returns the current position; a conflict writes nothing.
func (r *StepCommitRepo) CommitRetryFailure(ctx context.Context, invocationID uuid.UUID, attempt int,
	x *instance.NodeExecution, retryAt *time.Time) (engine.RetryProgress, error) {
	if x == nil || x.ID == uuid.Nil || attempt < 1 || x.Attempt != attempt || x.Status != instance.NodeStatusFailed {
		return engine.RetryProgress{}, fmt.Errorf("%w: a retry failure needs the failed execution of attempt %d", engine.ErrRetryProgressConflict, attempt)
	}
	hash, err := retryPayloadHash(x, retryAt)
	if err != nil {
		return engine.RetryProgress{}, err
	}
	inv := uuidToString(invocationID)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// First statement takes the SQLite write lock before any read.
	if _, err := tx.ExecContext(ctx, `UPDATE node_invocations SET id = id WHERE id = ?`, inv); err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: lock: %w", err)
	}
	var runStr, nodeID string
	var committed sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT run_id, node_id, committed_at FROM node_invocations WHERE id = ?`, inv).Scan(&runStr, &nodeID, &committed)
	if errors.Is(err, sql.ErrNoRows) {
		return engine.RetryProgress{}, fmt.Errorf("%w: %s", engine.ErrInvocationNotFound, invocationID)
	}
	if err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: reading invocation: %w", err)
	}
	if runStr != uuidToString(x.InstanceID) || nodeID != x.NodeID || committed.Valid {
		return engine.RetryProgress{}, fmt.Errorf("%w: execution of %s/%q does not belong to open invocation %s (%s/%q)",
			engine.ErrRetryProgressConflict, x.InstanceID, x.NodeID, invocationID, runStr, nodeID)
	}
	var prevExec, prevHash string
	err = tx.QueryRowContext(ctx, `SELECT execution_id, payload_hash FROM node_retry_failures WHERE invocation_id = ? AND attempt = ?`,
		inv, attempt).Scan(&prevExec, &prevHash)
	switch {
	case err == nil:
		if prevExec == uuidToString(x.ID) && prevHash == hash {
			_ = tx.Rollback() // release the single connection before reading
			return r.LoadRetryProgress(ctx, invocationID)
		}
		return engine.RetryProgress{}, fmt.Errorf("%w: attempt %d of invocation %s is already journaled", engine.ErrRetryProgressConflict, attempt, invocationID)
	case !errors.Is(err, sql.ErrNoRows):
		return engine.RetryProgress{}, fmt.Errorf("retry journal: reading failure: %w", err)
	}
	cur, exhausted := 1, false
	err = tx.QueryRowContext(ctx, `SELECT attempt, exhausted FROM node_retry_progress WHERE invocation_id = ?`, inv).Scan(&cur, &exhausted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: reading progress: %w", err)
	}
	if exhausted || cur != attempt {
		return engine.RetryProgress{}, fmt.Errorf("%w: expected attempt %d, invocation %s is at %d (exhausted=%t)",
			engine.ErrRetryProgressConflict, attempt, invocationID, cur, exhausted)
	}
	if err := insertNodeExecutionTx(ctx, tx, x); err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO node_retry_failures (invocation_id, attempt, execution_id, payload_hash) VALUES (?, ?, ?, ?)`,
		inv, attempt, uuidToString(x.ID), hash); err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: recording failure: %w", err)
	}
	next, exh := attempt, 1
	if retryAt != nil {
		next, exh = attempt+1, 0
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO node_retry_progress (invocation_id, attempt, retry_not_before, exhausted, last_execution_id)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(invocation_id) DO UPDATE SET attempt = excluded.attempt, retry_not_before = excluded.retry_not_before,
			exhausted = excluded.exhausted, last_execution_id = excluded.last_execution_id`,
		inv, next, timeToNullString(retryAt), exh, uuidToString(x.ID)); err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: advancing progress: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return engine.RetryProgress{}, fmt.Errorf("retry journal: commit: %w", err)
	}
	return r.LoadRetryProgress(ctx, invocationID)
}

func retryPayloadHash(x *instance.NodeExecution, retryAt *time.Time) (string, error) {
	at := ""
	if retryAt != nil {
		at = timeToString(*retryAt)
	}
	b, err := json.Marshal(struct {
		Execution string
		Attempt   int
		Error     map[string]any
		Output    map[string]any
		RetryAt   string
	}{uuidToString(x.ID), x.Attempt, x.Error, x.Output, at})
	if err != nil {
		return "", fmt.Errorf("retry journal: hashing payload: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
