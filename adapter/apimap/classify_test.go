package apimap

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// legacyMapperTable is every sentinel a pre-task-5 REST mapper handled, with
// the status and code that mapper wrote (adapter/http mapEngineError,
// writeScheduleError, writeTokenError, writeUserError,
// writeSystemSettingsError, writeLayoutError, writeMutationPending,
// writeSharedReadOnlyOrNotFound, the interactive handler, the workflow
// handler's inline switches, and NotificationHandler.Dismiss).
var legacyMapperTable = []struct {
	name   string
	err    error
	status int
	code   string
}{
	{"instance.ErrNotFound", instance.ErrNotFound, 404, "NOT_FOUND"},
	{"instance.ErrForbidden", instance.ErrForbidden, 403, "FORBIDDEN"},
	{"instance.ErrNotRunning", instance.ErrNotRunning, 409, "CONFLICT"},
	{"instance.ErrNotPaused", instance.ErrNotPaused, 409, "CONFLICT"},
	{"instance.ErrNotFailed", instance.ErrNotFailed, 409, "CONFLICT"},
	{"instance.ErrNotQueued", instance.ErrNotQueued, 409, "CONFLICT"},
	{"instance.ErrNotWaiting", instance.ErrNotWaiting, 409, "CONFLICT"},
	{"instance.ErrCannotCancel", instance.ErrCannotCancel, 409, "CONFLICT"},
	{"instance.ErrCannotRetry", instance.ErrCannotRetry, 409, "CONFLICT"},
	{"instance.ErrCannotRerun", instance.ErrCannotRerun, 409, "CONFLICT"},
	{"instance.ErrNotInteractiveWait", instance.ErrNotInteractiveWait, 409, "NOT_INTERACTIVE_WAIT"},
	{"instance.ErrInteractiveTurnInProgress", instance.ErrInteractiveTurnInProgress, 409, "CONFLICT"},
	{"instance.ErrUnauthenticated", instance.ErrUnauthenticated, 401, "UNAUTHENTICATED"},
	{"instance.ErrInvalidRole", instance.ErrInvalidRole, 400, "INVALID_ROLE"},
	{"instance.ErrBootstrapAdminProtected", instance.ErrBootstrapAdminProtected, 409, "BOOTSTRAP_ADMIN"},
	{"instance.ErrLastAdmin", instance.ErrLastAdmin, 409, "LAST_ADMIN"},
	{"identity.ErrUnauthenticated", identity.ErrUnauthenticated, 401, "UNAUTHENTICATED"},
	{"identity.ErrForbidden", identity.ErrForbidden, 403, "FORBIDDEN"},
	{"identity.ErrNotFound", identity.ErrNotFound, 404, "NOT_FOUND"},
	{"identity.ErrInvalidLabel", identity.ErrInvalidLabel, 400, "INVALID_LABEL"},
	{"workflow.ErrNotFound", workflow.ErrNotFound, 404, "NOT_FOUND"},
	{"workflow.ErrForbidden", workflow.ErrForbidden, 403, "FORBIDDEN"},
	{"workflow.ErrUnauthorized", workflow.ErrUnauthorized, 403, "FORBIDDEN"},
	{"workflow.ErrSharedReadOnly", workflow.ErrSharedReadOnly, 409, "CONFLICT"},
	{"workflow.ErrMutationPending", workflow.ErrMutationPending, 503, "UNAVAILABLE"},
	{"workflow.ErrAlreadyExists", workflow.ErrAlreadyExists, 409, "CONFLICT"},
	{"workflow.ErrHasRunningInstances", workflow.ErrHasRunningInstances, 409, "CONFLICT"},
	{"workflow.ErrInvalidVisibility", workflow.ErrInvalidVisibility, 400, "BAD_REQUEST"},
	{"workflow.ErrInvalidStatsRange", workflow.ErrInvalidStatsRange, 400, "BAD_REQUEST"},
	{"workflow.ErrInvalidFilePath", workflow.ErrInvalidFilePath, 400, "BAD_REQUEST"},
	{"workflow.ErrInvalidLibPath", workflow.ErrInvalidLibPath, 400, "BAD_REQUEST"},
	{"workflow.ErrInvalidName", workflow.ErrInvalidName, 404, "NOT_FOUND"},
	{"workflow.ErrFileNotFound", workflow.ErrFileNotFound, 404, "NOT_FOUND"},
	{"engine.ErrInvalidDepartmentOverride", engine.ErrInvalidDepartmentOverride, 400, "BAD_REQUEST"},
	{"engine.ErrGroupExecutionUnsupported", engine.ErrGroupExecutionUnsupported, 422, "UNSUPPORTED_NODE_TYPE"},
	{"engine.ErrNotResolutionSession", engine.ErrNotResolutionSession, 409, "CONFLICT"},
	{"layout.ErrRevisionConflict", layout.ErrRevisionConflict, 409, "CONFLICT"},
	{"layout.ErrRetryConflict", layout.ErrRetryConflict, 409, "CONFLICT"},
	{"layout.ErrLegacyRevision", layout.ErrLegacyRevision, 409, "CONFLICT"},
	{"layout.ErrStoreUnavailable", layout.ErrStoreUnavailable, 503, "UNAVAILABLE"},
	{"schedule.ErrNotFound", schedule.ErrNotFound, 404, "NOT_FOUND"},
	{"schedule.ErrExists", schedule.ErrExists, 409, "CONFLICT"},
	{"schedule.ErrCreatorUnresolved", schedule.ErrCreatorUnresolved, 409, "CONFLICT"},
	{"schedule.ErrRunNowUnavailable", schedule.ErrRunNowUnavailable, 503, "UNAVAILABLE"},
	{"schedule.ErrForbidden", schedule.ErrForbidden, 403, "FORBIDDEN"},
	{"schedule.ErrNotAuthorizedWorkflow", schedule.ErrNotAuthorizedWorkflow, 403, "FORBIDDEN"},
	{"schedule.ErrInvalidCron", schedule.ErrInvalidCron, 400, "BAD_REQUEST"},
	{"schedule.ErrInvalidTimezone", schedule.ErrInvalidTimezone, 400, "BAD_REQUEST"},
	{"schedule.ErrEmptyWorkflow", schedule.ErrEmptyWorkflow, 400, "BAD_REQUEST"},
	{"schedule.ErrDepartmentNotMember", schedule.ErrDepartmentNotMember, 400, "BAD_REQUEST"},
	{"schedule.ErrQuotaExceeded", schedule.ErrQuotaExceeded, 400, "BAD_REQUEST"},
	{"schedule.ErrIntervalTooFrequent", schedule.ErrIntervalTooFrequent, 400, "BAD_REQUEST"},
	{"notification.ErrNotFound", notification.ErrNotFound, 404, "NOT_FOUND"},
	{"settings.ErrInvalid", settings.ErrInvalid, 400, "INVALID_SETTINGS"},
}

