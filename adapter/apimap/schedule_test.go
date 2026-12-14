package apimap

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/schedule"
)

func scheduleFixture() schedule.Schedule {
	fired := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("X", 3600))
	return schedule.Schedule{
		ID:           uuid.MustParse("00000000-0000-0000-0000-00000000c001"),
		WorkflowID:   uuid.MustParse("00000000-0000-0000-0000-00000000c002"),
		WorkflowName: "wf", CronExpr: "0 0 1 1 *", Timezone: "Europe/Paris",
		CreatorID:  uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		Department: "eng", Enabled: true, Variables: map[string]any{"topic": "x", "n": float64(2)}, LastFiredAt: &fired,
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("Y", -7200)),
		UpdatedAt: time.Date(2026, 1, 1, 0, 0, 1, 500, time.UTC),
	}
}

func TestSchedule_MatchesWireMapBytes(t *testing.T) {
	s := scheduleFixture()
	want, err := json.Marshal(s.WireMap())
	require.NoError(t, err)
	got, err := json.Marshal(Schedule(&s))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
	assert.Contains(t, string(got), `"lastFiredAt":"2026-01-02T02:04:05.123456789Z"`)
}

func TestSchedule_NilOptionalsAreNull(t *testing.T) {
	s := scheduleFixture()
	s.LastFiredAt = nil
	s.Variables = nil
	assert.Equal(t, mustJSON(t, s.WireMap()), mustJSON(t, Schedule(&s)))
	assert.Contains(t, mustJSON(t, Schedule(&s)), `"lastFiredAt":null`)
	assert.Contains(t, mustJSON(t, Schedule(&s)), `"variables":null`)
}

func TestScheduleList_EmptyIsArray(t *testing.T) {
	assert.Equal(t, `{"schedules":[]}`, mustJSON(t, ScheduleList(nil)))
}

func TestScheduleRunResult_LegacyShapes(t *testing.T) {
	assert.Equal(t, `{"fired":false}`, mustJSON(t, ScheduleRunResult(schedule.RunNowResult{Fired: false, InstanceID: uuid.New()})))
	id := uuid.MustParse("00000000-0000-0000-0000-00000000a001")
	assert.Equal(t, mustJSON(t, map[string]any{"instanceId": id.String(), "fired": true}), mustJSON(t, ScheduleRunResult(schedule.RunNowResult{Fired: true, InstanceID: id})))
}
