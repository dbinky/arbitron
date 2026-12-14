package apimap_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/workflow"
)

// The schedule policy is the contract both transports render.
func TestClassifySchedule_EverySentinel(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{schedule.ErrNotFound, http.StatusNotFound, "NOT_FOUND"},
		{schedule.ErrExists, http.StatusConflict, "CONFLICT"},
		{schedule.ErrCreatorUnresolved, http.StatusConflict, "CONFLICT"},
		{schedule.ErrRunNowUnavailable, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{schedule.ErrForbidden, http.StatusForbidden, "FORBIDDEN"},
		{schedule.ErrNotAuthorizedWorkflow, http.StatusForbidden, "FORBIDDEN"},
		{schedule.ErrInvalidCron, http.StatusBadRequest, "BAD_REQUEST"},
		{schedule.ErrInvalidTimezone, http.StatusBadRequest, "BAD_REQUEST"},
		{schedule.ErrEmptyWorkflow, http.StatusBadRequest, "BAD_REQUEST"},
		{schedule.ErrDepartmentNotMember, http.StatusBadRequest, "BAD_REQUEST"},
		{schedule.ErrQuotaExceeded, http.StatusBadRequest, "BAD_REQUEST"},
		{schedule.ErrIntervalTooFrequent, http.StatusBadRequest, "BAD_REQUEST"},
		{workflow.ErrNotFound, http.StatusNotFound, "NOT_FOUND"}, // G-31: run-now on a missing workflow
	} {
		wrapped := fmt.Errorf("schedule %q: %w", "x", tc.err)
		assert.Equal(t, apimap.Classification{Status: tc.status, Code: tc.code}, apimap.ClassifySchedule(wrapped), tc.err.Error())
	}
}

// Precedence is the list order: a chain carrying two sentinels takes the
// earlier one, exactly as the REST handler always did.
func TestClassifySchedule_Precedence(t *testing.T) {
	both := fmt.Errorf("%w: %w", schedule.ErrInvalidCron, schedule.ErrNotFound)
	assert.Equal(t, "NOT_FOUND", apimap.ClassifySchedule(both).Code)
	forbiddenAndCron := fmt.Errorf("%w: %w", schedule.ErrInvalidCron, schedule.ErrForbidden)
	assert.Equal(t, "FORBIDDEN", apimap.ClassifySchedule(forbiddenAndCron).Code)
}

// An error the schedule operations never handled is 500 even when the full
// table knows it for another domain, and nil is 500 too.
func TestClassifySchedule_FallbackIsInternal(t *testing.T) {
	internal := apimap.Classification{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR"}
	assert.Equal(t, internal, apimap.ClassifySchedule(errors.New("sqlite: locked")))
	assert.Equal(t, internal, apimap.ClassifySchedule(instance.ErrNotFound), "known elsewhere, not handled by schedules")
	assert.Equal(t, internal, apimap.ClassifySchedule(nil))
	assert.Equal(t, http.StatusNotFound, apimap.Classify(instance.ErrNotFound).Status, "the full table still knows it")
}
