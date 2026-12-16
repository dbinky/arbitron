package mcp

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
)

// safeWorkflowName checks that a workflow name is a plain filename component
// (no path separators, no dot-only names) to prevent directory traversal.
// This mirrors the HTTP handler's safeWorkflowName validation for
// defense-in-depth across transport adapters.
func safeWorkflowName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\") && filepath.Clean(name) == name && name != ".." && name != "."
}

// MarshalResult serializes any value as indented JSON and wraps it in a
// CallToolResult. On marshal failure it returns a coded INTERNAL_ERROR tool
// error (only the operation and code are logged) instead of a Go error, so the
// MCP client always receives a well-formed response.
func MarshalResult(v any) (*gomcp.CallToolResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		slog.Error("internal server error", "status", 500, "code", "INTERNAL_ERROR", "operation", "marshal tool result")
		return ToolErrorCode("INTERNAL_ERROR", sanitizedInternalMessage), nil
	}
	return gomcp.NewToolResultText(string(data)), nil
}

// ParseUUID extracts and validates a UUID string from a CallToolRequest
// argument map. It returns a descriptive error if the key is missing, the
// value is not a string, or the string is not a valid UUID.
func ParseUUID(request gomcp.CallToolRequest, key string) (uuid.UUID, error) {
	args := request.GetArguments()
	val, ok := args[key]
	if !ok || val == nil {
		return uuid.Nil, fmt.Errorf("%s is required", key)
	}
	str, ok := val.(string)
	if !ok {
		return uuid.Nil, fmt.Errorf("invalid %s: expected string, got %T", key, val)
	}
	if str == "" {
		return uuid.Nil, fmt.Errorf("%s is required", key)
	}
	id, err := uuid.Parse(str)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid %s: %s", key, str)
	}
	return id, nil
}
