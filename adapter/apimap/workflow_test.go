package apimap

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

func TestWorkflowDefinition_IsTheDomainEncoding(t *testing.T) {
	wf := &workflow.Workflow{Name: "wf", Description: "d <b>", Nodes: []workflow.Node{{ID: "t1", Type: "transform", Label: "T1"}}, Edges: []workflow.Edge{{Source: "t1", Target: "t2"}}}
	want, err := json.Marshal(wf)
	require.NoError(t, err)
	got, err := WorkflowDefinition(wf)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
	wantValue, err := json.Marshal(*wf)
	require.NoError(t, err)
	assert.Equal(t, string(wantValue), string(got))
}

func TestWorkflowDefinition_RejectsUnencodableData(t *testing.T) {
	wf := &workflow.Workflow{Name: "wf", Nodes: []workflow.Node{{ID: "n", Type: "transform", Config: workflow.NodeConfig{Inputs: map[string]any{"invalid": func() {}}}}}}
	got, err := WorkflowDefinition(wf)
	require.Error(t, err)
	assert.Nil(t, got)
}

func TestWorkflowDefinition_NilIsNull(t *testing.T) {
	got, err := WorkflowDefinition(nil)
	require.NoError(t, err)
	assert.Equal(t, "null", string(got))
}

func TestWorkflowSummary_FullyPopulatedMatchesDomainJSON(t *testing.T) {
	var s workflow.WorkflowSummary
	fillAll(t, reflect.ValueOf(&s).Elem(), "Summary")
	assert.Equal(t, mustJSON(t, s), mustJSON(t, WorkflowSummary(s)))
}

func TestWorkflowSummary_PrivateOmitsSharedFields(t *testing.T) {
	s := workflow.WorkflowSummary{Name: "wf", NodeCount: 2}
	assert.JSONEq(t, `{"name":"wf","description":"","author":"","nodeCount":2}`, mustJSON(t, WorkflowSummary(s)))
}

func TestWorkflowSummaries_EmptyIsArray(t *testing.T) {
	for _, in := range [][]workflow.WorkflowSummary{nil, {}} {
		assert.Equal(t, "[]", mustJSON(t, WorkflowSummaries(in)))
	}
}

func TestValidationIssues_FullyPopulatedMatchesDomainJSON(t *testing.T) {
	var e workflow.ValidationError
	fillAll(t, reflect.ValueOf(&e).Elem(), "VE")
	assert.Equal(t, mustJSON(t, []workflow.ValidationError{e}), mustJSON(t, ValidationIssues([]workflow.ValidationError{e})))
}

func TestValidationResult_NoFindingsIsEmptyArray(t *testing.T) {
	assert.Equal(t, `{"valid":true,"errors":[]}`, mustJSON(t, ValidationResult(true, nil)))
}

func TestGroupValidationFailure_MatchesLegacyMap(t *testing.T) {
	gve := &workflow.GroupValidationError{Errors: []workflow.ValidationError{{Code: "GROUP_X", Message: "bad", NodeID: "g"}}}
	legacy := map[string]any{"error": gve.Error(), "code": "GROUP_VALIDATION_FAILED", "valid": false, "errors": gve.Errors}
	assert.JSONEq(t, mustJSON(t, legacy), mustJSON(t, GroupValidationFailure(gve)))
	assert.Contains(t, mustJSON(t, GroupValidationFailure(&workflow.GroupValidationError{})), `"errors":[]`)
}

func TestWorkflowStats_MatchesDomainJSONAndNilStaysNull(t *testing.T) {
	s := &instance.WorkflowStats{TotalRuns: 3, SuccessCount: 2, FailureCount: 1, AvgDurationSecs: 1.25}
	assert.Equal(t, mustJSON(t, s), mustJSON(t, WorkflowStats(s)))
	assert.Equal(t, "null", mustJSON(t, WorkflowStats(nil)))
}
