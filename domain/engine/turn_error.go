package engine

import "context"

// InteractiveTurnError carries the exact accepted operation to transports when
// a turn fails. Its cause remains available for errors.Is/As and server logging;
// only the identity, never the cause text, belongs in a client error frame.
type InteractiveTurnError struct {
	turn  InteractiveTurnIdentity
	cause error
}

func (e *InteractiveTurnError) Error() string { return e.cause.Error() }
func (e *InteractiveTurnError) Unwrap() error { return e.cause }

// TurnIdentity returns the accepted identity with the generation held at failure.
func (e *InteractiveTurnError) TurnIdentity() InteractiveTurnIdentity { return e.turn }

func acceptedTurnError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	turn := turnIdentityWithLease(ctx)
	if turn.Validate() != nil {
		return err
	}
	return &InteractiveTurnError{turn: turn, cause: err}
}
