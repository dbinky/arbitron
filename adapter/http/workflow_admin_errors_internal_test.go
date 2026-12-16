package http

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// TestLifecycleErrorMessage pins every branch of the static, request-derived
// message the admin routes return, including which of name/target each one
// names (a swapped or dropped operand would leak or lose the identifier).
func TestLifecycleErrorMessage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"unauthenticated", identity.ErrUnauthenticated, "authentication required"},
		{"forbidden", workflow.ErrForbidden, "not authorized for this workflow operation"},
		{"unauthorized", workflow.ErrUnauthorized, "not authorized for this workflow operation"},
		{"not found names the workflow", workflow.ErrNotFound, "workflow not found: src"},
		{"already exists names the target", workflow.ErrAlreadyExists, "name already exists: dst"},
		{"running instances names the workflow", workflow.ErrHasRunningInstances, "workflow has running instances: src"},
		{"archived names the workflow", workflow.ErrArchived, "workflow is archived: src"},
		{"shared read-only names the workflow", workflow.ErrSharedReadOnly, "workflow is shared and read-only: src"},
		{"invalid name names the target", workflow.ErrInvalidName, "invalid workflow name: dst"},
		{"wrapped sentinel still matches", fmt.Errorf("rename: %w", workflow.ErrAlreadyExists), "name already exists: dst"},
		{"unknown error leaks nothing", errors.New("sqlite: disk I/O error at /secret/path"), "workflow operation failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, lifecycleErrorMessage(tc.err, "src", "dst"))
		})
	}
}
