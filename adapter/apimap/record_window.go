package apimap

import (
	"sort"
	"time"

	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/schedule"
)

// orderedWindow sorts a copy of an authorized collection only for effective
// windows. Omitted windows preserve the legacy sequence and nil behavior.
func orderedWindow[T any](items []T, w Window, key func(T) (time.Time, string), descending bool) []T {
	if !w.Explicit() {
		return items
	}
	ordered := append([]T{}, items...)
	sort.Slice(ordered, func(i, j int) bool {
		a, aid := key(ordered[i])
		b, bid := key(ordered[j])
		if a.Equal(b) {
			return aid < bid
		}
		if descending {
			return b.Before(a)
		}
		return a.Before(b)
	})
	return ApplyWindow(ordered, w)
}

func WindowNodeExecutions(items []instance.NodeExecution, w Window) []instance.NodeExecution {
	return orderedWindow(items, w, func(v instance.NodeExecution) (time.Time, string) { return v.StartedAt, v.ID.String() }, false)
}
func WindowVariableSnapshots(items []instance.VariableSnapshot, w Window) []instance.VariableSnapshot {
	return orderedWindow(items, w, func(v instance.VariableSnapshot) (time.Time, string) { return v.CapturedAt, v.ID.String() }, false)
}
func WindowInterventions(items []instance.Intervention, w Window) []instance.Intervention {
	return orderedWindow(items, w, func(v instance.Intervention) (time.Time, string) { return v.CreatedAt, v.ID.String() }, false)
}
func WindowAuditEvents(items []audit.Event, w Window) []audit.Event {
	return orderedWindow(items, w, func(v audit.Event) (time.Time, string) { return v.OccurredAt, v.ID.String() }, true)
}
func WindowUsers(items []instance.User, w Window) []instance.User {
	return orderedWindow(items, w, func(v instance.User) (time.Time, string) { return v.CreatedAt, v.ID.String() }, false)
}
func WindowTokens(items []identity.Token, w Window) []identity.Token {
	return orderedWindow(items, w, func(v identity.Token) (time.Time, string) { return v.CreatedAt, v.ID.String() }, true)
}
func WindowSchedules(items []schedule.Schedule, w Window) []schedule.Schedule {
	return orderedWindow(items, w, func(v schedule.Schedule) (time.Time, string) { return v.CreatedAt, v.ID.String() }, true)
}
