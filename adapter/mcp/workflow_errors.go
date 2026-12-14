package mcp

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"

	gomcp "github.com/mark3labs/mcp-go/mcp"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// mutationPendingMessage is REST's fixed 503 text for workflow.ErrMutationPending
// (adapter/http/layout_handler.go:writeMutationPending). Recovery details never
// leave the server.
const mutationPendingMessage = "workflow destination is awaiting durable mutation recovery; retry shortly"

// layoutServiceNotConfigured is REST's 503 text when no layout service is wired.
const layoutServiceNotConfigured = "layout service not configured"

// classifiedToolError reports err with the shared classifier's code and a
// fixed, tool-composed message. A server-side classification is sanitized
// exactly like ToolError.
func classifiedToolError(err error, message string) *gomcp.CallToolResult {
	c := apimap.Classify(err)
	if c.Status >= 500 {
		return ToolError(err)
	}
	return ToolErrorCode(c.Code, message)
}

// internalToolError mirrors REST handlers that answer every failure with a
// sanitized 500 (for example GET /workflows). Never log the raw chain.
func internalToolError(err error) *gomcp.CallToolResult {
	slog.Error("internal server error", "status", 500, "code", "INTERNAL_ERROR") // raw error text may contain secrets
	return ToolErrorCode("INTERNAL_ERROR", sanitizedInternalMessage)
}

// mutationPending returns REST's UNAVAILABLE answer for a pending durable
// mutation, or nil for any other error.
func mutationPending(err error) *gomcp.CallToolResult {
	if errors.Is(err, workflow.ErrMutationPending) {
		return ToolErrorCode("UNAVAILABLE", mutationPendingMessage)
	}
	return nil
}

// groupValidationToolError renders a rejected parallel-group write the way
// REST's 422 does: Content[0] is the coded GROUP_VALIDATION_FAILED envelope and
// Content[1] the {"valid":false,"errors":[...]} findings. It returns nil for any
// other error.
func groupValidationToolError(err error) *gomcp.CallToolResult {
	var gve *workflow.GroupValidationError
	if !errors.As(err, &gve) {
		return nil
	}
	findings := gve.Errors
	if findings == nil {
		findings = []workflow.ValidationError{}
	}
	body, mErr := json.MarshalIndent(map[string]any{"valid": false, "errors": findings}, "", "  ")
	if mErr != nil {
		return internalToolError(mErr)
	}
	summary := gve.Error()
	res := ToolErrorCode("GROUP_VALIDATION_FAILED", summary)
	res.Content = append(res.Content, gomcp.NewTextContent(string(body)))
	return res
}

// invalidWorkflowName mirrors REST: an unusable {name} path segment is 404.
func invalidWorkflowName(name string) *gomcp.CallToolResult {
	return ToolErrorCode("NOT_FOUND", "invalid workflow name: "+name)
}

func workflowNotFound(name string) *gomcp.CallToolResult {
	return ToolErrorCode("NOT_FOUND", "workflow not found: "+name)
}

// workflowNameArg reads the required, path-safe "name" argument.
func workflowNameArg(args map[string]any) (string, *gomcp.CallToolResult) {
	name, _ := args["name"].(string)
	if name == "" {
		return "", badRequest("name is required")
	}
	if !safeWorkflowName(name) {
		return "", invalidWorkflowName(name)
	}
	return name, nil
}

// workflowToolError maps a workflow-service error. Local overrides mirror the
// REST workflow handlers. Everything else uses the shared classifier.
func workflowToolError(name string, err error) *gomcp.CallToolResult {
	if res := mutationPending(err); res != nil {
		return res
	}
	if res := groupValidationToolError(err); res != nil {
		return res
	}
	switch {
	case errors.Is(err, workflow.ErrNotFound), errors.Is(err, workflow.ErrInvalidName):
		return workflowNotFound(name)
	case errors.Is(err, workflow.ErrSharedReadOnly):
		return ToolErrorCode("CONFLICT", "workflow is shared and read-only: "+name)
	case errors.Is(err, workflow.ErrForbidden), errors.Is(err, workflow.ErrUnauthorized), errors.Is(err, identity.ErrForbidden):
		return ToolErrorCode("FORBIDDEN", "not authorized: "+name)
	}
	return ToolError(err)
}

// fileReadToolError mirrors REST WorkflowHandler.ReadFile's mapping.
func fileReadToolError(path string, err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, workflow.ErrInvalidLibPath):
		return badRequest("invalid library path: " + path)
	case errors.Is(err, workflow.ErrInvalidFilePath):
		return badRequest("invalid file path: " + path)
	case errors.Is(err, workflow.ErrNotFound), errors.Is(err, workflow.ErrFileNotFound),
		errors.Is(err, workflow.ErrInvalidName), errors.Is(err, os.ErrNotExist):
		return ToolErrorCode("NOT_FOUND", "file not found: "+path)
	}
	if res := mutationPending(err); res != nil {
		return res
	}
	return ToolError(err)
}

// fileWriteToolError mirrors REST WorkflowHandler.WriteFile's mapping.
func fileWriteToolError(name, path string, err error) *gomcp.CallToolResult {
	if res := mutationPending(err); res != nil {
		return res
	}
	if errors.Is(err, workflow.ErrInvalidFilePath) {
		return badRequest("invalid file path: " + path)
	}
	return workflowToolError(name, err)
}

// fileDeleteToolError mirrors REST WorkflowHandler.DeleteFile's mapping.
func fileDeleteToolError(name, path string, err error) *gomcp.CallToolResult {
	if res := mutationPending(err); res != nil {
		return res
	}
	switch {
	case errors.Is(err, workflow.ErrInvalidFilePath):
		return badRequest("invalid file path: " + path)
	case errors.Is(err, workflow.ErrSharedReadOnly):
		return ToolErrorCode("CONFLICT", "workflow is shared and read-only: "+name)
	case errors.Is(err, workflow.ErrNotFound), errors.Is(err, workflow.ErrFileNotFound), errors.Is(err, workflow.ErrInvalidName):
		return ToolErrorCode("NOT_FOUND", "file not found: "+path)
	}
	return ToolError(err)
}
