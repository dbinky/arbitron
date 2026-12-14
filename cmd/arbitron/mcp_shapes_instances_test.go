package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// Fixed ids and times: a mutating case seeds two stacks and the harness
// requires identical state on both.
var (
	instShapeOwner   = uuid.MustParse("00000000-0000-0000-0000-0000000000b0")
	instShapeDone    = uuid.MustParse("00000000-0000-0000-0000-0000000001a1")
	instShapeFailed  = uuid.MustParse("00000000-0000-0000-0000-0000000001a2")
	instShapeWaiting = uuid.MustParse("00000000-0000-0000-0000-0000000001a3")
	instShapePaused  = uuid.MustParse("00000000-0000-0000-0000-0000000001a4")
	instShapePublic  = uuid.MustParse("00000000-0000-0000-0000-0000000001a5")
	instShapeDept    = uuid.MustParse("00000000-0000-0000-0000-0000000001a7")
	instShapeChild   = uuid.MustParse("00000000-0000-0000-0000-0000000001a8")
	instShapeMissing = uuid.MustParse("00000000-0000-0000-0000-0000000001ff")
	instShapeExecID  = uuid.MustParse("00000000-0000-0000-0000-0000000002a1")
	instShapeSnapID  = uuid.MustParse("00000000-0000-0000-0000-0000000003a1")
	instShapeIvID    = uuid.MustParse("00000000-0000-0000-0000-0000000004a1")
	instShapeAt      = time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC)
)

const (
	instShapeWorkflow   = "shape-wf"
	instShapeOwnerEmail = "owner@example.invalid"
	instShapeBulkRuns   = 51 // one more than the old MCP default page
)

var instShapeTools = []string{
	"instance_list", "instance_get", "instance_trigger", "instance_pause", "instance_resume",
	"instance_cancel", "instance_retry", "instance_rerun", "instance_set_priority",
	"trace_get", "trace_get_node", "variables_get", "variables_history", "trace_interventions",
}

func TestMCPShapes_Instances(t *testing.T) {
	runShapeGroup(t, instShapeTools...)
}

// TestMCPDeps_InstanceListWired proves the composition root hands MCP the
// same list query REST uses, and that the dismissal filter reaches both sinks.
func TestMCPDeps_InstanceListWired(t *testing.T) {
	ds, _ := bootShapeStack(t)
	require.NotNil(t, ds.mcpDeps().InstanceList, "instance_list must receive the production InstanceListQuery")
	require.Same(t, ds.httpDeps().InstanceList, ds.mcpDeps().InstanceList, "MCP and REST must share one list query")

	seedInstShapeWorld(t, ds)
	ctx := adminCtxForLocalUser(t, ds)
	rest := restValue(t, shapeRouter(ds), ctx, shapeREST{Method: http.MethodGet, Target: "/instances"})
	mcp := mcpValue(t, newMCPServer(ds), ctx, "instance_list", map[string]any{})
	for surface, v := range map[string]any{"REST": rest, "MCP": mcp} {
		items := instShapeItemsByID(t, v)
		require.NotContains(t, items, instShapeDone.String(), "%s must hide the run the current user dismissed", surface)
		require.Contains(t, items, instShapePublic.String(), surface)
	}
}

func instShapeWorkflowDef() *workflow.Workflow {
	pos := workflow.NodePosition{X: 0, Y: 0}
	return &workflow.Workflow{
		Name:        instShapeWorkflow,
		Description: "Phase 5 instance shape fixture",
		Inputs:      []workflow.InputField{{Name: "topic", Type: "string", Required: true}},
		Nodes: []workflow.Node{
			{
				ID: "t1", Type: workflow.NodeTypeTransform, Label: "Set done", Entrypoint: true, Position: &pos,
				Config: workflow.NodeConfig{Operations: []workflow.Operation{{Variable: "done", Operation: "set", Value: true}}},
			},
			{
				ID: "hold", Type: workflow.NodeTypeTimerDelay, Label: "Hold run",
				Config: workflow.NodeConfig{DurationSeconds: "3600"},
			},
		},
		Edges: []workflow.Edge{{Source: "t1", Target: "hold"}},
	}
}

func instShapeSnapshot(t *testing.T) map[string]any {
	t.Helper()
	raw, err := json.Marshal(instShapeWorkflowDef())
	require.NoError(t, err)
	var snap map[string]any
	require.NoError(t, json.Unmarshal(raw, &snap))
	return snap
}