// Error: every sentinel the old mappers handled keeps its status and code,
// bare and wrapped.
func TestClassify_MatchesLegacyMapperTable(t *testing.T) {
	for _, tc := range legacyMapperTable {
		t.Run(tc.name, func(t *testing.T) {
			want := Classification{Status: tc.status, Code: tc.code}
			assert.Equal(t, want, Classify(tc.err))
			assert.Equal(t, want, Classify(fmt.Errorf("context: %w", tc.err)), "wrapped")
		})
	}
}

// The task's global table order, rather than an error's wrapping order,
// determines which classification wins when multiple sentinels are present.
func TestClassify_TablePrecedence(t *testing.T) {
	ordered := []error{
		instance.ErrInteractiveTurnInProgress, instance.ErrNotInteractiveWait,
		identity.ErrUnauthenticated,
		identity.ErrForbidden, workflow.ErrUnauthorized, schedule.ErrForbidden, schedule.ErrNotAuthorizedWorkflow,
		identity.ErrNotFound, instance.ErrNotFound, workflow.ErrNotFound, workflow.ErrInvalidName,
		workflow.ErrFileNotFound, schedule.ErrNotFound, notification.ErrNotFound,
		identity.ErrInvalidLabel, instance.ErrInvalidRole, settings.ErrInvalid,
		workflow.ErrInvalidVisibility, workflow.ErrInvalidStatsRange, workflow.ErrInvalidFilePath,
		workflow.ErrInvalidLibPath, engine.ErrInvalidDepartmentOverride, schedule.ErrInvalidCron,
		schedule.ErrInvalidTimezone, schedule.ErrEmptyWorkflow, schedule.ErrDepartmentNotMember,
		schedule.ErrQuotaExceeded, schedule.ErrIntervalTooFrequent,
		instance.ErrBootstrapAdminProtected, instance.ErrLastAdmin,
		instance.ErrNotRunning, instance.ErrNotPaused, instance.ErrNotFailed, instance.ErrNotQueued,
		instance.ErrNotWaiting, instance.ErrCannotCancel, instance.ErrCannotRetry, instance.ErrCannotRerun,
		workflow.ErrSharedReadOnly, workflow.ErrAlreadyExists, workflow.ErrHasRunningInstances,
		engine.ErrNotResolutionSession, layout.ErrRevisionConflict, layout.ErrRetryConflict,
		layout.ErrLegacyRevision, schedule.ErrExists, schedule.ErrCreatorUnresolved,
		engine.ErrGroupExecutionUnsupported,
		workflow.ErrMutationPending, layout.ErrStoreUnavailable, schedule.ErrRunNowUnavailable,
	}
	for i, first := range ordered {
		for _, second := range ordered[i+1:] {
			assert.Equal(t, Classify(first), Classify(errors.Join(second, first)),
				"%v must precede %v", first, second)
		}
	}
}

