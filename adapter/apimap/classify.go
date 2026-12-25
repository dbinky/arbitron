package apimap

import (
	"errors"
	"net/http"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// Classification is the transport status and REST error code of a domain error.
type Classification struct {
	Status int
	Code   string
}

// internalError is the classification of every error the table does not name.
var internalError = Classification{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR"}

type classRule struct {
	err   error
	class Classification
}

func rule(err error, status int, code string) classRule {
	return classRule{err: err, class: Classification{Status: status, Code: code}}
}

// classTable is the single sentinel → (status, code) table, captured from the
// REST mappers that existed before phase 1 task 5. It is checked in order, so
// a wrapped error carrying two sentinels takes the earlier row. Aliased
// sentinels (instance.ErrForbidden == workflow.ErrForbidden ==
// identity.ErrForbidden; instance.ErrUnauthenticated ==
// identity.ErrUnauthenticated) appear once.
var classTable = []classRule{
	// A held server refuses work started by hand until the hold is released (503,
	// not a permanent conflict). First, so it wins over any other wrapped sentinel.
	rule(engine.ErrMaintenanceHold, http.StatusServiceUnavailable, "MAINTENANCE_HOLD"),
	rule(identity.ErrUnauthenticated, http.StatusUnauthorized, "UNAUTHENTICATED"),
	rule(identity.ErrForbidden, http.StatusForbidden, "FORBIDDEN"),
	rule(workflow.ErrUnauthorized, http.StatusForbidden, "FORBIDDEN"),
	rule(schedule.ErrForbidden, http.StatusForbidden, "FORBIDDEN"),
	rule(schedule.ErrNotAuthorizedWorkflow, http.StatusForbidden, "FORBIDDEN"),
	rule(identity.ErrNotFound, http.StatusNotFound, "NOT_FOUND"),
	rule(instance.ErrNotFound, http.StatusNotFound, "NOT_FOUND"),
	rule(workflow.ErrNotFound, http.StatusNotFound, "NOT_FOUND"),
	rule(workflow.ErrInvalidName, http.StatusNotFound, "NOT_FOUND"),
	rule(workflow.ErrFileNotFound, http.StatusNotFound, "NOT_FOUND"),
	rule(schedule.ErrNotFound, http.StatusNotFound, "NOT_FOUND"),
	rule(notification.ErrNotFound, http.StatusNotFound, "NOT_FOUND"),
	rule(identity.ErrInvalidLabel, http.StatusBadRequest, "INVALID_LABEL"),
	rule(instance.ErrInvalidRole, http.StatusBadRequest, "INVALID_ROLE"),
	rule(instance.ErrInvalidPriority, http.StatusBadRequest, "BAD_REQUEST"),
	rule(settings.ErrInvalid, http.StatusBadRequest, "INVALID_SETTINGS"),
	rule(workflow.ErrInvalidVisibility, http.StatusBadRequest, "BAD_REQUEST"),
	rule(workflow.ErrInvalidStatsRange, http.StatusBadRequest, "BAD_REQUEST"),
	rule(workflow.ErrInvalidFilePath, http.StatusBadRequest, "BAD_REQUEST"),
	rule(workflow.ErrInvalidLibPath, http.StatusBadRequest, "BAD_REQUEST"),
	rule(engine.ErrInvalidDepartmentOverride, http.StatusBadRequest, "BAD_REQUEST"),
	rule(schedule.ErrInvalidCron, http.StatusBadRequest, "BAD_REQUEST"),
	rule(schedule.ErrInvalidTimezone, http.StatusBadRequest, "BAD_REQUEST"),
	rule(schedule.ErrEmptyWorkflow, http.StatusBadRequest, "BAD_REQUEST"),
	rule(schedule.ErrDepartmentNotMember, http.StatusBadRequest, "BAD_REQUEST"),
	rule(schedule.ErrQuotaExceeded, http.StatusBadRequest, "BAD_REQUEST"),
	rule(schedule.ErrIntervalTooFrequent, http.StatusBadRequest, "BAD_REQUEST"),
	rule(instance.ErrBootstrapAdminProtected, http.StatusConflict, "BOOTSTRAP_ADMIN"),
	rule(instance.ErrLastAdmin, http.StatusConflict, "LAST_ADMIN"),
	rule(instance.ErrNotRunning, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrNotPaused, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrNotFailed, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrNotQueued, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrNotWaiting, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrCannotCancel, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrCannotRetry, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrCannotRerun, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrWorkspaceExpired, http.StatusConflict, "WORKSPACE_EXPIRED"),
	rule(instance.ErrNotInteractiveWait, http.StatusConflict, "CONFLICT"),
	rule(instance.ErrInteractiveTurnInProgress, http.StatusConflict, "CONFLICT"),
	rule(workflow.ErrSharedReadOnly, http.StatusConflict, "CONFLICT"),
	rule(workflow.ErrAlreadyExists, http.StatusConflict, "CONFLICT"),
	rule(workflow.ErrHasRunningInstances, http.StatusConflict, "CONFLICT"),
	rule(engine.ErrNotResolutionSession, http.StatusConflict, "CONFLICT"),
	rule(layout.ErrRevisionConflict, http.StatusConflict, "CONFLICT"),
	rule(layout.ErrRetryConflict, http.StatusConflict, "CONFLICT"),
	rule(layout.ErrLegacyRevision, http.StatusConflict, "CONFLICT"),
	rule(schedule.ErrExists, http.StatusConflict, "CONFLICT"),
	rule(schedule.ErrCreatorUnresolved, http.StatusConflict, "CONFLICT"),
	rule(engine.ErrGroupExecutionUnsupported, http.StatusUnprocessableEntity, "UNSUPPORTED_NODE_TYPE"),
	rule(workflow.ErrMutationPending, http.StatusServiceUnavailable, "UNAVAILABLE"),
	rule(layout.ErrStoreUnavailable, http.StatusServiceUnavailable, "UNAVAILABLE"),
	rule(schedule.ErrRunNowUnavailable, http.StatusServiceUnavailable, "UNAVAILABLE"),
}

// Classify maps a domain error to its transport status and REST error code.
// Unknown errors (and nil) map to 500 INTERNAL_ERROR.
func Classify(err error) Classification {
	if c, ok := classifyInteractive(err); ok {
		return c
	}
	if c, ok := classifyPhase2(err); ok {
		return c
	}
	if err == nil {
		return internalError
	}
	for _, r := range classTable {
		if errors.Is(err, r.err) {
			return r.class
		}
	}
	return internalError
}

// ClassifyKnown classifies err against only the sentinels a caller handles,
// in the caller's precedence order: the first k in known with errors.Is(err, k)
// yields Classify(k). An error matching none of them is 500 INTERNAL_ERROR even
// when the full table knows it, so a REST mapper that never handled a sentinel
// keeps answering 500 for it.
func ClassifyKnown(err error, known ...error) Classification {
	if err == nil {
		return internalError
	}
	for _, k := range known {
		if errors.Is(err, k) {
			return Classify(k)
		}
	}
	return internalError
}

// statusByCode is the inverse lookup for stored error codes.
var statusByCode = func() map[string]int {
	m := map[string]int{internalError.Code: internalError.Status}
	for _, r := range classTable {
		m[r.class.Code] = r.class.Status
	}
	return m
}()

// StatusForCode returns the HTTP status for a REST error code the classifier
// produces; an unknown code is 500.
func StatusForCode(code string) int {
	if status, ok := interactiveCodeStatus[code]; ok {
		return status
	}
	if s, ok := statusByCode[code]; ok {
		return s
	}
	return http.StatusInternalServerError
}