type instShapeRun struct {
	id         uuid.UUID
	state      instance.State
	visibility instance.Visibility
	parent     *uuid.UUID
}

func seedInstShapeOwner(t *testing.T, ds *domainStack) {
	t.Helper()
	email := instShapeOwnerEmail
	require.NoError(t, ds.userRepo.Create(context.Background(), &instance.User{
		ID: instShapeOwner, Email: &email, Username: "shape-owner", Role: identity.RoleUser,
	}))
}

func seedInstShapeRun(t *testing.T, ds *domainStack, r instShapeRun) {
	t.Helper()
	node := "t1"
	queued := instShapeAt
	inst := &instance.Instance{
		ID: r.id, OwnerID: instShapeOwner, WorkflowName: instShapeWorkflow,
		WorkflowSnapshot:  instShapeSnapshot(t),
		ModelPinsVersion:  instance.ModelPinsVersionSnapshot,
		ModelPins:         map[string]string{},
		State:             r.state,
		Priority:          instance.PriorityNormal,
		Variables:         map[string]any{"topic": "shape"},
		OriginalVariables: map[string]any{"topic": "shape"},
		QueuedAt:          &queued,
		Department:        "default",
		Visibility:        r.visibility,
		TriggerSource:     instance.OriginManual,
		CurrentNodeID:     &node,
	}
	if r.parent != nil {
		parent, spawnNode := *r.parent, "spawn"
		inst.ParentInstanceID = &parent
		inst.ParentNodeID = &spawnNode
		inst.SpawnMode = instance.SpawnModeFireAndForget
		inst.SpawnDepth = 1
	}
	require.NoError(t, ds.instanceRepo.Create(context.Background(), inst))
	// Create stamps server time; pin persisted fixture clocks for identical
	// mutation stacks rather than masking user/seed-owned fields.
	_, err := ds.db.ExecContext(context.Background(), "UPDATE instances SET created_at = ?, updated_at = ? WHERE id = ?",
		instShapeAt.Format(time.RFC3339), instShapeAt.Format(time.RFC3339), r.id.String())
	require.NoError(t, err)
}

func instShapeStateMap() shapeState {
	return shapeState{
		"done": instShapeDone.String(), "failed": instShapeFailed.String(), "waiting": instShapeWaiting.String(),
		"paused": instShapePaused.String(), "public": instShapePublic.String(), "dept": instShapeDept.String(),
		"child": instShapeChild.String(), "missing": instShapeMissing.String(),
	}
}

