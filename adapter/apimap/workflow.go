package apimap

import (
	"encoding/json"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// WorkflowDefinition marshals the domain manifest exactly; nil encodes as null.
func WorkflowDefinition(wf *workflow.Workflow) (apidto.WorkflowDefinition, error) {
	b, err := json.Marshal(wf)
	if err != nil {
		return nil, err
	}
	return apidto.WorkflowDefinition(b), nil
}

// WorkflowSummary projects one workflow list row.
func WorkflowSummary(s workflow.WorkflowSummary) apidto.WorkflowSummary {
	return apidto.WorkflowSummary{
		Name:        s.Name,
		Description: s.Description,
		Author:      s.Author,
		NodeCount:   s.NodeCount,
		Scope:       s.Scope,
		Publisher:   s.Publisher,
		Visibility:  s.Visibility,
		Department:  s.Department,
	}
}

// WorkflowSummaries projects a workflow list, never nil.
func WorkflowSummaries(in []workflow.WorkflowSummary) []apidto.WorkflowSummary {
	out := make([]apidto.WorkflowSummary, 0, len(in))
	for _, s := range in {
		out = append(out, WorkflowSummary(s))
	}
	return out
}

// ValidationIssues projects findings, never nil.
func ValidationIssues(in []workflow.ValidationError) []apidto.ValidationIssue {
	out := make([]apidto.ValidationIssue, 0, len(in))
	for _, e := range in {
		out = append(out, apidto.ValidationIssue{
			Code:     e.Code,
			Message:  e.Message,
			NodeID:   e.NodeID,
			EdgeIdx:  e.EdgeIdx,
			Severity: e.Severity,
			TaskKey:  e.TaskKey,
		})
	}
	return out
}

// ValidationResult builds the validation response.
func ValidationResult(valid bool, errs []workflow.ValidationError) apidto.ValidationResult {
	return apidto.ValidationResult{Valid: valid, Errors: ValidationIssues(errs)}
}

// GroupValidationFailure builds the 422 envelope for a rejected group write.
func GroupValidationFailure(gve *workflow.GroupValidationError) apidto.GroupValidationFailure {
	return apidto.GroupValidationFailure{
		Error:  gve.Error(),
		Code:   "GROUP_VALIDATION_FAILED",
		Valid:  false,
		Errors: ValidationIssues(gve.Errors),
	}
}

// WorkflowStats projects run statistics; nil stays nil (JSON null).
func WorkflowStats(s *instance.WorkflowStats) *apidto.WorkflowStats {
	if s == nil {
		return nil
	}
	return &apidto.WorkflowStats{
		TotalRuns:       s.TotalRuns,
		SuccessCount:    s.SuccessCount,
		FailureCount:    s.FailureCount,
		AvgDurationSecs: s.AvgDurationSecs,
	}
}
