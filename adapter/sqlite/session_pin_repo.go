package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
)

var (
	_ runner.SessionPins    = (*SessionPinRepo)(nil)
	_ runner.ResolutionPins = (*SessionPinRepo)(nil)
)

// SessionPinRepo implements runner.SessionPins over node_executions.
type SessionPinRepo struct {
	execs *NodeExecutionRepo
}

// NewSessionPinRepo builds the lookup.
func NewSessionPinRepo(db *sql.DB) *SessionPinRepo {
	return &SessionPinRepo{execs: NewNodeExecutionRepo(db)}
}

// PinForResolution reads a resolution session pin by invocation and identity.
func (r *SessionPinRepo) PinForResolution(ctx context.Context, invocationID uuid.UUID, id engine.GroupResolutionIdentity) (runner.RunnerID, bool, error) {
	var pin sql.NullString
	err := r.execs.db.QueryRowContext(ctx, `SELECT session_pin_runner FROM node_executions
WHERE session_invocation_id = ?
  AND json_extract(llm_conversation, '$.kind') = 'group_resolution'
  AND json_extract(llm_conversation, '$.groupRunId') = ?
  AND CAST(json_extract(llm_conversation, '$.mergeIndex') AS INTEGER) = ?
  AND CAST(json_extract(llm_conversation, '$.attempt') AS INTEGER) = ?
ORDER BY session_generation DESC, started_at DESC, rowid DESC LIMIT 1`,
		uuidToString(invocationID), id.GroupRunID.String(), id.MergeIndex, id.Attempt).Scan(&pin)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("resolution session pin: %w", err)
	}
	if !pin.Valid || pin.String == "" {
		return "", false, nil
	}
	return runner.RunnerID(pin.String), true, nil
}

// PinFor implements runner.SessionPins.
func (r *SessionPinRepo) PinFor(ctx context.Context, runID uuid.UUID, nodeID string) (runner.RunnerID, bool, error) {
	st, ok, err := r.execs.LatestSessionState(ctx, runID, nodeID)
	if err != nil {
		return "", false, fmt.Errorf("session pin: %w", err)
	}
	if !ok || st.PinRunner == nil || *st.PinRunner == "" {
		return "", false, nil
	}
	return runner.RunnerID(*st.PinRunner), true, nil
}
