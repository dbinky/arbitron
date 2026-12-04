package instance

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// TurnStatus is the lifecycle of one accepted interactive turn. A turn is
// created pending when a message is accepted and is finished exactly once.
type TurnStatus string

const (
	// TurnPending: accepted; the detached run has not finished.
	TurnPending TurnStatus = "pending"
	// TurnCompleted: the assistant replied (and possibly completed the session).
	TurnCompleted TurnStatus = "completed"
	// TurnFailed: the run failed after acceptance; ErrorCode/ErrorMessage are client-safe.
	TurnFailed TurnStatus = "failed"
)

// ErrTurnNotFound reports an unknown turn, a turn of another instance, or an
// attempt to finish a turn that is no longer pending.
var ErrTurnNotFound = errors.New("interactive turn not found")

// InteractiveTurn is the correlated record of one accepted interactive message.
// NodeID and NodeExecutionID are the session record captured at acceptance, so
// the result stays addressable after the instance's current node advances.
type InteractiveTurn struct {
	ID               uuid.UUID
	InstanceID       uuid.UUID
	NodeID           string
	NodeExecutionID  uuid.UUID
	Status           TurnStatus
	Reply            *string
	SessionCompleted bool
	Output           map[string]any
	ErrorCode        string
	ErrorMessage     string
	CreatedAt        time.Time
	CompletedAt      *time.Time
}

// InteractiveTurnRepository stores accepted turns and their single outcome.
//
// Create accepts only a TurnPending turn. Complete and Fail finish a turn only
// while it is pending (Complete also requires turn.InstanceID to match); any
// other case returns an error wrapping ErrTurnNotFound. Get matches both ids.
// FailPending finishes every pending turn (restart recovery) and returns how
// many it changed. DeleteFinishedBefore removes completed/failed turns whose
// completion time is strictly before cutoff (retention) and never a pending one.
type InteractiveTurnRepository interface {
	Create(ctx context.Context, turn *InteractiveTurn) error
	Complete(ctx context.Context, turn *InteractiveTurn) error
	Fail(ctx context.Context, id uuid.UUID, code, message string, at time.Time) error
	Get(ctx context.Context, instanceID, turnID uuid.UUID) (*InteractiveTurn, error)
	FailPending(ctx context.Context, code, message string, at time.Time) (int, error)
	DeleteFinishedBefore(ctx context.Context, cutoff time.Time) (int, error)
}
