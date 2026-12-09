package mcp

import (
	"errors"
	"fmt"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/schedule"
)

// scheduleSentinelCodes is the complete set of exported schedule sentinels that
// may reach a transport, with the code adapter/http/schedule_handler.go:
// writeScheduleError gives each. Adding an exported sentinel to domain/schedule
// MUST add it here AND to scheduleToolError / writeScheduleError.
var scheduleSentinelCodes = []struct {
	name    string
	err     error
	code    string
	message string
}{
	{"ErrNotFound", schedule.ErrNotFound, "NOT_FOUND", `schedule "x": schedule not found`},
	{"ErrExists", schedule.ErrExists, "CONFLICT", `schedule "x": schedule already exists`},
	{"ErrCreatorUnresolved", schedule.ErrCreatorUnresolved, "CONFLICT", `schedule "x": schedule: creator identity could not be resolved`},
	{"ErrRunNowUnavailable", schedule.ErrRunNowUnavailable, "UNAVAILABLE", sanitizedInternalMessage},
	{"ErrForbidden", schedule.ErrForbidden, "FORBIDDEN", `schedule "x": schedule: forbidden`},
	{"ErrNotAuthorizedWorkflow", schedule.ErrNotAuthorizedWorkflow, "FORBIDDEN", `schedule "x": schedule: cannot schedule a workflow you may not trigger`},
	{"ErrInvalidCron", schedule.ErrInvalidCron, "BAD_REQUEST", `schedule "x": schedule: invalid cron expression`},
	{"ErrInvalidTimezone", schedule.ErrInvalidTimezone, "BAD_REQUEST", `schedule "x": schedule: invalid timezone`},
	{"ErrEmptyWorkflow", schedule.ErrEmptyWorkflow, "BAD_REQUEST", `schedule "x": schedule: workflow name must not be empty`},
	{"ErrDepartmentNotMember", schedule.ErrDepartmentNotMember, "BAD_REQUEST", `schedule "x": schedule: department must be one of your departments`},
	{"ErrQuotaExceeded", schedule.ErrQuotaExceeded, "BAD_REQUEST", `schedule "x": schedule: per-user schedule quota exceeded`},
	{"ErrIntervalTooFrequent", schedule.ErrIntervalTooFrequent, "BAD_REQUEST", `schedule "x": schedule: cron interval is finer than the allowed minimum`},
}

// resultText returns the first text content of a tool result (shared with the
// connection and profile tests in this package).
func resultText(t *testing.T, res *gomcp.CallToolResult) string {
	t.Helper()
	require.NotNil(t, res)
	require.NotEmpty(t, res.Content)
	tc, ok := res.Content[0].(gomcp.TextContent)
	require.True(t, ok, "expected TextContent")
	return tc.Text
}

// Every sentinel (wrapped, as the service returns it) carries REST's code; 4xx
// messages are the sentinel text REST forwards, the 503 is sanitized like REST
// WriteError.
func TestScheduleToolError_EverySentinelHasRESTCode(t *testing.T) {
	for _, s := range scheduleSentinelCodes {
		t.Run(s.name, func(t *testing.T) {
			wrapped := fmt.Errorf("schedule %q: %w", "x", s.err)
			got := adminCodedDetail(t, scheduleToolError(wrapped))
			require.Equal(t, s.code, got.Code)
			require.Equal(t, s.message, got.Message)
		})
	}
}

func TestScheduleToolError_UnknownIsSanitizedInternal(t *testing.T) {
	got := adminCodedDetail(t, scheduleToolError(errors.New("sqlite: /SYNTHETIC/path locked")))
	require.Equal(t, "INTERNAL_ERROR", got.Code)
	require.Equal(t, sanitizedInternalMessage, got.Message)
}

// The expected codes above are a boundary check, not a second implementation:
// every sentinel must also agree with the shared classification both
// transports render, and the 4xx/5xx split decides whether text is forwarded.
func TestScheduleToolError_AgreesWithSharedClassification(t *testing.T) {
	for _, s := range scheduleSentinelCodes {
		t.Run(s.name, func(t *testing.T) {
			wrapped := fmt.Errorf("schedule %q: %w", "x", s.err)
			class := apimap.ClassifySchedule(wrapped)
			got := adminCodedDetail(t, scheduleToolError(wrapped))
			require.Equal(t, class.Code, got.Code)
			if class.Status >= 500 {
				require.Equal(t, sanitizedInternalMessage, got.Message, "5xx text is never forwarded")
			} else {
				require.Equal(t, wrapped.Error(), got.Message)
			}
		})
	}
}

func TestScheduleToolError_PrecedenceMatchesSharedPolicy(t *testing.T) {
	both := fmt.Errorf("%w: %w", schedule.ErrInvalidCron, schedule.ErrNotFound)
	require.Equal(t, apimap.ClassifySchedule(both).Code, adminCodedDetail(t, scheduleToolError(both)).Code)
	require.Equal(t, "NOT_FOUND", adminCodedDetail(t, scheduleToolError(both)).Code)
}
