package mcp

import (
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"

	"github.com/arbitron/arbitron/adapter/apimap"
)

// sanitizedInternalMessage is the client-facing text for every 5xx failure. It
// matches adapter/http/errors.go:WriteError so neither surface leaks provider
// or storage detail.
const sanitizedInternalMessage = "internal server error"

// ToolErrorDetail is the code/message pair inside an MCP tool error.
type ToolErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ToolErrorBody is the JSON text of every MCP tool error:
// {"error":{"code":"…","message":"…"}}. It is a transport wrapper around the
// same stable code REST returns in its flat {"error","code"} envelope.
type ToolErrorBody struct {
	Error ToolErrorDetail `json:"error"`
}

// ToolError reports a service/domain failure. The code comes from the shared
// REST classifier; a server-side (5xx) failure logs only status/code and
// returns the sanitized message. Raw chains can contain credentials.
func ToolError(err error) *gomcp.CallToolResult {
	if err == nil {
		slog.Error("internal server error", "status", 500, "code", "INTERNAL_ERROR", "detail", "nil error passed to ToolError")
		return ToolErrorCode("INTERNAL_ERROR", sanitizedInternalMessage)
	}
	return toolErrorFor(apimap.Classify(err), err)
}

// toolErrorFor renders a classification a transport policy already chose
// (apimap.Classify, or an operation-specific policy such as
// apimap.ClassifySchedule) with ToolError's rules: a 4xx forwards err's text, a
// 5xx logs only status and code and returns the sanitized message.
func toolErrorFor(c apimap.Classification, err error) *gomcp.CallToolResult {
	message := err.Error()
	if c.Status >= 500 {
		slog.Error("internal server error", "status", c.Status, "code", c.Code) // error text may contain credentials
		message = sanitizedInternalMessage
	}
	return ToolErrorCode(c.Code, message)
}

// ToolErrorCode reports a failure with an explicit code. The message must be a
// literal or an input-validation message composed by the tool, never the
// Error() text of a service, repository or provider error (use ToolError).
func ToolErrorCode(code, message string) *gomcp.CallToolResult {
	return toolErrorCodeWithExtra(code, message, nil)
}

// toolErrorCodeWithExtra builds the coded error envelope plus additive
// top-level fields (for example a runner registration object on not-found).
func toolErrorCodeWithExtra(code, message string, extra map[string]any) *gomcp.CallToolResult {
	body := map[string]any{"error": ToolErrorDetail{Code: code, Message: message}}
	for k, v := range extra {
		body[k] = v
	}
	data, err := json.Marshal(body)
	if err != nil {
		// Two strings always marshal; keep a well-formed fallback regardless.
		data = []byte(`{"error":{"code":"INTERNAL_ERROR","message":"internal server error"}}`)
	}
	return gomcp.NewToolResultError(string(data))
}

// badRequest reports invalid caller input (REST 400 BAD_REQUEST).
func badRequest(message string) *gomcp.CallToolResult {
	return ToolErrorCode("BAD_REQUEST", message)
}

// unavailable reports a dependency that is not wired into this server.
func unavailable(what string) *gomcp.CallToolResult {
	return ToolErrorCode("UNAVAILABLE", what+" not available")
}

// uuidArg parses a required UUID argument; a missing or malformed value is a
// BAD_REQUEST tool error naming the argument.
func uuidArg(request gomcp.CallToolRequest, key string) (uuid.UUID, *gomcp.CallToolResult) {
	id, err := ParseUUID(request, key)
	if err != nil {
		return uuid.Nil, badRequest(err.Error())
	}
	return id, nil
}