// Error: unknown errors and nil are 500 INTERNAL_ERROR.
func TestClassify_UnknownIsInternalError(t *testing.T) {
	want := Classification{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR"}
	assert.Equal(t, want, Classify(errors.New("boom")))
	assert.Equal(t, want, Classify(nil))
	assert.Equal(t, want, Classify(errors.New(instance.ErrNotFound.Error())), "same text is not the sentinel")
}

// Edge: a sentinel the caller did not list stays 500, even though the full
// table knows it — a handler never starts answering 409 where it answered 500.
func TestClassifyKnown_UnlistedSentinelStaysInternal(t *testing.T) {
	assert.Equal(t, Classification{500, "INTERNAL_ERROR"}, ClassifyKnown(instance.ErrLastAdmin, instance.ErrNotFound))
	assert.Equal(t, Classification{404, "NOT_FOUND"}, ClassifyKnown(fmt.Errorf("x: %w", instance.ErrNotFound), instance.ErrNotFound))
	assert.Equal(t, Classification{500, "INTERNAL_ERROR"}, ClassifyKnown(nil, instance.ErrNotFound))
	assert.Equal(t, Classification{500, "INTERNAL_ERROR"}, ClassifyKnown(instance.ErrNotFound))
}

// Edge: an error carrying two sentinels follows the caller's order.
func TestClassifyKnown_CallerPrecedence(t *testing.T) {
	both := fmt.Errorf("%w; %w", workflow.ErrSharedReadOnly, workflow.ErrMutationPending)
	assert.Equal(t, 409, ClassifyKnown(both, workflow.ErrSharedReadOnly, workflow.ErrMutationPending).Status)
	assert.Equal(t, 503, ClassifyKnown(both, workflow.ErrMutationPending, workflow.ErrSharedReadOnly).Status)
}

// Success: every code the classifier emits maps back to exactly one status;
// unknown codes are 500.
func TestStatusForCode_InverseOfTable(t *testing.T) {
	for _, tc := range legacyMapperTable {
		assert.Equal(t, tc.status, StatusForCode(tc.code), tc.code)
	}
	assert.Equal(t, 500, StatusForCode("INTERNAL_ERROR"))
	assert.Equal(t, 500, StatusForCode("NO_SUCH_CODE"))
}
