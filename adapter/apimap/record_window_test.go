package apimap_test

import (
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func checkStableWindow[T any](t *testing.T, window func([]T, apimap.Window) []T, makeItem func(uuid.UUID, time.Time) T, id func(T) uuid.UUID, descending bool) {
	t.Helper()
	a := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	b := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	c := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	at := time.Date(2026, 12, 4, 0, 0, 0, 100, time.UTC)
	input := []T{makeItem(c, at.Add(time.Nanosecond)), makeItem(b, at), makeItem(a, at)}
	original := append([]T{}, input...)
	ids := func(items []T) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(items))
		for _, item := range items {
			out = append(out, id(item))
		}
		return out
	}
	expected := []uuid.UUID{a, b, c}
	if descending {
		expected = []uuid.UUID{c, a, b}
	}
	assert.Equal(t, []uuid.UUID{c, b, a}, ids(window(input, apimap.Window{})))
	assert.Nil(t, window(nil, apimap.Window{}))
	for _, items := range [][]T{nil, {}} {
		out := window(items, apimap.Window{Limit: intp(1)})
		require.NotNil(t, out)
		assert.Empty(t, out)
	}
	assert.Equal(t, expected, ids(window(input, apimap.Window{Limit: intp(9)})))
	assert.Equal(t, expected[1:], ids(window(input, apimap.Window{Offset: 1})))
	assert.Equal(t, expected[1:2], ids(window(input, apimap.Window{Limit: intp(1), Offset: 1})))
	out := window(input, apimap.Window{Offset: 99})
	require.NotNil(t, out)
	assert.Empty(t, out)
	out = window(input, apimap.Window{Limit: intp(3)})
	out[0] = makeItem(uuid.Nil, time.Time{})
	assert.Equal(t, original, input, "sort and output must not mutate or alias the producer")
}

func TestStableListWindows(t *testing.T) {
	t.Run("nodes", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowNodeExecutions, func(id uuid.UUID, at time.Time) instance.NodeExecution {
			return instance.NodeExecution{ID: id, StartedAt: at}
		}, func(v instance.NodeExecution) uuid.UUID { return v.ID }, false)
	})
	t.Run("snapshots", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowVariableSnapshots, func(id uuid.UUID, at time.Time) instance.VariableSnapshot {
			return instance.VariableSnapshot{ID: id, CapturedAt: at}
		}, func(v instance.VariableSnapshot) uuid.UUID { return v.ID }, false)
	})
	t.Run("interventions", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowInterventions, func(id uuid.UUID, at time.Time) instance.Intervention {
			return instance.Intervention{ID: id, CreatedAt: at}
		}, func(v instance.Intervention) uuid.UUID { return v.ID }, false)
	})
	t.Run("audit", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowAuditEvents, func(id uuid.UUID, at time.Time) audit.Event { return audit.Event{ID: id, OccurredAt: at} }, func(v audit.Event) uuid.UUID { return v.ID }, true)
	})
	t.Run("users", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowUsers, func(id uuid.UUID, at time.Time) instance.User { return instance.User{ID: id, CreatedAt: at} }, func(v instance.User) uuid.UUID { return v.ID }, false)
	})
	t.Run("tokens", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowTokens, func(id uuid.UUID, at time.Time) identity.Token { return identity.Token{ID: id, CreatedAt: at} }, func(v identity.Token) uuid.UUID { return v.ID }, true)
	})
	t.Run("schedules", func(t *testing.T) {
		checkStableWindow(t, apimap.WindowSchedules, func(id uuid.UUID, at time.Time) schedule.Schedule { return schedule.Schedule{ID: id, CreatedAt: at} }, func(v schedule.Schedule) uuid.UUID { return v.ID }, true)
	})
}
