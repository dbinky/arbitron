package apimap_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
)

func TestClassifyPhase2_ProfileRows(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"luna refusal", fmt.Errorf("prepare: %w", &provider.LunaRouteRefusal{Reason: provider.ErrLunaRoutePinnedOnly, Model: "lr-model"}), http.StatusBadRequest, "BAD_REQUEST"},
		{"profile not found", fmt.Errorf("get: %w", provider.ErrProfileNotFound), http.StatusNotFound, "NOT_FOUND"},
		{"unknown profile", provider.ErrUnknownProfile, http.StatusNotFound, "NOT_FOUND"},
		{"profile exists", provider.ErrProfileExists, http.StatusConflict, "CONFLICT"},
		{"advance conflict", fmt.Errorf("update: %w", provider.ErrAdvanceConflict), http.StatusConflict, "CONFLICT"},
		{"execution revision stale", provider.ErrExecutionRevisionStale, http.StatusConflict, "CONFLICT"},
		{"no eligible candidate", provider.ErrNoEligibleCandidate, http.StatusConflict, "CONFLICT"},
		{"refresh busy", modelcatalog.ErrRefreshBusy, http.StatusConflict, "CONFLICT"},
		{"axis not applicable", provider.ErrAxisNotApplicable, http.StatusBadRequest, "BAD_REQUEST"},
		{"unknown backend", provider.ErrUnknownBackend, http.StatusBadRequest, "BAD_REQUEST"},
		{"invalid selection", provider.ErrInvalidSelection, http.StatusBadRequest, "BAD_REQUEST"},
		{"specific version unavailable", provider.ErrSpecificVersionUnavailable, http.StatusBadRequest, "BAD_REQUEST"},
		{"invalid effort", provider.ErrInvalidEffort, http.StatusBadRequest, "BAD_REQUEST"},
		{"invalid context window", provider.ErrInvalidContextWindow, http.StatusBadRequest, "BAD_REQUEST"},
		{"execution revision unavailable", provider.ErrExecutionRevisionUnavailable, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"inventory incomplete", modelcatalog.ErrInventoryIncomplete, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"mutation unavailable", provider.ErrProfileMutationUnavailable, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"read-only store", provider.ErrReadOnlyStore, http.StatusServiceUnavailable, "UNAVAILABLE"},
		// Rows from phase 2 tasks 2 and 3 must survive the replacement.
		{"window (task 2)", apimap.ErrInvalidWindow, http.StatusBadRequest, "BAD_REQUEST"},
		{"forbidden (task 3)", provider.ErrForbidden, http.StatusForbidden, "FORBIDDEN"},
		{"unauthenticated (task 3)", provider.ErrUnauthenticated, http.StatusUnauthorized, "UNAUTHENTICATED"},
		{"connection not found (task 3)", provider.ErrConnectionNotFound, http.StatusNotFound, "NOT_FOUND"},
		{"selection ports missing (task 3)", provider.ErrSelectionPortsMissing, http.StatusServiceUnavailable, "UNAVAILABLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := apimap.Classify(tc.err)
			assert.Equal(t, tc.status, got.Status)
			assert.Equal(t, tc.code, got.Code)
		})
	}
}
