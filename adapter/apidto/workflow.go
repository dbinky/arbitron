package apidto

import "encoding/json"

// WorkflowDefinition is the domain manifest's own JSON encoding.
type WorkflowDefinition = json.RawMessage

// WorkflowSummary is one workflow list row.
type WorkflowSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Author      string `json:"author"`
	NodeCount   int    `json:"nodeCount"`
	Scope       string `json:"scope,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	Visibility  string `json:"visibility,omitempty"`
	Department  string `json:"department,omitempty"`
}

// ValidationIssue is one validation finding.
type ValidationIssue struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	NodeID   string `json:"nodeId,omitempty"`
	EdgeIdx  int    `json:"edgeIdx,omitempty"`
	Severity string `json:"severity,omitempty"`
	TaskKey  string `json:"taskKey,omitempty"`
}

// ValidationResult is the workflow validation response; Errors is never nil.
type ValidationResult struct {
	Valid  bool              `json:"valid"`
	Errors []ValidationIssue `json:"errors"`
}

// WorkflowStats is the workflow run statistics response.
type WorkflowStats struct {
	TotalRuns       int     `json:"totalRuns"`
	SuccessCount    int     `json:"successCount"`
	FailureCount    int     `json:"failureCount"`
	AvgDurationSecs float64 `json:"avgDurationSeconds"`
}

// GroupValidationFailure is the 422 envelope for a rejected group write.
type GroupValidationFailure struct {
	Error  string            `json:"error"`
	Code   string            `json:"code"`
	Valid  bool              `json:"valid"`
	Errors []ValidationIssue `json:"errors"`
}
