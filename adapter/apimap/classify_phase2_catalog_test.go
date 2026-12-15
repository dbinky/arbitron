package apimap_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
)

func TestClassifyPhase2_CatalogAndPolicyRows(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"refresh closed", modelcatalog.ErrRefreshClosed, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"no mutation gate", modelidentity.ErrNoMutationGate, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"invalid policy", fmt.Errorf("%w: rule 1: bad pattern", modelidentity.ErrInvalid), http.StatusBadRequest, "BAD_REQUEST"},
		{"policy conflict", fmt.Errorf("updating identity policy: %w", modelidentity.ErrConflict), http.StatusConflict, "CONFLICT"},
		{"refresh busy (task 4)", modelcatalog.ErrRefreshBusy, http.StatusConflict, "CONFLICT"},
		{"profile not found (task 4)", provider.ErrProfileNotFound, http.StatusNotFound, "NOT_FOUND"},
		{"forbidden (task 3)", identity.ErrForbidden, http.StatusForbidden, "FORBIDDEN"},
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
