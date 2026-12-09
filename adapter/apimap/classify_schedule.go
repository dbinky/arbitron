package apimap

import "github.com/arbitron/arbitron/domain/schedule"

// scheduleSentinels are the schedule sentinels the schedule operations map, in
// precedence order. Both transports render ClassifySchedule's answer, so the
// REST handler and the MCP tools cannot drift on which sentinels apply, in
// which order, or what code each gets. Anything else is 500 INTERNAL_ERROR.
var scheduleSentinels = []error{
	schedule.ErrNotFound,
	schedule.ErrExists,
	schedule.ErrCreatorUnresolved,
	schedule.ErrRunNowUnavailable,
	schedule.ErrForbidden,
	schedule.ErrNotAuthorizedWorkflow,
	schedule.ErrInvalidCron,
	schedule.ErrInvalidTimezone,
	schedule.ErrEmptyWorkflow,
	schedule.ErrDepartmentNotMember,
	schedule.ErrQuotaExceeded,
	schedule.ErrIntervalTooFrequent,
}

// ClassifySchedule classifies a schedule-operation error with the schedule
// policy: only the schedule sentinels above are handled (first match in that
// order wins) and every other error, including one the full table knows for
// another domain, is 500 INTERNAL_ERROR. The caller decides how to render the
// message; a 5xx message must never be forwarded.
func ClassifySchedule(err error) Classification {
	return ClassifyKnown(err, scheduleSentinels...)
}
