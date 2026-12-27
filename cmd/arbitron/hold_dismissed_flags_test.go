package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/instance"
)

func TestHoldAndDismissedFlags_Root(t *testing.T) {
	ds := bootGraphStateStack(t)
	ctx := adminCtxForLocalUser(t, ds)

	mcpSrv := adaptmcp.NewServerWithDeps("root", "test", ds.mcpDeps())
	adaptmcp.RegisterInstanceTools(mcpSrv)

	arbSrv := serveArbRouter(t, ds, "", adapthttp.NewRouterFromDeps(ds.httpDeps()))

	waitingRun := func(t *testing.T) uuid.UUID {
		t.Helper()
		until := time.Now().Add(time.Hour)
		return seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: localDefaultUser, state: instance.StateWaiting, waitingTill: &until,
		})
	}
	stateOf := func(t *testing.T, id uuid.UUID) instance.State {
		t.Helper()
		inst, err := ds.instanceRepo.Get(context.Background(), id)
		require.NoError(t, err)
		return inst.State
	}
	listIDs := func(t *testing.T, text string) map[string]bool {
		t.Helper()
		var rows []struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(text), &rows), text)
		out := map[string]bool{}
		for _, row := range rows {
			out[row.ID] = true
		}
		return out
	}

	t.Run("mcp pause and resume with hold returns waiting", func(t *testing.T) {
		id := waitingRun(t)
		res := callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, mcpText(t, res))
		assert.Contains(t, mcpText(t, res), `"paused"`)
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
		assert.Equal(t, "h1", readPauseHoldRow(t, ds, id).PauseHold.String)

		res = callMCPTool(t, mcpSrv, ctx, "instance_resume", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, mcpText(t, res))
		assert.Contains(t, mcpText(t, res), `"resumed"`)
		assert.Equal(t, instance.StateWaiting, stateOf(t, id))
	})

	t.Run("mcp plain pause replaces hold and keyed resume reports replaced", func(t *testing.T) {
		id := waitingRun(t)
		res := callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, mcpText(t, res))
		res = callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String()})
		require.False(t, res.IsError, mcpText(t, res))

		res = callMCPTool(t, mcpSrv, ctx, "instance_resume", map[string]any{"id": id.String(), "hold": "h1"})
		require.True(t, res.IsError, mcpText(t, res))
		assert.Contains(t, mcpText(t, res), "hold was replaced")
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
	})

	t.Run("mcp pause and resume without hold behave as today", func(t *testing.T) {
		id := waitingRun(t)
		res := callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String()})
		require.False(t, res.IsError, mcpText(t, res))
		assert.Equal(t, instance.StatePaused, stateOf(t, id))

		res = callMCPTool(t, mcpSrv, ctx, "instance_resume", map[string]any{"id": id.String()})
		require.False(t, res.IsError, mcpText(t, res))
		assert.Equal(t, instance.StateWaiting, stateOf(t, id))
	})

	t.Run("mcp empty hold refuses and leaves the run unchanged", func(t *testing.T) {
		waiting := waitingRun(t)
		res := callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": waiting.String(), "hold": ""})
		require.True(t, res.IsError, mcpText(t, res))
		assert.Equal(t, instance.StateWaiting, stateOf(t, waiting))

		paused := waitingRun(t)
		require.NoError(t, ds.eng.PauseHold(ctx, paused, "keep"))
		assert.Equal(t, instance.StatePaused, stateOf(t, paused))
		res = callMCPTool(t, mcpSrv, ctx, "instance_resume", map[string]any{"id": paused.String(), "hold": ""})
		require.True(t, res.IsError, mcpText(t, res))
		assert.Equal(t, instance.StatePaused, stateOf(t, paused))
		assert.Equal(t, "keep", readPauseHoldRow(t, ds, paused).PauseHold.String)
	})

	t.Run("mcp instance list includeDismissed", func(t *testing.T) {
		id := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: localDefaultUser, state: instance.StateCompleted,
		})
		require.NoError(t, ds.dismissalRepo.Dismiss(ctx, localDefaultUser, id))

		res := callMCPTool(t, mcpSrv, ctx, "instance_list", map[string]any{})
		require.False(t, res.IsError, mcpText(t, res))
		assert.NotContains(t, listIDs(t, mcpText(t, res)), id.String())

		res = callMCPTool(t, mcpSrv, ctx, "instance_list", map[string]any{"includeDismissed": true})
		require.False(t, res.IsError, mcpText(t, res))
		assert.Contains(t, listIDs(t, mcpText(t, res)), id.String())
	})

	t.Run("arb pause and resume with hold returns waiting", func(t *testing.T) {
		id := waitingRun(t)
		stdout, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "pause", id.String(), "--hold", "h1")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.Contains(t, stdout, `"paused"`)
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
		assert.Contains(t, arbSrv.LastAPI(t).RawQuery, "hold=h1")

		stdout, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "resume", id.String(), "--hold", "h1")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.Contains(t, stdout, `"resumed"`)
		assert.Equal(t, instance.StateWaiting, stateOf(t, id))
	})

	t.Run("arb plain pause replaces hold and keyed resume reports replaced", func(t *testing.T) {
		id := waitingRun(t)
		_, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "pause", id.String(), "--hold", "h1")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		_, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "pause", id.String())
		require.Equal(t, arbcli.ExitOK, code, stderr)

		_, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "resume", id.String(), "--hold", "h1")
		require.NotEqual(t, arbcli.ExitOK, code)
		assert.True(t, strings.Contains(stderr, "hold was replaced"), stderr)
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
	})

	t.Run("arb pause and resume without hold behave as today", func(t *testing.T) {
		id := waitingRun(t)
		_, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "pause", id.String())
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.Equal(t, instance.StatePaused, stateOf(t, id))

		_, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "resume", id.String())
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.Equal(t, instance.StateWaiting, stateOf(t, id))
	})

	t.Run("arb empty hold refuses and leaves the run unchanged", func(t *testing.T) {
		waiting := waitingRun(t)
		_, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "pause", waiting.String(), "--hold", "")
		require.NotEqual(t, arbcli.ExitOK, code)
		assert.NotEmpty(t, stderr)
		assert.Equal(t, instance.StateWaiting, stateOf(t, waiting))

		paused := waitingRun(t)
		require.NoError(t, ds.eng.PauseHold(ctx, paused, "keep"))
		_, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "resume", paused.String(), "--hold", "")
		require.NotEqual(t, arbcli.ExitOK, code)
		assert.NotEmpty(t, stderr)
		assert.Equal(t, instance.StatePaused, stateOf(t, paused))
		assert.Equal(t, "keep", readPauseHoldRow(t, ds, paused).PauseHold.String)
	})

	t.Run("arb instance list includeDismissed", func(t *testing.T) {
		id := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: localDefaultUser, state: instance.StateCompleted,
		})
		require.NoError(t, ds.dismissalRepo.Dismiss(ctx, localDefaultUser, id))

		stdout, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "list")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.NotContains(t, listIDs(t, stdout), id.String())

		stdout, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "list", "--include-dismissed")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.Contains(t, listIDs(t, stdout), id.String())
		assert.Contains(t, arbSrv.LastAPI(t).RawQuery, "includeDismissed=true")
	})

	t.Run("mcp keyed pause of an already paused run is refused", func(t *testing.T) {
		id := waitingRun(t)
		res := callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, mcpText(t, res))
		res = callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String(), "hold": "h2"})
		require.True(t, res.IsError, mcpText(t, res))
		assert.Contains(t, mcpText(t, res), "not running")
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
		assert.Equal(t, "h1", readPauseHoldRow(t, ds, id).PauseHold.String)
	})

	t.Run("mcp wrong hold key leaves run paused", func(t *testing.T) {
		id := waitingRun(t)
		res := callMCPTool(t, mcpSrv, ctx, "instance_pause", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, mcpText(t, res))
		res = callMCPTool(t, mcpSrv, ctx, "instance_resume", map[string]any{"id": id.String(), "hold": "other"})
		require.True(t, res.IsError, mcpText(t, res))
		assert.Contains(t, mcpText(t, res), "hold was replaced")
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
		assert.Equal(t, "h1", readPauseHoldRow(t, ds, id).PauseHold.String)
	})

	t.Run("arb wrong hold key leaves run paused", func(t *testing.T) {
		id := waitingRun(t)
		_, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "pause", id.String(), "--hold", "h1")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		_, stderr, code = runArb(t, arbSrv.URL, "", nil, "instance", "resume", id.String(), "--hold", "other")
		require.NotEqual(t, arbcli.ExitOK, code)
		assert.Contains(t, stderr, "hold was replaced")
		assert.Equal(t, instance.StatePaused, stateOf(t, id))
		assert.Equal(t, "h1", readPauseHoldRow(t, ds, id).PauseHold.String)
	})

	t.Run("arb instance list include-dismissed false omits dismissed", func(t *testing.T) {
		id := seedPauseHoldRun(t, ds, pauseHoldRunSpec{
			owner: localDefaultUser, state: instance.StateCompleted,
		})
		require.NoError(t, ds.dismissalRepo.Dismiss(ctx, localDefaultUser, id))

		stdout, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "list", "--include-dismissed=false")
		require.Equal(t, arbcli.ExitOK, code, stderr)
		assert.NotContains(t, listIDs(t, stdout), id.String())
		assert.Contains(t, arbSrv.LastAPI(t).RawQuery, "includeDismissed=false")
	})

	t.Run("arb invalid include-dismissed value fails before any request", func(t *testing.T) {
		arbSrv.Reset()
		_, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "list", "--include-dismissed=maybe")
		require.Equal(t, arbcli.ExitUsage, code, stderr)
		assert.NotEmpty(t, stderr)
		requireNoArbRequests(t, arbSrv)
	})

	t.Run("arb missing hold value fails before any request", func(t *testing.T) {
		arbSrv.Reset()
		_, stderr, code := runArb(t, arbSrv.URL, "", nil, "instance", "pause", uuid.New().String(), "--hold")
		require.Equal(t, arbcli.ExitUsage, code, stderr)
		assert.NotEmpty(t, stderr)
		requireNoArbRequests(t, arbSrv)
	})
}