// seedInstShapeWorld seeds the owner, the shape workflow, one run per state
// the cases need, a node execution, a variable snapshot, an intervention, and
// a dismissal of the completed run by the REST "current user".
func seedInstShapeWorld(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	ctx := context.Background()
	seedInstShapeOwner(t, ds)
	require.NoError(t, ds.workflowSvc.Create(adminCtxForLocalUser(t, ds), instShapeWorkflow, instShapeWorkflowDef()))
	parent := instShapeDone
	for _, r := range []instShapeRun{
		{id: instShapeDone, state: instance.StateCompleted, visibility: instance.VisibilityPrivate},
		{id: instShapeFailed, state: instance.StateFailed, visibility: instance.VisibilityPrivate},
		{id: instShapeWaiting, state: instance.StateWaiting, visibility: instance.VisibilityPrivate},
		{id: instShapePaused, state: instance.StateWaiting, visibility: instance.VisibilityPrivate},
		{id: instShapePublic, state: instance.StateCompleted, visibility: instance.VisibilityPublic},
		{id: instShapeDept, state: instance.StateWaiting, visibility: instance.VisibilityDepartment},
		{id: instShapeChild, state: instance.StateCompleted, visibility: instance.VisibilityPrivate, parent: &parent},
	} {
		seedInstShapeRun(t, ds, r)
	}
	// Timer-paused: resuming returns it to waiting (future WaitingUntil), so no
	// node runs on either stack.
	until := time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, ds.instanceRepo.SetWaiting(ctx, instShapePaused, &until))
	require.NoError(t, ds.instanceRepo.UpdateState(ctx, instShapePaused, instance.StatePaused))

	finished := instShapeAt.Add(time.Minute)
	require.NoError(t, ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
		ID: instShapeExecID, InstanceID: instShapeDone, NodeID: "t1", Attempt: 1,
		Status: instance.NodeStatusSucceeded, ResolvedInputs: map[string]any{},
		Output: map[string]any{"done": true}, StartedAt: instShapeAt, CompletedAt: &finished,
	}))
	require.NoError(t, ds.snapshotRepo.Create(ctx, &instance.VariableSnapshot{
		ID: instShapeSnapID, InstanceID: instShapeDone, NodeID: "t1",
		Variables: map[string]any{"topic": "shape", "done": true}, CapturedAt: finished,
	}))
	detail := "normal -> high"
	require.NoError(t, adaptsqlite.NewInterventionRepo(ds.db).Create(ctx, &instance.Intervention{
		ID: instShapeIvID, InstanceID: instShapeDone, ActorUserID: localDefaultUser,
		Action: "set_priority", Detail: &detail, CreatedAt: finished,
	}))
	// These repositories stamp their clocks on insertion. Set the fixture
	// timestamps in storage so the real reads exercise the intended ordering.
	pinRecordTime := func(table, column string, id uuid.UUID, at time.Time) {
		t.Helper()
		_, err := ds.db.ExecContext(ctx, "UPDATE "+table+" SET "+column+" = ? WHERE id = ?", at.Format(time.RFC3339), id.String())
		require.NoError(t, err)
	}
	pinRecordTime("variable_snapshots", "captured_at", instShapeSnapID, finished)
	pinRecordTime("instance_interventions", "created_at", instShapeIvID, finished)
	// Insert the late record first, then a timestamp tie in reverse UUID
	// order. Explicit windows must sort by primary time and then ID, not
	// insertion order or the repositories' legacy omitted-window sequence.
	for _, r := range []struct {
		suffix int
		minute int
	}{{2, 3}, {4, 2}, {3, 2}} {
		at := instShapeAt.Add(time.Duration(r.minute) * time.Minute)
		idFor := func(prefix int) uuid.UUID {
			return uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012x", prefix+r.suffix))
		}
		node := fmt.Sprintf("t%d", r.suffix)
		require.NoError(t, ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
			ID: idFor(0x2a0), InstanceID: instShapeDone, NodeID: node, Attempt: 1,
			Status: instance.NodeStatusSucceeded, StartedAt: at,
			Output: map[string]any{"record": node},
		}))
		require.NoError(t, ds.snapshotRepo.Create(ctx, &instance.VariableSnapshot{
			ID: idFor(0x3a0), InstanceID: instShapeDone, NodeID: node,
			Variables: map[string]any{"record": node}, CapturedAt: at,
		}))
		pinRecordTime("variable_snapshots", "captured_at", idFor(0x3a0), at)
		require.NoError(t, adaptsqlite.NewInterventionRepo(ds.db).Create(ctx, &instance.Intervention{
			ID: idFor(0x4a0), InstanceID: instShapeDone, ActorUserID: localDefaultUser,
			Action: "set_priority", Detail: &detail, CreatedAt: at,
		}))
		pinRecordTime("instance_interventions", "created_at", idFor(0x4a0), at)
	}
	current, err := ds.userRepo.GetDefaultUser(ctx)
	require.NoError(t, err)
	require.NoError(t, ds.dismissalRepo.Dismiss(ctx, current, instShapeDone))
	return instShapeStateMap()
}

// seedInstShapeBulk seeds more runs than the old MCP default page of 50.
func seedInstShapeBulk(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	return seedInstShapeCount(t, ds, instShapeBulkRuns)
}

func seedInstShapeCount(t *testing.T, ds *domainStack, count int) shapeState {
	t.Helper()
	seedInstShapeOwner(t, ds)
	for i := 0; i < count; i++ {
		id := uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012x", 0x10000+i))
		seedInstShapeRun(t, ds, instShapeRun{id: id, state: instance.StateCompleted, visibility: instance.VisibilityPrivate})
	}
	return shapeState{}
}

func instShapeItemsByID(t *testing.T, v any) map[string]map[string]any {
	t.Helper()
	arr, ok := v.([]any)
	require.True(t, ok, "instance_list must be a bare JSON array, got %T", v)
	out := make(map[string]map[string]any, len(arr))
	for _, e := range arr {
		m, ok := e.(map[string]any)
		require.True(t, ok, "list item must be an object, got %T", e)
		id, _ := m["id"].(string)
		require.NotEmpty(t, id, "list item without id: %v", m)
		out[id] = m
	}
	return out
}

