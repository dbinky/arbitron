package instance

import (
	"errors"
	"fmt"
)

var ErrInvalidPriority = errors.New("invalid priority")

// ValidatePriority rejects unsupported priorities before a run is persisted.
func ValidatePriority(p string) error {
	switch p {
	case string(PriorityHigh), string(PriorityNormal), string(PriorityLow):
		return nil
	default:
		return fmt.Errorf("%w %q: must be high, normal, or low", ErrInvalidPriority, p)
	}
}
