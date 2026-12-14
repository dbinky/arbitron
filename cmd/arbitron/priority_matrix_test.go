package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
)

// G-14: one real-stack matrix of bad and blank priorities across REST, MCP and
// arb, for trigger and set-priority. Each row pins REST's status and code, the
// MCP code and arb's exit (and its error code when the server answered), and
// that a refused trigger starts no run.
func TestPriorityBadAndBlankMatrix(t *testing.T) {
	srv := startArbServer(t)
	ds := srv.DS
	ctx := adminCtxForLocalUser(t, ds)
	router := apiRouterLocal(t, ds)
	mcp := newMCPServer(ds)
	target := triggerCLIRun(t, srv, "--input", "topic=priority") // set-priority target

	countRuns := func() int {
		var n int
		require.NoError(t, ds.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM instances").Scan(&n))
		return n
	}
	type want struct {
		status  int    // REST status
		code    string // REST and MCP code; "" when accepted
		arbExit int
		arbCode string // arb error code; "" when arb refused locally or succeeded
	}
	accepted := want{status: http.StatusCreated, arbExit: arbcli.ExitOK} // the run starts at once
	refused := want{http.StatusBadRequest, "BAD_REQUEST", arbcli.ExitRejected, "BAD_REQUEST"}

	for _, tc := range []struct {
		op, priority string
		want         want
	}{
		{"trigger", "urgent", refused},
		{"trigger", "HIGH", refused},
		{"trigger", "", accepted},    // blank means normal
		{"trigger", "   ", accepted}, // whitespace-only means normal
		{"set-priority", "urgent", refused},
		{"set-priority", "HIGH", refused},
		{"set-priority", "", refused},
		{"set-priority", "   ", refused},
	} {
		t.Run(fmt.Sprintf("%s/%q", tc.op, tc.priority), func(t *testing.T) {
			before := countRuns()
			created := 0
			if tc.want.code == "" {
				created = 3 // one accepted run per transport
			}

			// REST
			body, err := json.Marshal(map[string]any{"priority": tc.priority, "variables": map[string]any{"topic": "p"}})
			require.NoError(t, err)
			path := "/api/v1/workflows/cli-run/trigger"
			if tc.op == "set-priority" {
				path = "/api/v1/instances/" + target.String() + "/priority"
			}
			r := apiCall(t, router, http.MethodPost, path, body)
			require.Equal(t, tc.want.status, r.Code, r.Body.String())
			if tc.want.code != "" {
				var e struct{ Code string }
				require.NoError(t, json.Unmarshal(r.Body.Bytes(), &e))
				assert.Equal(t, tc.want.code, e.Code, "REST")
			}

			// MCP
			tool, args := "instance_trigger", map[string]any{"workflowName": "cli-run", "priority": tc.priority, "variables": `{"topic":"p"}`}
			if tc.op == "set-priority" {
				tool, args = "instance_set_priority", map[string]any{"id": target.String(), "priority": tc.priority}
			}
			res := callMCPTool(t, mcp, ctx, tool, args)
			if tc.want.code == "" {
				require.False(t, res.IsError, mcpText(t, res))
			} else {
				require.True(t, res.IsError, mcpText(t, res))
				assert.Equal(t, tc.want.code, decodeToolErrorText(t, mcpText(t, res)).Code, "MCP")
			}

			// arb
			argv := []string{"instance", "trigger", "cli-run", "--input", "topic=p", "--priority=" + tc.priority}
			if tc.op == "set-priority" {
				argv = []string{"instance", "set-priority", target.String(), "--priority=" + tc.priority}
			}
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, "", nil, argv...)
			require.Equal(t, tc.want.arbExit, code, "stdout=%s stderr=%s", stdout, stderr)
			if tc.want.arbCode != "" {
				assert.Equal(t, tc.want.arbCode, decodeArbError(t, stderr).Code, "arb")
				requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
			}

			if tc.op == "trigger" {
				assert.Equal(t, before+created, countRuns(), "a refused trigger starts no run")
			}
		})
	}
}
