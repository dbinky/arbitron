package apimap

import (
	"errors"
	"net/http"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/provider"
)

// classifyPhase2 holds sentinel rows for phase-2 routes. Classify consults it
// first; every row agrees with existing REST behaviour. Later phase-2 tasks
// add rows to this switch.
func classifyPhase2(err error) (Classification, bool) {
	var lunaFailure *provider.LunaRouteFailure
	switch {
	case errors.Is(err, ErrInvalidWindow):
		return Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"}, true
	case errors.As(err, &lunaFailure):
		return Classification{Status: http.StatusBadGateway, Code: "UPSTREAM_ERROR"}, true
	case errors.Is(err, identity.ErrUnauthenticated):
		return Classification{Status: http.StatusUnauthorized, Code: "UNAUTHENTICATED"}, true
	case errors.Is(err, identity.ErrForbidden):
		return Classification{Status: http.StatusForbidden, Code: "FORBIDDEN"}, true
	case errors.Is(err, provider.ErrConnectionNotFound):
		return Classification{Status: http.StatusNotFound, Code: "NOT_FOUND"}, true
	case errors.Is(err, provider.ErrConnectionExists),
		errors.Is(err, provider.ErrConnectionInUse),
		errors.Is(err, provider.ErrConnectionChangedConcurrently),
		errors.Is(err, provider.ErrLunaRouteStoredCredential):
		return Classification{Status: http.StatusConflict, Code: "CONFLICT"}, true
	case errors.Is(err, provider.ErrAzureAPIVersionRequired),
		errors.Is(err, provider.ErrBedrockCredentialsRequired),
		errors.Is(err, provider.ErrBedrockInvalidRegion),
		errors.Is(err, provider.ErrLunaRouteKeyPrefix),
		errors.Is(err, provider.ErrLunaRouteKeyRequired),
		errors.Is(err, provider.ErrLunaRouteDestinationKeyRequired),
		errors.Is(err, provider.ErrLunaRouteEndpoint),
		errors.Is(err, provider.ErrInvalidBaseURL):
		return Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"}, true
	case errors.Is(err, provider.ErrMasterKeyMissing),
		errors.Is(err, provider.ErrSelectionPortsMissing):
		return Classification{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE"}, true
	}
	return Classification{}, false
}
