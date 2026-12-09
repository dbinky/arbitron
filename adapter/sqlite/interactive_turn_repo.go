package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
)

// InteractiveTurnRepo implements instance.InteractiveTurnRepository over the
// interactive_turns table (migration 041), following DismissalRepo's SQL style.
type InteractiveTurnRepo struct {
	db *sql.DB
}

// NewInteractiveTurnRepo creates an InteractiveTurnRepo on db.
func NewInteractiveTurnRepo(db *sql.DB) *InteractiveTurnRepo {
	return &InteractiveTurnRepo{db: db}
}

// Create inserts a pending turn. Any other status is refused: a turn is
// created only at acceptance and finished by Complete or Fail.
func (r *InteractiveTurnRepo) Create(ctx context.Context, t *instance.InteractiveTurn) error {
	if t == nil || t.ID == uuid.Nil || t.InstanceID == uuid.Nil {
		return errors.New("creating interactive turn: id and instance id are required")
	}
	if t.Status != instance.TurnPending {
		return fmt.Errorf("creating interactive turn %s: status must be %q, got %q", t.ID, instance.TurnPending, t.Status)
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO interactive_turns
    (id, instance_id, node_id, node_execution_id, status, session_completed, error_code, error_message, created_at)
VALUES (?, ?, ?, ?, ?, 0, '', '', ?)`,
		uuidToString(t.ID), uuidToString(t.InstanceID), t.NodeID, uuidToString(t.NodeExecutionID),
		string(instance.TurnPending), timeToString(t.CreatedAt))
	if err != nil {
		return fmt.Errorf("creating interactive turn %s: %w", t.ID, err)
	}
	return nil
}

// Complete finishes a pending turn of t.InstanceID with its reply and session
// completion output. A missing, foreign or already finished turn is
// ErrTurnNotFound and nothing changes.
func (r *InteractiveTurnRepo) Complete(ctx context.Context, t *instance.InteractiveTurn) error {
	if t == nil || t.CompletedAt == nil {
		return errors.New("completing interactive turn: completedAt is required")
	}
	output, err := toNullJSONString(t.Output)
	if err != nil {
		return fmt.Errorf("completing interactive turn %s: encoding output: %w", t.ID, err)
	}
	res, err := r.db.ExecContext(ctx, `UPDATE interactive_turns
SET status = ?, reply = ?, session_completed = ?, output = ?, completed_at = ?
WHERE id = ? AND instance_id = ? AND status = ?`,
		string(instance.TurnCompleted), ptrToNullString(t.Reply), boolToInt(t.SessionCompleted), output,
		timeToString(*t.CompletedAt), uuidToString(t.ID), uuidToString(t.InstanceID), string(instance.TurnPending))
	return requireOnePendingTurn(res, err, t.ID, "completing")
}

// Fail finishes a pending turn with a client-safe code and message.
func (r *InteractiveTurnRepo) Fail(ctx context.Context, id uuid.UUID, code, message string, at time.Time) error {
	if code == "" {
		return fmt.Errorf("failing interactive turn %s: code is required", id)
	}
	res, err := r.db.ExecContext(ctx, `UPDATE interactive_turns
SET status = ?, error_code = ?, error_message = ?, completed_at = ?
WHERE id = ? AND status = ?`,
		string(instance.TurnFailed), code, message, timeToString(at), uuidToString(id), string(instance.TurnPending))
	return requireOnePendingTurn(res, err, id, "failing")
}

// Get returns the turn only when it belongs to instanceID.
func (r *InteractiveTurnRepo) Get(ctx context.Context, instanceID, turnID uuid.UUID) (*instance.InteractiveTurn, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, instance_id, node_id, node_execution_id, status, reply,
    session_completed, output, error_code, error_message, created_at, completed_at
FROM interactive_turns WHERE id = ? AND instance_id = ?`, uuidToString(turnID), uuidToString(instanceID))
	var (
		idStr, instStr, nodeID, execStr, status, createdStr string
		reply, output, completedStr                         sql.NullString
		sessionCompleted                                    int
		errorCode, errorMessage                             string
	)
	if err := row.Scan(&idStr, &instStr, &nodeID, &execStr, &status, &reply, &sessionCompleted, &output,
		&errorCode, &errorMessage, &createdStr, &completedStr); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("interactive turn %s of instance %s: %w", turnID, instanceID, instance.ErrTurnNotFound)
		}
		return nil, fmt.Errorf("getting interactive turn %s: %w", turnID, err)
	}
	id, err := parseUUID(idStr)
	if err != nil {
		return nil, err
	}
	instID, err := parseUUID(instStr)
	if err != nil {
		return nil, err
	}
	execID, err := parseUUID(execStr)
	if err != nil {
		return nil, err
	}
	created, err := parseTime(createdStr)
	if err != nil {
		return nil, err
	}
	completed, err := nullStringToTimePtr(completedStr)
	if err != nil {
		return nil, err
	}
	out, err := fromNullJSONString(output)
	if err != nil {
		return nil, fmt.Errorf("decoding interactive turn %s output: %w", turnID, err)
	}
	return &instance.InteractiveTurn{
		ID:               id,
		InstanceID:       instID,
		NodeID:           nodeID,
		NodeExecutionID:  execID,
		Status:           instance.TurnStatus(status),
		Reply:            nullStringToPtr(reply),
		SessionCompleted: sessionCompleted != 0,
		Output:           out,
		ErrorCode:        errorCode,
		ErrorMessage:     errorMessage,
		CreatedAt:        created,
		CompletedAt:      completed,
	}, nil
}

// FailPending finishes every pending turn with code/message (restart recovery).
func (r *InteractiveTurnRepo) FailPending(ctx context.Context, code, message string, at time.Time) (int, error) {
	if code == "" {
		return 0, errors.New("failing pending interactive turns: code is required")
	}
	res, err := r.db.ExecContext(ctx, `UPDATE interactive_turns
SET status = ?, error_code = ?, error_message = ?, completed_at = ?
WHERE status = ?`, string(instance.TurnFailed), code, message, timeToString(at), string(instance.TurnPending))
	if err != nil {
		return 0, fmt.Errorf("failing pending interactive turns: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("counting failed pending interactive turns: %w", err)
	}
	return int(n), nil
}

// DeleteFinishedBefore removes finished turns completed strictly before cutoff.
// completed_at uses one fixed-width UTC RFC 3339 layout, so the string
// comparison is chronological.
func (r *InteractiveTurnRepo) DeleteFinishedBefore(ctx context.Context, cutoff time.Time) (int, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM interactive_turns
WHERE status IN (?, ?) AND completed_at IS NOT NULL AND completed_at < ?`,
		string(instance.TurnCompleted), string(instance.TurnFailed), timeToString(cutoff))
	if err != nil {
		return 0, fmt.Errorf("deleting finished interactive turns: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("counting deleted interactive turns: %w", err)
	}
	return int(n), nil
}

// requireOnePendingTurn maps "no pending row updated" to ErrTurnNotFound.
func requireOnePendingTurn(res sql.Result, err error, id uuid.UUID, action string) error {
	if err != nil {
		return fmt.Errorf("%s interactive turn %s: %w", action, id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s interactive turn %s: %w", action, id, err)
	}
	if n == 0 {
		return fmt.Errorf("%s interactive turn %s: no pending turn: %w", action, id, instance.ErrTurnNotFound)
	}
	return nil
}
