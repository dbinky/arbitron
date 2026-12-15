package apimap

import (
	"encoding/json"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
)

// WorkflowRead adds only the retained arrangement summary to the flat manifest.
// Embedding the manifest directly preserves numeric lexemes without a float64
// decode/re-encode. Geometry, evidence and internal positions stay out of the
// summary, matching the existing MCP read contract.
func WorkflowRead(wf *workflow.Workflow, v layout.View) (apidto.WorkflowRead, error) {
	findings := v.Findings
	if findings == nil {
		findings = []layout.Finding{}
	}
	return json.Marshal(struct {
		*workflow.Workflow
		Arrangement map[string]any `json:"arrangement"`
	}{wf, map[string]any{
		"savedRevision":     v.SavedRevision,
		"displayStatus":     v.DisplayStatus,
		"state":             v.State,
		"stage":             v.Stage,
		"attemptsUsed":      v.AttemptsUsed,
		"attemptLimit":      v.AttemptLimit,
		"findings":          findings,
		"failureStage":      v.FailureStage,
		"failureReason":     v.FailureReason,
		"retryEligible":     v.RetryEligible,
		"available":         v.Available,
		"availabilityError": v.AvailabilityError,
		"provenance":        v.Provenance,
	}})
}
