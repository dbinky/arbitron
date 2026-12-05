package instance

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePriority(t *testing.T) {
	for _, p := range []string{"high", "normal", "low"} {
		t.Run(p, func(t *testing.T) { assert.NoError(t, ValidatePriority(p)) })
	}
	for _, p := range []string{"", "urgent", "HIGH"} {
		t.Run(fmt.Sprintf("invalid_%q", p), func(t *testing.T) {
			err := ValidatePriority(p)
			require.ErrorIs(t, err, ErrInvalidPriority)
			assert.EqualError(t, err, fmt.Sprintf("invalid priority %q: must be high, normal, or low", p))
		})
	}
}
