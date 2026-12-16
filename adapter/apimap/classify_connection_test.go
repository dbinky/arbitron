package apimap_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/provider"
)

func TestClassify_ConnectionRows(t *testing.T) {
	c := func(status int, code string) apimap.Classification {
		return apimap.Classification{Status: status, Code: code}
	}
	cases := []struct {
		err  error
		want apimap.Classification
	}{
		{&provider.LunaRouteFailure{Kind: errors.New("gateway unavailable"), Operation: provider.LunaRouteListModels, Status: 503}, c(http.StatusBadGateway, "UPSTREAM_ERROR")},
		{identity.ErrUnauthenticated, c(http.StatusUnauthorized, "UNAUTHENTICATED")},
		{identity.ErrForbidden, c(http.StatusForbidden, "FORBIDDEN")},
		{provider.ErrForbidden, c(http.StatusForbidden, "FORBIDDEN")},
		{provider.ErrConnectionNotFound, c(http.StatusNotFound, "NOT_FOUND")},
		{provider.ErrConnectionExists, c(http.StatusConflict, "CONFLICT")},
		{fmt.Errorf("%w: connection %q in use by profiles [p1]", provider.ErrConnectionInUse, "c1"), c(http.StatusConflict, "CONFLICT")},
		{provider.ErrConnectionChangedConcurrently, c(http.StatusConflict, "CONFLICT")},
		{provider.ErrLunaRouteStoredCredential, c(http.StatusConflict, "CONFLICT")},
		{provider.ErrAzureAPIVersionRequired, c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrBedrockCredentialsRequired, c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrBedrockInvalidRegion, c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrLunaRouteKeyPrefix, c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrLunaRouteKeyRequired, c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrLunaRouteDestinationKeyRequired, c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrLunaRouteEndpoint, c(http.StatusBadRequest, "BAD_REQUEST")},
		{fmt.Errorf("connection %q: %w: scheme %q", "c1", provider.ErrInvalidBaseURL, "http"), c(http.StatusBadRequest, "BAD_REQUEST")},
		{provider.ErrMasterKeyMissing, c(http.StatusServiceUnavailable, "UNAVAILABLE")},
		{fmt.Errorf("%w: model discovery", provider.ErrSelectionPortsMissing), c(http.StatusServiceUnavailable, "UNAVAILABLE")},
		{apimap.ErrInvalidWindow, c(http.StatusBadRequest, "BAD_REQUEST")},
		{errors.New("dial https://user:SYNTHETIC-PW@example.invalid/x"), c(http.StatusInternalServerError, "INTERNAL_ERROR")},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, apimap.Classify(fmt.Errorf("wrapped: %w", tc.err)), "%v", tc.err)
	}
}
