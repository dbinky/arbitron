package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// legacyErrorResponse is one (status, code, message) a REST error mapper wrote
// before phase 1 task 5. Messages for status >= 500 are the generic
// "internal server error" WriteError substitutes.
type legacyErrorResponse struct {
	name    string
	write   func(http.ResponseWriter, error)
	err     error
	status  int
	code    string
	message string
}

const (
	internalMsg = "internal server error"
	pendingMsg  = "workflow destination is awaiting durable mutation recovery; retry shortly"
)

func writeEngine(w http.ResponseWriter, err error) {
	WriteError(w, mapEngineError(err), mapEngineErrorCode(err), err.Error())
}

func writeLayout(w http.ResponseWriter, err error) {
	writeLayoutError(w, err, "layout target not found")
}

func writeSharedOrNotFound(w http.ResponseWriter, err error) {
	if !writeSharedReadOnlyOrNotFound(w, "wf", err) {
		WriteError(w, http.StatusTeapot, "UNHANDLED", "unhandled")
	}
}

func writePending(w http.ResponseWriter, err error) {
	if !writeMutationPending(w, err) {
		WriteError(w, http.StatusTeapot, "UNHANDLED", "unhandled")
	}
}

func legacyErrorResponses() []legacyErrorResponse {
	boom := errors.New("boom")
	wrap := func(e error) error { return fmt.Errorf("ctx: %w", e) }
	rows := []legacyErrorResponse{
		// mapEngineError / mapEngineErrorCode
		{"engine/not-found", writeEngine, instance.ErrNotFound, 404, "NOT_FOUND", instance.ErrNotFound.Error()},
		{"engine/forbidden", writeEngine, instance.ErrForbidden, 403, "FORBIDDEN", instance.ErrForbidden.Error()},
		{"engine/last-admin-unmapped", writeEngine, instance.ErrLastAdmin, 500, "INTERNAL_ERROR", internalMsg},
		{"engine/unknown", writeEngine, boom, 500, "INTERNAL_ERROR", internalMsg},

		// writeScheduleError
		{"schedule/not-found", writeScheduleError, schedule.ErrNotFound, 404, "NOT_FOUND", schedule.ErrNotFound.Error()},
		{"schedule/exists", writeScheduleError, schedule.ErrExists, 409, "CONFLICT", schedule.ErrExists.Error()},
		{"schedule/creator", writeScheduleError, schedule.ErrCreatorUnresolved, 409, "CONFLICT", schedule.ErrCreatorUnresolved.Error()},
		{"schedule/run-now", writeScheduleError, schedule.ErrRunNowUnavailable, 503, "UNAVAILABLE", internalMsg},
		{"schedule/forbidden", writeScheduleError, schedule.ErrForbidden, 403, "FORBIDDEN", schedule.ErrForbidden.Error()},
		{"schedule/not-authorized", writeScheduleError, schedule.ErrNotAuthorizedWorkflow, 403, "FORBIDDEN", schedule.ErrNotAuthorizedWorkflow.Error()},
		{"schedule/cron", writeScheduleError, wrap(schedule.ErrInvalidCron), 400, "BAD_REQUEST", "ctx: " + schedule.ErrInvalidCron.Error()},
		{"schedule/tz", writeScheduleError, schedule.ErrInvalidTimezone, 400, "BAD_REQUEST", schedule.ErrInvalidTimezone.Error()},
		{"schedule/empty", writeScheduleError, schedule.ErrEmptyWorkflow, 400, "BAD_REQUEST", schedule.ErrEmptyWorkflow.Error()},
		{"schedule/dept", writeScheduleError, schedule.ErrDepartmentNotMember, 400, "BAD_REQUEST", schedule.ErrDepartmentNotMember.Error()},
		{"schedule/quota", writeScheduleError, schedule.ErrQuotaExceeded, 400, "BAD_REQUEST", schedule.ErrQuotaExceeded.Error()},
		{"schedule/interval", writeScheduleError, schedule.ErrIntervalTooFrequent, 400, "BAD_REQUEST", schedule.ErrIntervalTooFrequent.Error()},
		{"schedule/identity-forbidden-unmapped", writeScheduleError, identity.ErrForbidden, 500, "INTERNAL_ERROR", internalMsg},
		{"schedule/unknown", writeScheduleError, boom, 500, "INTERNAL_ERROR", internalMsg},

		// writeTokenError (local override: unknown code "INTERNAL")
		{"token/label", writeTokenError, identity.ErrInvalidLabel, 400, "INVALID_LABEL", "label is required"},
		{"token/unauthenticated", writeTokenError, identity.ErrUnauthenticated, 401, "UNAUTHENTICATED", "authentication required"},
		{"token/not-found", writeTokenError, wrap(identity.ErrNotFound), 404, "NOT_FOUND", "token not found"},
		{"token/unknown", writeTokenError, boom, 500, "INTERNAL", internalMsg},

		// writeUserError (local override: unknown code "INTERNAL")
		{"user/unauthenticated", writeUserError, instance.ErrUnauthenticated, 401, "UNAUTHENTICATED", "authentication required"},
		{"user/forbidden", writeUserError, instance.ErrForbidden, 403, "FORBIDDEN", "admin only"},
		{"user/role", writeUserError, instance.ErrInvalidRole, 400, "INVALID_ROLE", "role must be 'user' or 'admin'"},
		{"user/not-found", writeUserError, instance.ErrNotFound, 404, "NOT_FOUND", "user not found"},
		{"user/bootstrap", writeUserError, instance.ErrBootstrapAdminProtected, 409, "BOOTSTRAP_ADMIN", "cannot demote a bootstrap admin"},
		{"user/last-admin", writeUserError, instance.ErrLastAdmin, 409, "LAST_ADMIN", "cannot demote the last admin"},
		{"user/unknown", writeUserError, boom, 500, "INTERNAL", internalMsg},

		// writeSystemSettingsError (local override: unknown code "INTERNAL")
		{"settings/unauthenticated", writeSystemSettingsError, identity.ErrUnauthenticated, 401, "UNAUTHENTICATED", "authentication required"},
		{"settings/forbidden", writeSystemSettingsError, identity.ErrForbidden, 403, "FORBIDDEN", "admin only"},
		{"settings/invalid", writeSystemSettingsError, wrap(settings.ErrInvalid), 400, "INVALID_SETTINGS", "ctx: " + settings.ErrInvalid.Error()},
		{"settings/unknown", writeSystemSettingsError, boom, 500, "INTERNAL", internalMsg},

		// writeLayoutError
		{"layout/wf-not-found", writeLayout, workflow.ErrNotFound, 404, "NOT_FOUND", "layout target not found"},
		{"layout/inst-not-found", writeLayout, instance.ErrNotFound, 404, "NOT_FOUND", "layout target not found"},
		{"layout/unauthenticated", writeLayout, identity.ErrUnauthenticated, 401, "UNAUTHENTICATED", "authentication required"},
		{"layout/forbidden", writeLayout, identity.ErrForbidden, 403, "FORBIDDEN", identity.ErrForbidden.Error()},
		{"layout/unauthorized", writeLayout, workflow.ErrUnauthorized, 403, "FORBIDDEN", workflow.ErrUnauthorized.Error()},
		{"layout/shared", writeLayout, workflow.ErrSharedReadOnly, 409, "CONFLICT", workflow.ErrSharedReadOnly.Error()},
		{"layout/revision", writeLayout, layout.ErrRevisionConflict, 409, "CONFLICT", layout.ErrRevisionConflict.Error()},
		{"layout/retry", writeLayout, layout.ErrRetryConflict, 409, "CONFLICT", layout.ErrRetryConflict.Error()},
		{"layout/legacy", writeLayout, layout.ErrLegacyRevision, 409, "CONFLICT", layout.ErrLegacyRevision.Error()},
		{"layout/pending", writeLayout, wrap(workflow.ErrMutationPending), 503, "UNAVAILABLE", pendingMsg},
		{"layout/store", writeLayout, layout.ErrStoreUnavailable, 503, "UNAVAILABLE", internalMsg},
		{"layout/conflict-before-pending", writeLayout, fmt.Errorf("%w; %w", layout.ErrRetryConflict, workflow.ErrMutationPending), 409, "CONFLICT", layout.ErrRetryConflict.Error() + "; " + workflow.ErrMutationPending.Error()},
		{"layout/unknown", writeLayout, boom, 500, "INTERNAL_ERROR", internalMsg},

		// writeMutationPending
		{"pending/match", writePending, workflow.ErrMutationPending, 503, "UNAVAILABLE", pendingMsg},
		{"pending/other", writePending, layout.ErrStoreUnavailable, 418, "UNHANDLED", "unhandled"},

		// writeSharedReadOnlyOrNotFound
		{"shared/pending", writeSharedOrNotFound, workflow.ErrMutationPending, 503, "UNAVAILABLE", pendingMsg},
		{"shared/read-only", writeSharedOrNotFound, workflow.ErrSharedReadOnly, 409, "CONFLICT", workflow.ErrSharedReadOnly.Error()},
		{"shared/not-found", writeSharedOrNotFound, workflow.ErrNotFound, 404, "NOT_FOUND", "workflow not found: wf"},
		{"shared/other", writeSharedOrNotFound, workflow.ErrAlreadyExists, 418, "UNHANDLED", "unhandled"},
	}
	for _, s := range []error{instance.ErrNotRunning, instance.ErrNotPaused, instance.ErrNotFailed, instance.ErrNotQueued,
		instance.ErrNotWaiting, instance.ErrCannotCancel, instance.ErrCannotRetry, instance.ErrCannotRerun} {
		rows = append(rows, legacyErrorResponse{"engine/" + s.Error(), writeEngine, wrap(s), 409, "CONFLICT", "ctx: " + s.Error()})
	}
	return rows
}

