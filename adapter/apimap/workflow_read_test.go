package apimap_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkflowRead_CanonicalIncludesRetainedArrangement(t *testing.T) {
	wf := &workflow.Workflow{Name: "wf", Description: "manifest"}
	v := layout.View{SavedRevision: "saved-revision", DisplayStatus: layout.DisplayFailed, State: layout.StateFailed, Stage: layout.StageRendering, AttemptsUsed: 2, AttemptLimit: 3, Findings: []layout.Finding{{Evidence: "source finding", Source: layout.SourceReview}}, FailureStage: layout.StageRendering, FailureReason: "renderer unavailable", RetryEligible: true, Available: true, Provenance: layout.ProvenanceRetainedPositions, Geometry: &layout.Geometry{}, Contract: &layout.RendererContract{}, Retained: &workflow.RetainedLayout{}}
	b, err := apimap.WorkflowRead(wf, v)
	require.NoError(t, err)
	var out map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, `"wf"`, string(out["name"]))
	assert.Equal(t, `"manifest"`, string(out["description"]))
	assert.JSONEq(t, `{"savedRevision":"saved-revision","displayStatus":"failed","state":"failed","stage":"rendering","attemptsUsed":2,"attemptLimit":3,"findings":[{"criterion":"","severity":"","source":"review","evidence":"source finding"}],"failureStage":"rendering","failureReason":"renderer unavailable","retryEligible":true,"available":true,"availabilityError":"","provenance":"retained_positions"}`, string(out["arrangement"]))
	var arrangement map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(out["arrangement"], &arrangement))
	for _, key := range []string{"geometry", "contract", "retained", "evidence"} {
		assert.NotContains(t, arrangement, key)
	}
}

func TestWorkflowRead_PreservesManifestNumbers(t *testing.T) {
	var wf workflow.Workflow
	decoder := json.NewDecoder(bytes.NewBufferString(`{"name":"numbers","nodes":[{"id":"a","type":"transform","config":{"operations":[{"variable":"large","operation":"set","value":9007199254740993},{"variable":"precise","operation":"set","value":1.23000000000000000001}]}}]}`))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&wf))
	b, err := apimap.WorkflowRead(&wf, layout.View{})
	require.NoError(t, err)
	assert.Contains(t, string(b), "9007199254740993")
	assert.Contains(t, string(b), "1.23000000000000000001")
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	require.NoError(t, d.Decode(&out))
	a := out["arrangement"].(map[string]any)
	assert.Equal(t, []any{}, a["findings"])
}

func TestWorkflowRead_EncodeFailure(t *testing.T) {
	wf := &workflow.Workflow{Nodes: []workflow.Node{{Config: workflow.NodeConfig{Operations: []workflow.Operation{{Value: make(chan int)}}}}}}
	_, err := apimap.WorkflowRead(wf, layout.View{})
	require.Error(t, err)
}
