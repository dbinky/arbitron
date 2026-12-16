package apimap_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

func TestClassifyPhase2_WorkflowAdminRows(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"group not found", fmt.Errorf("%w: \"g\" in workflow \"wf\"", workflow.ErrGroupNotFound), http.StatusNotFound, "NOT_FOUND"},
		{"workflow not found", fmt.Errorf("%w: wf", workflow.ErrNotFound), http.StatusNotFound, "NOT_FOUND"},
		{"unauthorized", fmt.Errorf("%w: workflow renaming is not configured", workflow.ErrUnauthorized), http.StatusForbidden, "FORBIDDEN"},
		{"already exists", fmt.Errorf("%w: target", workflow.ErrAlreadyExists), http.StatusConflict, "CONFLICT"},
		{"running instances", workflow.ErrHasRunningInstances, http.StatusConflict, "CONFLICT"},
		{"shared read-only", workflow.ErrSharedReadOnly, http.StatusConflict, "CONFLICT"},
		{"upsert invalid", fmt.Errorf("%w: nodeId is required", workflow.ErrGroupUpsertInvalid), http.StatusBadRequest, "BAD_REQUEST"},
		{"mutation pending", workflow.ErrMutationPending, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"forbidden (task 3)", workflow.ErrForbidden, http.StatusForbidden, "FORBIDDEN"},
		{"unauthenticated (task 3)", fmt.Errorf("%w: no identity in context", identity.ErrUnauthenticated), http.StatusUnauthorized, "UNAUTHENTICATED"},
		{"profile not found (task 4)", provider.ErrProfileNotFound, http.StatusNotFound, "NOT_FOUND"},
		{"policy conflict (task 5)", modelidentity.ErrConflict, http.StatusConflict, "CONFLICT"},
		{"window (task 2)", apimap.ErrInvalidWindow, http.StatusBadRequest, "BAD_REQUEST"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := apimap.Classify(tc.err)
			assert.Equal(t, tc.status, got.Status)
			assert.Equal(t, tc.code, got.Code)
		})
	}
}
