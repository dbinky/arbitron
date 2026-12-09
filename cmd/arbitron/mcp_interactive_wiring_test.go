package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/instance"
)

// callMCPToolAsync issues a tools/call from a goroutine (no testing.T use off
// the test goroutine) and delivers the raw JSON-RPC response.
func callMCPToolAsync(srv *adaptmcp.Server, ctx context.Context, tool string, args map[string]any) <-chan []byte {
	out := make(chan []byte, 1)
	go func() {
		msg, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		raw, _ := json.Marshal(srv.MCPServer().HandleMessage(ctx, json.RawMessage(msg)))
		out <- raw
	}()
	return out
}

func decodeMCPToolResponse(t *testing.T, raw []byte) *gomcp.CallToolResult {
	t.Helper()
	var resp struct {
		Result gomcp.CallToolResult `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(raw, &resp))
	require.Nil(t, resp.Error, "JSON-RPC error: %s", raw)
	return &resp.Result
}

// PROVENANCE PROBE: fails if mcpDeps leaves InteractiveTurns nil or hands MCP
// a different service than REST's /interact routes.
func TestMCPDeps_InteractiveTurnsWired(t *testing.T) {
	ds, _ := bootShapeStack(t)
	got := ds.mcpDeps().InteractiveTurns
	require.NotNil(t, got, "InteractiveTurns must be wired into the MCP deps")
	assert.True(t, got == ds.httpDeps().InteractiveTurns, "MCP and REST must share one interactive turn service")

	up := newShapeChatUpstream(t)
	live := bootInteractiveShapeStack(t, up)
	id := startWaitingChat(t, live)
	ctx := adminCtxForLocalUser(t, live)
	v := mcpValue(t, newMCPServer(live), ctx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "wired"}).(map[string]any)
	requireSameJSON(t, restValue(t, shapeRouter(live), ctx, turnGET(id, v["turnId"].(string))), v)
}

// An overlapping send is CONFLICT on both surfaces; ending while the turn is in
// flight reports REST's code on MCP; the held turn then returns its own reply.
func TestMCPInteractiveOverlapCodesMatchREST(t *testing.T) {
	up := newShapeChatUpstream(t)
	release := make(chan struct{})
	var once sync.Once
	ds := bootInteractiveShapeStack(t, up)
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	id := startWaitingChat(t, ds)
	up.setScript(func(n int, user string) shapeChatReply {
		if user == "hold-this-turn" {
			return shapeChatReply{Text: "held reply", Hold: release}
		}
		return shapeChatReply{Text: "unexpected"}
	})
	ctx := adminCtxForLocalUser(t, ds)
	srv := newMCPServer(ds)
	router := shapeRouter(ds)

	held := callMCPToolAsync(srv, ctx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "hold-this-turn"})
	require.Eventually(t, func() bool { return up.sawUser("hold-this-turn") }, 10*time.Second, 10*time.Millisecond)

	overlap := mcpErr(t, srv, ctx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "second"})
	_, restOverlap := restErr(t, router, ctx, shapeREST{Method: http.MethodPost, Target: "/instances/" + id.String() + "/interact/messages", Body: map[string]any{"content": "second"}})
	assert.Equal(t, "CONFLICT", overlap.Code)
	assert.Equal(t, restOverlap, overlap.Code)

	// G-10, owner decision 2026-12-09 (supersedes DEP-INTERACTIVE-END-CODES):
	// ending while a turn is in flight is 409 CONFLICT on every surface, the
	// same as abandon, and arb exits with its conflict code.
	const turnInProgress = "a turn is in progress; wait for the current response"
	endStatus, endBody := restDo(t, router, ctx, shapeREST{Method: http.MethodPost, Target: "/instances/" + id.String() + "/interact/end"})
	require.Equal(t, http.StatusConflict, endStatus, string(endBody))
	require.JSONEq(t, `{"code":"CONFLICT","error":"`+turnInProgress+`"}`, string(endBody))
	mcpEnd := mcpErr(t, srv, ctx, "interactive_end_session", map[string]any{"instanceId": id.String()})
	assert.Equal(t, "CONFLICT", mcpEnd.Code)
	assert.Equal(t, turnInProgress, mcpEnd.Message)
	live := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(live.Close)
	stdout, stderr, code := runArb(t, live.URL, "", nil, "interactive", "end", id.String())
	assert.Equal(t, arbcli.ExitRejected, code, stderr)
	assert.Empty(t, stdout)
	assert.Equal(t, arbErrorEnvelope{Code: "CONFLICT", Message: turnInProgress, Status: http.StatusConflict}, decodeArbError(t, stderr))
	inst, err := ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, instance.StateWaiting, inst.State, "a refused end leaves the session waiting")

	once.Do(func() { close(release) })
	var raw []byte
	select {
	case raw = <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("held send never returned")
	}
	res := decodeMCPToolResponse(t, raw)
	text := mcpText(t, res)
	require.False(t, res.IsError, text)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	assert.Equal(t, "held reply", got["reply"])
	requireSameJSON(t, restValue(t, router, ctx, turnGET(id, got["turnId"].(string))), got)
}

// A provider failure after acceptance is a coded MCP error whose code equals
// the REST turn result's error code for the same failure, with no secret text.
func TestMCPInteractiveFailedTurnIsCodedAndSanitized(t *testing.T) {
	up := newShapeChatUpstream(t)
	ds := bootInteractiveShapeStack(t, up)
	id := startWaitingChat(t, ds)
	up.setScript(func(int, string) shapeChatReply {
		return shapeChatReply{Status: http.StatusInternalServerError, Text: "upstream exploded: api_key=sk-test-SYNTHETIC-0001"}
	})
	ctx := adminCtxForLocalUser(t, ds)
	srv := newMCPServer(ds)
	router := shapeRouter(ds)

	res := callMCPTool(t, srv, ctx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "boom"})
	text := mcpText(t, res)
	require.True(t, res.IsError, text)
	got := decodeToolErrorText(t, text)
	assert.NotContains(t, text, "sk-test-SYNTHETIC-0001")
	assert.NotContains(t, text, "exploded")

	// Read the MCP call's own durable turn, not just a later REST failure.
	var mcpTurnID string
	require.NoError(t, ds.db.QueryRowContext(ctx, "SELECT id FROM interactive_turns WHERE instance_id = ?", id.String()).Scan(&mcpTurnID))
	mcpTurn := restValue(t, router, ctx, turnGET(id, mcpTurnID)).(map[string]any)
	require.Equal(t, "failed", mcpTurn["status"])
	require.Equal(t, id.String(), mcpTurn["instanceId"])
	require.NotEmpty(t, mcpTurn["completedAt"])
	mcpFailure := mcpTurn["error"].(map[string]any)
	require.Equal(t, mcpFailure["code"], got.Code)
	require.Equal(t, mcpFailure["message"], got.Message)
	require.NotContains(t, fmt.Sprint(mcpTurn), "sk-test-SYNTHETIC-0001")

	receipt := restValue(t, router, ctx, shapeREST{Method: http.MethodPost, Target: "/instances/" + id.String() + "/interact/messages", Body: map[string]any{"content": "boom"}}).(map[string]any)
	turnID, ok := receipt["turnId"].(string)
	require.True(t, ok)
	var restTurn map[string]any
	require.Eventually(t, func() bool {
		restTurn = restValue(t, router, ctx, turnGET(id, turnID)).(map[string]any)
		return restTurn["status"] != "pending"
	}, 20*time.Second, 50*time.Millisecond)
	require.Equal(t, "failed", restTurn["status"])
	restErrObj, ok := restTurn["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, restErrObj["code"], got.Code, "MCP reports the same stored failure code as the REST turn result")
	assert.Equal(t, restErrObj["message"], got.Message)
}

// A cancelled synchronous MCP call persists its own interrupted turn. REST can
// still read that exact result, and a subsequent turn can acquire the guard.
func TestMCPInteractiveCancellationPersistsInterruptedTurn(t *testing.T) {
	up := newShapeChatUpstream(t)
	ds := bootInteractiveShapeStack(t, up)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	id := startWaitingChat(t, ds)
	up.setScript(func(_ int, user string) shapeChatReply {
		if user == "cancel-this-turn" {
			return shapeChatReply{Text: "must not complete", Hold: release}
		}
		return shapeChatReply{Text: "recovered: " + user}
	})
	ctx := adminCtxForLocalUser(t, ds)
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := newMCPServer(ds)
	held := callMCPToolAsync(srv, requestCtx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "cancel-this-turn"})
	require.Eventually(t, func() bool { return up.sawUser("cancel-this-turn") }, 10*time.Second, 10*time.Millisecond)
	var turnID string
	require.NoError(t, ds.db.QueryRowContext(ctx, "SELECT id FROM interactive_turns WHERE instance_id = ?", id.String()).Scan(&turnID))
	router := shapeRouter(ds)
	pending := restValue(t, router, ctx, turnGET(id, turnID)).(map[string]any)
	require.Equal(t, "pending", pending["status"])
	cancel()
	var raw []byte
	select {
	case raw = <-held:
	case <-time.After(20 * time.Second):
		t.Fatal("cancelled send never returned")
	}
	res := decodeMCPToolResponse(t, raw)
	text := mcpText(t, res)
	require.True(t, res.IsError, text)
	got := decodeToolErrorText(t, text)
	require.Equal(t, "TURN_INTERRUPTED", got.Code)
	stored := restValue(t, router, ctx, turnGET(id, turnID)).(map[string]any)
	require.Equal(t, "failed", stored["status"])
	require.Equal(t, turnID, stored["turnId"])
	require.NotEmpty(t, stored["completedAt"])
	require.NotContains(t, stored, "reply")
	failure := stored["error"].(map[string]any)
	require.Equal(t, got.Code, failure["code"])
	require.Equal(t, got.Message, failure["message"])
	recovered := mcpValue(t, srv, ctx, "interactive_send_message", map[string]any{"instanceId": id.String(), "content": "next"}).(map[string]any)
	require.Equal(t, "recovered: next", recovered["reply"])
	require.NotEqual(t, turnID, recovered["turnId"])
	requireSameJSON(t, restValue(t, router, ctx, turnGET(id, recovered["turnId"].(string))), recovered)
}