// Error: every REST error mapper writes exactly the status, code and message
// it wrote before delegating to apimap.ClassifyKnown.
func TestErrorMappers_LegacyResponses(t *testing.T) {
	for _, tc := range legacyErrorResponses() {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.write(rec, tc.err)
			require.Equal(t, tc.status, rec.Code)
			var body ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tc.code, body.Code)
			assert.Equal(t, tc.message, body.Error)
		})
	}
}

// classifierDelegates are the REST error mappers that must classify through
// apimap and may not match sentinels themselves.
var classifierDelegates = map[string]bool{
	"mapEngineError":                true,
	"mapEngineErrorCode":            true,
	"writeScheduleError":            true,
	"writeTokenError":               true,
	"writeUserError":                true,
	"writeSystemSettingsError":      true,
	"writeLayoutError":              true,
	"writeMutationPending":          true,
	"writeSharedReadOnlyOrNotFound": true,
}

// TestErrorMappers_DelegateToClassifier fails while any named mapper keeps its
// own sentinel switch instead of calling apimap.ClassifyKnown/Classify (or an
// operation policy built on them, apimap.ClassifySchedule).
func TestErrorMappers_DelegateToClassifier(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	require.NoError(t, err)
	found := map[string]bool{}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				d, ok := decl.(*ast.FuncDecl)
				if !ok || d.Recv != nil || d.Body == nil {
					continue
				}
				if !classifierDelegates[d.Name.Name] {
					continue
				}
				found[d.Name.Name] = true
				classifies, isCalls := false, 0
				ast.Inspect(d.Body, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := c.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					pkg, ok := sel.X.(*ast.Ident)
					if !ok {
						return true
					}
					if pkg.Name == "apimap" && (sel.Sel.Name == "ClassifyKnown" || sel.Sel.Name == "Classify" || sel.Sel.Name == "ClassifySchedule") {
						classifies = true
					}
					if pkg.Name == "errors" && sel.Sel.Name == "Is" {
						isCalls++
					}
					return true
				})
				assert.True(t, classifies, "%s must classify through apimap.ClassifyKnown", d.Name.Name)
				assert.Zero(t, isCalls, "%s still matches sentinels itself", d.Name.Name)
			}
		}
	}
	for name := range classifierDelegates {
		assert.True(t, found[name], "%s not found; update classifierDelegates", name)
	}
}