func instIDArg(key, stKey string) func(shapeState) map[string]any {
	return func(st shapeState) map[string]any { return map[string]any{key: st[stKey]} }
}

func instStaticArgs(args map[string]any) func(shapeState) map[string]any {
	return func(shapeState) map[string]any { return args }
}

// instREST builds the canonical REST call; a "%s" in path receives st[stKey].
func instREST(method, path, stKey string, body any) func(shapeState) shapeREST {
	return func(st shapeState) shapeREST {
		target := path
		if stKey != "" {
			target = fmt.Sprintf(path, st[stKey])
		}
		return shapeREST{Method: method, Target: target, Body: body}
	}
}

func instAsUser(*testing.T, *domainStack) context.Context { return shapeUserCtx() }

// instCheckCreatedRun validates both generated IDs against their own persisted
// runs before the harness aliases them. Missing writes and wrong workflows fail.
func instCheckCreatedRun(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		body, ok := o.Value.(map[string]any)
		require.True(t, ok)
		rawID, ok := body["instanceId"].(string)
		require.True(t, ok)
		id, err := uuid.Parse(rawID)
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, id)
		saved, err := o.Stack.instanceRepo.Get(o.Context, id)
		require.NoError(t, err)
		require.Equal(t, id, saved.ID)
		require.Equal(t, localDefaultUser, saved.OwnerID)
		require.Equal(t, instShapeWorkflow, saved.WorkflowName)
		require.NotZero(t, saved.CreatedAt)
		require.Equal(t, "running", body["state"])
		require.Contains(t, []instance.State{instance.StateRunning, instance.StateWaiting}, saved.State)
	}
}

func instCheckSavedState(key string, states ...instance.State) func(*testing.T, shapeObservation, shapeObservation) {
	return func(t *testing.T, mcp, rest shapeObservation) {
		t.Helper()
		for _, o := range []shapeObservation{mcp, rest} {
			run, err := o.Stack.instanceRepo.Get(o.Context, uuid.MustParse(o.State[key]))
			require.NoError(t, err)
			require.Contains(t, states, run.State)
		}
	}
}

func instRequireState(want string) func(t *testing.T, mcp, rest any) {
	return func(t *testing.T, mcp, _ any) {
		m, ok := mcp.(map[string]any)
		require.True(t, ok)
		require.Equal(t, want, m["state"])
	}
}

