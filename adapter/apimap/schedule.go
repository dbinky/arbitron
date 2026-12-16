package apimap

import (
	"time"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/schedule"
)

// Schedule reproduces WireMap's UTC RFC3339Nano timestamps and null optionals.
func Schedule(s *schedule.Schedule) apidto.Schedule {
	var lastFired *string
	if s.LastFiredAt != nil {
		v := s.LastFiredAt.UTC().Format(time.RFC3339Nano)
		lastFired = &v
	}
	return apidto.Schedule{
		ID:           s.ID.String(),
		WorkflowID:   s.WorkflowID.String(),
		WorkflowName: s.WorkflowName,
		CronExpr:     s.CronExpr,
		Timezone:     s.Timezone,
		CreatorID:    s.CreatorID.String(),
		Department:   s.Department,
		Enabled:      s.Enabled,
		Variables:    s.Variables,
		LastFiredAt:  lastFired,
		CreatedAt:    s.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:    s.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

// ScheduleList builds the list envelope; Schedules is never nil.
func ScheduleList(in []schedule.Schedule) apidto.ScheduleList {
	out := make([]apidto.Schedule, 0, len(in))
	for i := range in {
		out = append(out, Schedule(&in[i]))
	}
	return apidto.ScheduleList{Schedules: out}
}

// ScheduleRunResult carries an instance ID only when fired.
func ScheduleRunResult(r schedule.RunNowResult) apidto.ScheduleRunResult {
	if !r.Fired {
		return apidto.ScheduleRunResult{Fired: false}
	}
	return apidto.ScheduleRunResult{Fired: true, InstanceID: r.InstanceID.String()}
}
