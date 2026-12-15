package apimap_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/workflow"
)

func TestAuditEvents_NilIsEmptyArray(t *testing.T) {
	b, err := json.Marshal(apimap.AuditEvents(nil))
	require.NoError(t, err)
	assert.Equal(t, `[]`, string(b))
}

func TestAuditEvents_DetailAndTimeMapping(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	events := []audit.Event{
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e1"), OccurredAt: at, ActorID: "system", Action: "workflow.archive", Target: "wf", Detail: ""},
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e2"), OccurredAt: at, ActorID: "u1", Action: "workflow.rename", Target: "wf", Detail: `{"from":"a","to":"wf"}`},
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e3"), OccurredAt: at, ActorID: "u1", Action: "workflow.edit_shared", Target: "wf", Detail: "not-json"},
	}
	b, err := json.Marshal(apimap.AuditEvents(events))
	require.NoError(t, err)
	assert.JSONEq(t, `[
		{"id":"00000000-0000-0000-0000-0000000000e1","occurredAt":"2026-06-01T10:00:00Z","actorId":"system","action":"workflow.archive","target":"wf","detail":{}},
		{"id":"00000000-0000-0000-0000-0000000000e2","occurredAt":"2026-06-01T10:00:00Z","actorId":"u1","action":"workflow.rename","target":"wf","detail":{"from":"a","to":"wf"}},
		{"id":"00000000-0000-0000-0000-0000000000e3","occurredAt":"2026-06-01T10:00:00Z","actorId":"u1","action":"workflow.edit_shared","target":"wf","detail":"not-json"}]`, string(b))
}

func TestGroupView_ByteIdenticalToDomainMarshal(t *testing.T) {
	full := &workflow.GroupView{
		NodeID: "fan", Label: "Fan <out> & in", Entrypoint: true,
		Config: workflow.GroupConfig{
			Form:               workflow.GroupFormBranches,
			Tasks:              []workflow.GroupTask{{Key: "a", Entry: "a1"}},
			CompletionRule:     workflow.GroupRuleAllSucceed,
			UnfinishedBehavior: workflow.GroupUnfinishedCancel,
			GatherMode:         workflow.GroupGatherResults,
		},
		SuccessTarget: "done", FailureTarget: "failed",
		Bodies:     map[string][]string{"a": {"a1"}},
		Nested:     []string{"inner"},
		Parent:     &workflow.BodyOwner{GroupNodeID: "outer", TaskKey: "x"},
		Advisories: []workflow.ValidationError{{Code: "GROUP_X", Message: "m", NodeID: "fan", EdgeIdx: 2, Severity: "warning", TaskKey: "a"}},
	}
	minimal := &workflow.GroupView{NodeID: "g", Config: workflow.GroupConfig{Form: workflow.GroupFormWorkflows}}
	for _, v := range []*workflow.GroupView{full, minimal} {
		dto, err := apimap.GroupView(v)
		require.NoError(t, err)
		want, err := json.Marshal(v)
		require.NoError(t, err)
		got, err := json.Marshal(dto)
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got), "REST must emit the same bytes MCP marshals for the domain view")
	}
}

func TestGroupViews_NilIsEmptyArray(t *testing.T) {
	got, err := apimap.GroupViews(nil)
	require.NoError(t, err)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, `[]`, string(b))
}

func TestGroupViews_KeepsEveryViewInOrder(t *testing.T) {
	in := []workflow.GroupView{{NodeID: "b"}, {NodeID: "a"}, {NodeID: "c"}}
	got, err := apimap.GroupViews(in)
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, []string{"b", "a", "c"}, []string{got[0].NodeID, got[1].NodeID, got[2].NodeID})
}

func TestGroupView_NilViewIsAnError(t *testing.T) {
	_, err := apimap.GroupView(nil)
	assert.Error(t, err)
}

func TestGroupDeleteResult_ByteIdenticalToDomainMarshal(t *testing.T) {
	for _, r := range []*workflow.GroupDeleteResult{{NodeID: "fan", RetainedNodes: []string{"a1", "done"}}, {NodeID: "fan"}} {
		want, err := json.Marshal(r)
		require.NoError(t, err)
		got, err := json.Marshal(apimap.GroupDeleteResult(r))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got))
	}
}
