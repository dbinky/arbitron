package apimap

import (
	"errors"
	"net/http"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// classifyPhase2 holds the phase-2 sentinel rows. Classify consults it first;
// ok=false falls through to the phase-1 table. Cumulative through phase 2 task 9.
// workflow.ErrInvalidName and workflow.ErrArchived are deliberately absent: the
// pre-existing REST mapping for them (phase 1) must not change.
func classifyPhase2(err error) (Classification, bool) {
	var (
		badRequest  = Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"}
		forbidden   = Classification{Status: http.StatusForbidden, Code: "FORBIDDEN"}
		notFound    = Classification{Status: http.StatusNotFound, Code: "NOT_FOUND"}
		conflict    = Classification{Status: http.StatusConflict, Code: "CONFLICT"}
		unavailable = Classification{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE"}
		lunaFailure *provider.LunaRouteFailure
		lunaRefusal *provider.LunaRouteRefusal
	)
	switch {
	// Phase 2 task 2: list windows.
	case errors.Is(err, ErrInvalidWindow):
		return badRequest, true

	// Phase 2 task 3: identity and connections.
	case errors.As(err, &lunaFailure):
		return Classification{Status: http.StatusBadGateway, Code: "UPSTREAM_ERROR"}, true
	case errors.Is(err, identity.ErrUnauthenticated):
		return Classification{Status: http.StatusUnauthorized, Code: "UNAUTHENTICATED"}, true
	case errors.Is(err, identity.ErrForbidden):
		return forbidden, true
	case errors.Is(err, provider.ErrConnectionNotFound):
		return notFound, true
	case errors.Is(err, provider.ErrConnectionExists),
		errors.Is(err, provider.ErrConnectionInUse),
		errors.Is(err, provider.ErrConnectionChangedConcurrently),
		errors.Is(err, provider.ErrLunaRouteStoredCredential):
		return conflict, true
	case errors.Is(err, provider.ErrAzureAPIVersionRequired),
		errors.Is(err, provider.ErrBedrockCredentialsRequired),
		errors.Is(err, provider.ErrBedrockInvalidRegion),
		errors.Is(err, provider.ErrLunaRouteKeyPrefix),
		errors.Is(err, provider.ErrLunaRouteKeyRequired),
		errors.Is(err, provider.ErrLunaRouteDestinationKeyRequired),
		errors.Is(err, provider.ErrLunaRouteEndpoint),
		errors.Is(err, provider.ErrInvalidBaseURL),
		errors.Is(err, provider.ErrRedactedValue):
		return badRequest, true
	case errors.Is(err, provider.ErrMasterKeyMissing),
		errors.Is(err, provider.ErrSelectionPortsMissing),
		errors.Is(err, runner.ErrRunnerInventoryNotReady):
		return unavailable, true

	// Phase 2 task 4: profiles and capabilities.
	case errors.As(err, &lunaRefusal):
		return badRequest, true
	case errors.Is(err, provider.ErrProfileNotFound),
		errors.Is(err, provider.ErrUnknownProfile):
		return notFound, true
	case errors.Is(err, provider.ErrProfileExists),
		errors.Is(err, provider.ErrAdvanceConflict),
		errors.Is(err, provider.ErrExecutionRevisionStale),
		errors.Is(err, provider.ErrNoEligibleCandidate),
		errors.Is(err, modelcatalog.ErrRefreshBusy):
		return conflict, true
	case errors.Is(err, provider.ErrAxisNotApplicable),
		errors.Is(err, provider.ErrUnknownBackend),
		errors.Is(err, provider.ErrInvalidSelection),
		errors.Is(err, provider.ErrSpecificVersionUnavailable),
		errors.Is(err, provider.ErrInvalidEffort),
		errors.Is(err, provider.ErrInvalidContextWindow):
		return badRequest, true
	case errors.Is(err, provider.ErrExecutionRevisionUnavailable),
		errors.Is(err, modelcatalog.ErrInventoryIncomplete),
		errors.Is(err, provider.ErrProfileMutationUnavailable),
		errors.Is(err, provider.ErrReadOnlyStore):
		return unavailable, true

	// Phase 2 task 5: model catalog and identity policy.
	case errors.Is(err, modelcatalog.ErrRefreshClosed),
		errors.Is(err, modelidentity.ErrNoMutationGate):
		return unavailable, true
	case errors.Is(err, modelidentity.ErrInvalid):
		return badRequest, true
	case errors.Is(err, modelidentity.ErrConflict):
		return conflict, true

	// Phase 2 task 6: new group sentinels. Lifecycle sentinels already live
	// in classTable; leave them there to preserve legacy multi-error precedence.
	case errors.Is(err, workflow.ErrGroupNotFound):
		return notFound, true
	case errors.Is(err, workflow.ErrGroupUpsertInvalid):
		return badRequest, true

	// Phase 2 task 7: @lib routing and availability. Existing library path,
	// file-not-found and lifecycle rows stay in classTable, preserving its
	// legacy multi-error precedence.
	case errors.Is(err, workflow.ErrReservedLibraryName):
		return notFound, true
	case errors.Is(err, workflow.ErrScopeOnlyForLibrary),
		errors.Is(err, workflow.ErrInvalidLibraryScope):
		return badRequest, true
	case errors.Is(err, workflow.ErrLibraryUnavailable):
		return unavailable, true

	// Phase 2 task 9: shared system administration.
	case errors.Is(err, settings.ErrQueueUnavailable), errors.Is(err, settings.ErrTeamsUnavailable):
		return unavailable, true
		// settings.ErrInvalid already lives in classTable; keep its legacy precedence.
	}
	return Classification{}, false
}