func init() {
	// These assertions name the expected row without using the production
	// sorting helpers. Both transport sinks must contain exactly that row.
	for _, tc := range []struct {
		tool, resource, middleID string
	}{
		{"trace_get", "trace", "00000000-0000-0000-0000-0000000002a3"},
		{"variables_history", "variables/history", "00000000-0000-0000-0000-0000000003a3"},
		{"trace_interventions", "interventions", "00000000-0000-0000-0000-0000000004a3"},
	} {
		registerShapeCases(
			shapeCase{Tool: tc.tool, Name: "explicit window", Seed: seedInstShapeWorld,
				MCPArgs: func(st shapeState) map[string]any {
					return map[string]any{"id": st["done"], "limit": 1, "offset": 1}
				},
				REST: instREST(http.MethodGet, "/instances/%s/"+tc.resource+"?limit=1&offset=1", "done", nil),
				Check: func(t *testing.T, mcp, rest any) {
					for _, v := range []any{mcp, rest} {
						rows, ok := v.([]any)
						require.True(t, ok)
						require.Len(t, rows, 1)
						require.Equal(t, tc.middleID, rows[0].(map[string]any)["id"])
					}
				}},
			shapeCase{Tool: tc.tool, Name: "past end", Seed: seedInstShapeWorld,
				MCPArgs: func(st shapeState) map[string]any {
					return map[string]any{"id": st["done"], "limit": 1, "offset": 99}
				},
				REST: instREST(http.MethodGet, "/instances/%s/"+tc.resource+"?limit=1&offset=99", "done", nil),
				Check: func(t *testing.T, mcp, rest any) {
					require.Equal(t, []any{}, mcp)
					require.Equal(t, []any{}, rest)
				}},
			shapeCase{Tool: tc.tool, Name: "invalid window", Failure: true, Seed: seedInstShapeWorld,
				MCPArgs: func(st shapeState) map[string]any {
					return map[string]any{"id": st["done"], "limit": -1}
				},
				REST: instREST(http.MethodGet, "/instances/%s/"+tc.resource+"?limit=-1", "done", nil)},
		)
	}
	world := seedInstShapeWorld
	get, post := http.MethodGet, http.MethodPost
	// Preserve the former parent/filter/window regressions at the real sinks.
	for _, tc := range []struct {
		name, query string
		args        map[string]any
		want        int
	}{
		{"zero limit uses shared default", "limit=0", map[string]any{"limit": 0}, instShapeBulkRuns},
		{"negative limit uses shared default", "limit=-1", map[string]any{"limit": -1}, instShapeBulkRuns},
		{"parent composes with state", "parent=" + instShapeDone.String() + "&state=waiting", map[string]any{"parent": instShapeDone.String(), "state": "waiting"}, 0},
		{"unknown parent", "parent=" + instShapeMissing.String(), map[string]any{"parent": instShapeMissing.String()}, 0},
		{"workflow name narrows results", "workflowName=absent-wf", map[string]any{"workflowName": "absent-wf"}, 0},
		{"offset past end", "limit=1&offset=99", map[string]any{"limit": 1, "offset": 99}, 0},
	} {
		seed := seedInstShapeBulk
		if tc.name == "parent composes with state" {
			seed = world // contains both a completed child and unrelated waiting roots
		}
		registerShapeCases(shapeCase{Tool: "instance_list", Name: tc.name, Seed: seed,
			MCPArgs: instStaticArgs(tc.args), REST: instREST(get, "/instances?"+tc.query, "", nil),
			Check: func(t *testing.T, mcp, rest any) {
				require.Len(t, instShapeItemsByID(t, mcp), tc.want)
				require.Len(t, instShapeItemsByID(t, rest), tc.want)
			}})
	}
	// Seed beyond the cap, not merely beyond the old 50-row default, so an
	// unbounded implementation cannot pass by returning all fixture records.
	for _, args := range []map[string]any{{}, {"limit": 100000}} {
		name, query := "default cap", ""
		if len(args) != 0 {
			name, query = "oversized limit is capped", "?limit=100000"
		}
		registerShapeCases(shapeCase{Tool: "instance_list", Name: name,
			Seed:    func(t *testing.T, ds *domainStack) shapeState { return seedInstShapeCount(t, ds, 501) },
			MCPArgs: instStaticArgs(args), REST: instREST(get, "/instances"+query, "", nil),
			Check: func(t *testing.T, mcp, rest any) {
				require.Len(t, instShapeItemsByID(t, mcp), 500)
				require.Len(t, instShapeItemsByID(t, rest), 500)
			}})
	}
	for _, parent := range []string{"ROOTS", "root"} {
		registerShapeCases(shapeCase{Tool: "instance_list", Name: "malformed parent " + parent, Failure: true,
			MCPArgs: instStaticArgs(map[string]any{"parent": parent}), REST: instREST(get, "/instances?parent="+parent, "", nil)})
	}
	registerShapeCases(
		// ---- instance_list ----
		shapeCase{Tool: "instance_list", Name: "empty store",
			MCPArgs: instStaticArgs(map[string]any{}), REST: instREST(get, "/instances", "", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Empty(t, instShapeItemsByID(t, mcp)) }},
		shapeCase{Tool: "instance_list", Name: "admin sees undismissed runs with submitter identity", Seed: world,
			MCPArgs: instStaticArgs(map[string]any{}), REST: instREST(get, "/instances", "", nil),
			Check: func(t *testing.T, mcp, _ any) {
				items := instShapeItemsByID(t, mcp)
				require.NotContains(t, items, instShapeDone.String(), "the dismissed run is hidden")
				require.Equal(t, instShapeOwnerEmail, items[instShapePublic.String()]["submitterIdentity"])
				require.Equal(t, false, items[instShapePublic.String()]["dismissed"])
			}},
		shapeCase{Tool: "instance_list", Name: "non-owner sees shared runs without submitter identity", Seed: world, Ctx: instAsUser,
			MCPArgs: instStaticArgs(map[string]any{}), REST: instREST(get, "/instances", "", nil),
			Check: func(t *testing.T, mcp, _ any) {
				items := instShapeItemsByID(t, mcp)
				require.Contains(t, items, instShapePublic.String())
				require.Contains(t, items, instShapeDept.String())
				require.NotContains(t, items, instShapeWaiting.String(), "another owner's private run is not listed")
				for id, item := range items {
					require.NotContains(t, item, "submitterIdentity", "run %s leaks the owner's account identity", id)
				}
			}},
		shapeCase{Tool: "instance_list", Name: "default window exceeds the old MCP page of 50", Seed: seedInstShapeBulk,
			MCPArgs: instStaticArgs(map[string]any{}), REST: instREST(get, "/instances", "", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Len(t, instShapeItemsByID(t, mcp), instShapeBulkRuns) }},
		shapeCase{Tool: "instance_list", Name: "second page of one", Seed: world,
			MCPArgs: instStaticArgs(map[string]any{"limit": 1, "offset": 1}), REST: instREST(get, "/instances?limit=1&offset=1", "", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Len(t, instShapeItemsByID(t, mcp), 1) }},
		shapeCase{Tool: "instance_list", Name: "children of a parent", Seed: world,
			MCPArgs: instIDArg("parent", "done"), REST: instREST(get, "/instances?parent=%s", "done", nil),
			Check: func(t *testing.T, mcp, _ any) {
				items := instShapeItemsByID(t, mcp)
				require.Len(t, items, 1)
				require.Contains(t, items, instShapeChild.String())
			}},
		shapeCase{Tool: "instance_list", Name: "roots only", Seed: world,
			MCPArgs: instStaticArgs(map[string]any{"parent": "roots"}), REST: instREST(get, "/instances?parent=roots", "", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.NotContains(t, instShapeItemsByID(t, mcp), instShapeChild.String())
			}},
		shapeCase{Tool: "instance_list", Name: "state filter", Seed: world,
			MCPArgs: instStaticArgs(map[string]any{"state": "waiting"}), REST: instREST(get, "/instances?state=waiting", "", nil),
			Check: func(t *testing.T, mcp, _ any) {
				items := instShapeItemsByID(t, mcp)
				require.NotEmpty(t, items)
				for _, item := range items {
					require.Equal(t, "waiting", item["state"])
				}
			}},
		shapeCase{Tool: "instance_list", Name: "malformed parent", Failure: true, Seed: world,
			MCPArgs: instStaticArgs(map[string]any{"parent": "not-a-parent"}), REST: instREST(get, "/instances?parent=not-a-parent", "", nil)},

		// ---- instance_get ----
		shapeCase{Tool: "instance_get", Name: "completed run", Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s", "done", nil),
			Check: func(t *testing.T, mcp, _ any) {
				m := mcp.(map[string]any)
				require.Equal(t, instShapeDone.String(), m["id"])
				require.IsType(t, map[string]any{}, m["layout"], "instance_get carries the REST layout view")
			}},
		shapeCase{Tool: "instance_get", Name: "public run read by a non-owner", Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "public"), REST: instREST(get, "/instances/%s", "public", nil)},
		shapeCase{Tool: "instance_get", Name: "missing run", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "missing"), REST: instREST(get, "/instances/%s", "missing", nil)},
		shapeCase{Tool: "instance_get", Name: "run invisible to a non-owner", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s", "done", nil)},
		shapeCase{Tool: "instance_get", Name: "malformed id", Failure: true,
			MCPArgs: instStaticArgs(map[string]any{"id": "not-a-uuid"}), REST: instREST(get, "/instances/not-a-uuid", "", nil)},

		// ---- instance_trigger ----
		shapeCase{Tool: "instance_trigger", Name: "starts a run", Mutates: true, Seed: world,
			MCPArgs:  instStaticArgs(map[string]any{"workflowName": instShapeWorkflow, "variables": `{"topic":"shape"}`}),
			REST:     instREST(post, "/workflows/"+instShapeWorkflow+"/trigger", "", map[string]any{"variables": map[string]any{"topic": "shape"}}),
			Volatile: []string{"/instanceId"}, RawCheck: instCheckCreatedRun, Check: instRequireState("running")},
		shapeCase{Tool: "instance_trigger", Name: "invalid priority", Failure: true, Seed: world,
			MCPArgs: instStaticArgs(map[string]any{"workflowName": instShapeWorkflow, "priority": "urgent", "variables": `{"topic":"shape"}`}),
			REST:    instREST(post, "/workflows/"+instShapeWorkflow+"/trigger", "", map[string]any{"priority": "urgent", "variables": map[string]any{"topic": "shape"}})},
		shapeCase{Tool: "instance_trigger", Name: "unknown workflow", Failure: true,
			MCPArgs: instStaticArgs(map[string]any{"workflowName": "shape-absent"}),
			REST:    instREST(post, "/workflows/shape-absent/trigger", "", map[string]any{})},
		shapeCase{Tool: "instance_trigger", Name: "missing required input", Failure: true, Seed: world,
			MCPArgs: instStaticArgs(map[string]any{"workflowName": instShapeWorkflow}),
			REST:    instREST(post, "/workflows/"+instShapeWorkflow+"/trigger", "", map[string]any{})},

		// ---- instance_pause ----
		shapeCase{Tool: "instance_pause", Name: "waiting run", Mutates: true, Seed: world,
			RawCheck: instCheckSavedState("waiting", instance.StatePaused),
			MCPArgs:  instIDArg("id", "waiting"), REST: instREST(post, "/instances/%s/pause", "waiting", nil)},
		shapeCase{Tool: "instance_pause", Name: "completed run is a conflict", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(post, "/instances/%s/pause", "done", nil)},
		shapeCase{Tool: "instance_pause", Name: "department peer may view but not intervene", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "dept"), REST: instREST(post, "/instances/%s/pause", "dept", nil)},
		shapeCase{Tool: "instance_pause", Name: "run invisible to a non-owner", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "done"), REST: instREST(post, "/instances/%s/pause", "done", nil)},

		// ---- instance_resume ----
		shapeCase{Tool: "instance_resume", Name: "timer-paused run returns to waiting", Mutates: true, Seed: world,
			RawCheck: instCheckSavedState("paused", instance.StateWaiting),
			MCPArgs:  instIDArg("id", "paused"), REST: instREST(post, "/instances/%s/resume", "paused", nil)},
		shapeCase{Tool: "instance_resume", Name: "completed run is a conflict", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(post, "/instances/%s/resume", "done", nil)},

		// ---- instance_cancel ----
		shapeCase{Tool: "instance_cancel", Name: "paused run", Mutates: true, Seed: world,
			RawCheck: instCheckSavedState("paused", instance.StateCancelled),
			MCPArgs:  instIDArg("id", "paused"), REST: instREST(post, "/instances/%s/cancel", "paused", nil)},
		shapeCase{Tool: "instance_cancel", Name: "completed run with no live descendants is a conflict", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(post, "/instances/%s/cancel", "done", nil)},

		// ---- instance_retry ----
		shapeCase{Tool: "instance_retry", Name: "failed run", Mutates: true, Seed: world,
			RawCheck: instCheckSavedState("failed", instance.StateRunning, instance.StateWaiting),
			MCPArgs:  instIDArg("id", "failed"), REST: instREST(post, "/instances/%s/retry", "failed", nil)},
		shapeCase{Tool: "instance_retry", Name: "completed run is a conflict", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(post, "/instances/%s/retry", "done", nil)},
		shapeCase{Tool: "instance_retry", Name: "malformed variables", Failure: true, Seed: world,
			MCPArgs: func(st shapeState) map[string]any {
				return map[string]any{"id": st["failed"], "variables": "{not json"}
			},
			REST: instREST(post, "/instances/%s/retry", "failed", "{not json")},

		// ---- instance_rerun ----
		shapeCase{Tool: "instance_rerun", Name: "completed run", Mutates: true, Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(post, "/instances/%s/rerun", "done", nil),
			Volatile: []string{"/instanceId"}, RawCheck: instCheckCreatedRun, Check: instRequireState("running")},
		shapeCase{Tool: "instance_rerun", Name: "active run is a conflict", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "waiting"), REST: instREST(post, "/instances/%s/rerun", "waiting", nil)},

		// ---- instance_set_priority ----
		shapeCase{Tool: "instance_set_priority", Name: "waiting run", Mutates: true, Seed: world,
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					run, err := o.Stack.instanceRepo.Get(o.Context, uuid.MustParse(o.State["waiting"]))
					require.NoError(t, err)
					require.Equal(t, instance.PriorityHigh, run.Priority)
				}
			},
			MCPArgs: func(st shapeState) map[string]any { return map[string]any{"id": st["waiting"], "priority": "high"} },
			REST:    instREST(post, "/instances/%s/priority", "waiting", map[string]any{"priority": "high"})},
		shapeCase{Tool: "instance_set_priority", Name: "completed run is a conflict", Failure: true, Seed: world,
			MCPArgs: func(st shapeState) map[string]any { return map[string]any{"id": st["done"], "priority": "high"} },
			REST:    instREST(post, "/instances/%s/priority", "done", map[string]any{"priority": "high"})},
		shapeCase{Tool: "instance_set_priority", Name: "unknown priority", Failure: true, Seed: world,
			MCPArgs: func(st shapeState) map[string]any { return map[string]any{"id": st["waiting"], "priority": "urgent"} },
			REST:    instREST(post, "/instances/%s/priority", "waiting", map[string]any{"priority": "urgent"})},

		// ---- trace_get ----
		shapeCase{Tool: "trace_get", Name: "completed run", Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/trace", "done", nil)},
		shapeCase{Tool: "trace_get", Name: "run without executions", Seed: world,
			MCPArgs: instIDArg("id", "waiting"), REST: instREST(get, "/instances/%s/trace", "waiting", nil)},
		shapeCase{Tool: "trace_get", Name: "missing run", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "missing"), REST: instREST(get, "/instances/%s/trace", "missing", nil)},
		shapeCase{Tool: "trace_get", Name: "run invisible to a non-owner", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/trace", "done", nil)},

		// ---- trace_get_node ----
		shapeCase{Tool: "trace_get_node", Name: "executed node", Seed: world,
			MCPArgs: func(st shapeState) map[string]any { return map[string]any{"instanceId": st["done"], "nodeId": "t1"} },
			REST:    instREST(get, "/instances/%s/trace/t1", "done", nil)},
		shapeCase{Tool: "trace_get_node", Name: "node never ran", Failure: true, Seed: world,
			MCPArgs: func(st shapeState) map[string]any { return map[string]any{"instanceId": st["waiting"], "nodeId": "t1"} },
			REST:    instREST(get, "/instances/%s/trace/t1", "waiting", nil)},
		shapeCase{Tool: "trace_get_node", Name: "run invisible to a non-owner", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: func(st shapeState) map[string]any { return map[string]any{"instanceId": st["done"], "nodeId": "t1"} },
			REST:    instREST(get, "/instances/%s/trace/t1", "done", nil)},

		// ---- variables_get ----
		shapeCase{Tool: "variables_get", Name: "completed run", Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/variables", "done", nil)},
		shapeCase{Tool: "variables_get", Name: "missing run", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "missing"), REST: instREST(get, "/instances/%s/variables", "missing", nil)},
		shapeCase{Tool: "variables_get", Name: "run invisible to a non-owner", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/variables", "done", nil)},

		// ---- variables_history ----
		shapeCase{Tool: "variables_history", Name: "completed run", Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/variables/history", "done", nil)},
		shapeCase{Tool: "variables_history", Name: "run without snapshots", Seed: world,
			MCPArgs: instIDArg("id", "waiting"), REST: instREST(get, "/instances/%s/variables/history", "waiting", nil)},
		shapeCase{Tool: "variables_history", Name: "missing run", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "missing"), REST: instREST(get, "/instances/%s/variables/history", "missing", nil)},

		// ---- trace_interventions ----
		shapeCase{Tool: "trace_interventions", Name: "completed run", Seed: world,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/interventions", "done", nil)},
		shapeCase{Tool: "trace_interventions", Name: "run without interventions", Seed: world,
			MCPArgs: instIDArg("id", "waiting"), REST: instREST(get, "/instances/%s/interventions", "waiting", nil)},
		shapeCase{Tool: "trace_interventions", Name: "missing run", Failure: true, Seed: world,
			MCPArgs: instIDArg("id", "missing"), REST: instREST(get, "/instances/%s/interventions", "missing", nil)},
		shapeCase{Tool: "trace_interventions", Name: "run invisible to a non-owner", Failure: true, Seed: world, Ctx: instAsUser,
			MCPArgs: instIDArg("id", "done"), REST: instREST(get, "/instances/%s/interventions", "done", nil)},
	)
}
