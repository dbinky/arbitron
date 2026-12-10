package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// numRunManifest declares number inputs with numeric defaults. "ratio" is
// written as 2.50 so the canonical read is checked by value, not spelling.
// The increments make the engine consume both values numerically at run time
// (engine toFloat64 has no json.Number case). Run variables are re-decoded
// from the SQLite JSON column (adapter/sqlite/convert.go:fromJSONString)
// before execution, so this pins observable agreement; the engine-load type
// assertion below is what catches a json.Number manifest decode directly.
const numRunManifest = `{"name":"num-run","description":"typed numbers","author":"e2e",
 "inputs":[{"name":"count","type":"number","description":"how many","required":false,"default":3},
           {"name":"ratio","type":"number","description":"scale","required":false,"default":2.50}],
 "nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[
   {"variable":"count","operation":"increment","value":1},
   {"variable":"ratio","operation":"increment","value":1},
   {"variable":"done","operation":"set","value":true}]}}],
 "edges":[]}`

// TestPairedTriggerNumbers_ManifestDefaultsAndTypedInputsAgreeAcrossTransports
// is paired:6 (Area 4 typed trigger inputs ↔ Area 6 manifest number handling).
// One workflow is saved through arb, read canonically over REST, then
// triggered over REST (object body), MCP (JSON-string variables) and arb
// (--inputs-json). Every run must store the supplied number and the manifest
// default as numbers the engine can use: a json.Number default leaking from the
// canonical decoder into the engine, or a transport decoding numbers
// differently, fails the run or the type assertions here.
func TestPairedTriggerNumbers_ManifestDefaultsAndTypedInputsAgreeAcrossTransports(t *testing.T) {
	srv := startArbServer(t)
	_, stderr, code := runArb(t, srv.URL, numRunManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	ctx := adminCtxForLocalUser(t, srv.DS)
	router := apiRouterLocal(t, srv.DS)

	// Area 6 → Area 4: the canonical read keeps numbers as JSON numbers (by
	// value) and must not change what the engine later loads.
	before, err := srv.DS.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), "num-run", "workflow.json")
	require.NoError(t, err)
	rec := apiCall(t, router, http.MethodGet, "/api/v1/workflows/num-run?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	dec.UseNumber()
	var canonical workflow.Workflow
	require.NoError(t, dec.Decode(&canonical))
	require.Len(t, canonical.Inputs, 2)
	for i, want := range []float64{3, 2.5} {
		n, ok := canonical.Inputs[i].Default.(json.Number)
		require.True(t, ok, "canonical default %s must be a JSON number, got %T", canonical.Inputs[i].Name, canonical.Inputs[i].Default)
		f, err := n.Float64()
		require.NoError(t, err)
		require.Equal(t, want, f)
	}
	engineWF, err := srv.DS.workflowSvc.Load(ctx, "num-run")
	require.NoError(t, err)
	for _, in := range engineWF.Inputs {
		require.IsType(t, float64(0), in.Default, "engine load of %s", in.Name)
	}

	// Area 4 → Area 6: each transport triggers with count=7 and relies on the
	// manifest default for ratio.
	runs := map[string]uuid.UUID{}

	rest := apiCall(t, router, http.MethodPost, "/api/v1/workflows/num-run/trigger", []byte(`{"variables":{"count":7}}`))
	require.Contains(t, []int{http.StatusCreated, http.StatusAccepted}, rest.Code, rest.Body.String())
	runs["rest"] = triggerReceiptID(t, rest.Body.Bytes())

	mcpSrv := newGroupMCPServer(srv.DS)
	res := callMCPTool(t, mcpSrv, ctx, "instance_trigger", map[string]any{"workflowName": "num-run", "variables": `{"count":7}`})
	require.False(t, res.IsError, mcpText(t, res))
	runs["mcp"] = triggerReceiptID(t, []byte(mcpText(t, res)))

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "trigger", "num-run", "--inputs-json", `{"count":7}`, "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	runs["arb"], err = uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err)

	for transport, id := range runs {
		inst := waitArbInstanceState(t, srv.DS, id, instance.StateCompleted)
		require.Equal(t, float64(7), inst.OriginalVariables["count"], "%s: supplied number stays a float64", transport)
		require.Equal(t, float64(8), inst.Variables["count"], "%s: supplied number is usable by the engine", transport)
		require.Equal(t, float64(3.5), inst.Variables["ratio"], "%s: manifest default reaches the run as a usable number", transport)
	}

	// --input is documented as a string value: it is sent and stored as a
	// string (no transport coerces it), and the run is still accepted because
	// the engine does not type-check inputs and increment parses numeric text.
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "instance", "trigger", "num-run", "--input", "count=7", "--quiet")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	strID, err := uuid.Parse(strings.TrimSuffix(stdout, "\n"))
	require.NoError(t, err)
	inst := waitArbInstanceState(t, srv.DS, strID, instance.StateCompleted)
	require.Equal(t, "7", inst.OriginalVariables["count"])
	require.Equal(t, float64(8), inst.Variables["count"])
	require.Equal(t, float64(3.5), inst.Variables["ratio"])

	after, err := srv.DS.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), "num-run", "workflow.json")
	require.NoError(t, err)
	require.Equal(t, before, after, "reads and triggers must not rewrite the manifest")
}

func triggerReceiptID(t *testing.T, body []byte) uuid.UUID {
	t.Helper()
	var receipt struct {
		InstanceID string `json:"instanceId"`
	}
	require.NoError(t, json.Unmarshal(body, &receipt), string(body))
	id, err := uuid.Parse(receipt.InstanceID)
	require.NoError(t, err, string(body))
	return id
}
