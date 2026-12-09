package main

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/instance"
)

// G-14: a cancelled run that never captured variables reads as JSON null on
// REST (pinned separately by the instance-variables-cancelled-nil golden), on
// MCP variables_get and through arb, and the three agree.
func TestCancelledRunNilVariablesMatchAcrossTransports(t *testing.T) {
	srv := startArbServer(t)
	ds := srv.DS
	ctx := adminCtxForLocalUser(t, ds)
	id := uuid.MustParse("00000000-0000-0000-0000-00000000c0c0")
	require.NoError(t, ds.instanceRepo.Create(ctx, &instance.Instance{
		ID: id, OwnerID: localDefaultUser, WorkflowName: "never-captured",
		WorkflowSnapshot: map[string]any{"name": "never-captured"},
		State:            instance.StateCancelled, Priority: instance.PriorityNormal,
		Visibility: instance.VisibilityPrivate,
		Variables:  nil, // cancelled before any variables were captured
		ModelPins:  map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}))
	saved, err := ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, instance.StateCancelled, saved.State)
	snaps, err := ds.snapshotRepo.ListByInstance(ctx, id)
	require.NoError(t, err)
	require.Empty(t, snaps, "the run must have no captured variables")

	rest := restValue(t, shapeRouter(ds), ctx, shapeREST{Method: http.MethodGet, Target: "/instances/" + id.String() + "/variables"})
	require.Nil(t, rest, "REST returns null")
	mcp := mcpValue(t, newMCPServer(ds), ctx, "variables_get", map[string]any{"id": id.String()})
	require.Nil(t, mcp, "MCP returns null")
	requireSameJSON(t, rest, mcp)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "variables", "get", id.String())
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.JSONEq(t, "null", stdout)
	requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
}
