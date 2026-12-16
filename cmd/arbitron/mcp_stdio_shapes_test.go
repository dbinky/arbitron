package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
)

var (
	stdioShapeInstance = uuid.MustParse("00000000-0000-0000-0000-0000000057d1")
	stdioShapeMissing  = uuid.MustParse("00000000-0000-0000-0000-0000000057d2")
	stdioShapeExec     = uuid.MustParse("00000000-0000-0000-0000-0000000057d3")
)

// stdioShapesBinary is the shipped Cobra binary. ARB_STDIO_SHAPES_BINARY lets
// the red step point the same test at a binary built from the split point.
func stdioShapesBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("ARB_STDIO_SHAPES_BINARY"); p != "" {
		return p
	}
	return buildLayoutStdioBinary(t)
}

// seedStdioShapes writes a terminal run (fixed ids and timestamps) and one node
// execution through the repositories, then closes the stack so the subprocess
// owns the database.
func seedStdioShapes(t *testing.T, e *layoutE2EEnv) {
	t.Helper()
	ds, closeDS := e.boot(t)
	defer closeDS()
	ctx := context.Background()
	owner, err := ds.userRepo.GetDefaultUser(ctx)
	require.NoError(t, err)
	seedCompletedInstance(t, ds, stdioShapeInstance, owner)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	done := at.Add(30 * time.Second)
	require.NoError(t, ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
		ID:             stdioShapeExec,
		InstanceID:     stdioShapeInstance,
		NodeID:         "t1",
		Attempt:        1,
		Status:         instance.NodeStatusSucceeded,
		ResolvedInputs: map[string]any{},
		Output:         map[string]any{"t1": true},
		StartedAt:      at,
		CompletedAt:    &done,
	}))
}

// stdioFrameFor returns the response frame for id, error or result alike.
func stdioFrameFor(t *testing.T, p *layoutStdioProcess, id any) map[string]json.RawMessage {
	t.Helper()
	want, err := json.Marshal(id)
	require.NoError(t, err)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case line, ok := <-p.lines:
			require.True(t, ok, "stdout ended before response %s", want)
			frame := decodeLayoutStdioFrame(t, line)
			if _, notification := frame["method"]; notification {
				continue
			}
			require.JSONEq(t, string(want), string(frame["id"]))
			return frame
		case <-deadline:
			t.Fatal("stdio response deadline")
		}
	}
}

func TestMCPStdioReturnsCanonicalShapes(t *testing.T) {
	binary := stdioShapesBinary(t)
	e := newLayoutE2EEnv(t, layoutE2EOptions{})
	seedStdioShapes(t, e)

	type read struct {
		id   int
		tool string
		args map[string]any
		rest shapeREST
	}
	inst := stdioShapeInstance.String()
	reads := []read{
		{1, "instance_get", map[string]any{"id": inst}, shapeREST{Method: http.MethodGet, Target: "/instances/" + inst}},
		{2, "instance_list", map[string]any{}, shapeREST{Method: http.MethodGet, Target: "/instances"}},
		{3, "trace_get", map[string]any{"id": inst}, shapeREST{Method: http.MethodGet, Target: "/instances/" + inst + "/trace"}},
		{4, "system_settings_get", map[string]any{}, shapeREST{Method: http.MethodGet, Target: "/system/settings"}},
	}

	p := startLayoutStdio(t, binary, e)
	p.initialize(t)
	got := map[int]any{}
	for _, r := range reads {
		res := p.call(t, r.id, r.tool, r.args)
		text := mcpE2EText(t, res)
		require.False(t, res.IsError, "stdio %s failed: %s", r.tool, text)
		got[r.id] = decodeShapeJSON(t, []byte(text))
	}
	missing := p.call(t, 5, "instance_get", map[string]any{"id": stdioShapeMissing.String()})
	require.True(t, missing.IsError)
	missingErr := decodeToolErrorText(t, mcpE2EText(t, missing))

	p.send(t, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "instance_subscribe", "arguments": map[string]any{"instanceId": inst}}})
	frame := stdioFrameFor(t, p, 6)
	require.NotContains(t, frame, "result", "a removed tool must not answer")
	var rpcErr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(frame["error"], &rpcErr))
	require.Equal(t, -32602, rpcErr.Code)
	require.Contains(t, rpcErr.Message, "tool 'instance_subscribe' not found")
	p.finish(t, true)

	// Same database, same identity runMCP used (ds.stdioContext), real REST router.
	ds, _ := e.boot(t)
	ctx, err := ds.stdioContext(context.Background())
	require.NoError(t, err)
	router := shapeRouter(ds)
	for _, r := range reads {
		requireSameJSON(t, restValue(t, router, ctx, r.rest), got[r.id], "stdio %s must equal REST %s %s", r.tool, r.rest.Method, r.rest.Target)
	}
	_, restCode := restErr(t, router, ctx, shapeREST{Method: http.MethodGet, Target: "/instances/" + stdioShapeMissing.String()})
	require.Equal(t, "NOT_FOUND", restCode)
	require.Equal(t, restCode, missingErr.Code)
}
