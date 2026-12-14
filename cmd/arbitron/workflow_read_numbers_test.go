package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkflowRead_EngineAndCanonicalNumbers(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	ctx := adminCtxForLocalUser(t, ds)
	wf := queryE2EWorkflow("number-paths", "Start")
	wf.Inputs = []workflow.InputField{{Name: "round", Type: "number", Default: json.Number("9007199254740993")}}
	wf.Nodes[0].Config.Inputs = map[string]any{"nested": map[string]any{"threshold": json.Number("1.234567890123456789e-10")}}
	wf.Nodes[0].Config.Operations[0].Value = json.Number("9007199254740995")
	require.NoError(t, ds.workflowSvc.Create(ctx, wf.Name, wf))
	before, err := ds.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), wf.Name, "workflow.json")
	require.NoError(t, err)

	engineWF, err := ds.workflowSvc.Load(ctx, wf.Name)
	require.NoError(t, err)
	assert.IsType(t, float64(0), engineWF.Inputs[0].Default)
	assert.IsType(t, float64(0), engineWF.Nodes[0].Config.Inputs["nested"].(map[string]any)["threshold"])
	assert.IsType(t, float64(0), engineWF.Nodes[0].Config.Operations[0].Value)

	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/workflows/"+wf.Name+"?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	dec.UseNumber()
	var canonical workflow.Workflow
	require.NoError(t, dec.Decode(&canonical))
	assert.Equal(t, json.Number("9007199254740993"), canonical.Inputs[0].Default)
	assert.Equal(t, json.Number("1.234567890123456789e-10"), canonical.Nodes[0].Config.Inputs["nested"].(map[string]any)["threshold"])
	assert.Equal(t, json.Number("9007199254740995"), canonical.Nodes[0].Config.Operations[0].Value)
	assert.Contains(t, rec.Body.String(), `"savedRevision":"`+engineWF.SavedRevision()+`"`)

	legacy := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/workflows/"+wf.Name, nil)
	require.Equal(t, http.StatusOK, legacy.Code, legacy.Body.String())
	wantLegacy, err := json.Marshal(engineWF)
	require.NoError(t, err)
	assert.Equal(t, string(wantLegacy)+"\n", legacy.Body.String())
	after, err := ds.workflowSvc.ReadFileExact(ctx, workflow.Private(localDefaultUser), wf.Name, "workflow.json")
	require.NoError(t, err)
	assert.Equal(t, before, after, "canonical reads must not rewrite the engine's manifest")
}
