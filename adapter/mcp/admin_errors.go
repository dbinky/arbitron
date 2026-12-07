package mcp

import (
	"log/slog"

	gomcp "github.com/mark3labs/mcp-go/mcp"
)

// adminValidationError reports a domain validation sentinel under the REST
// handler's own code (INVALID_SETTINGS, BAD_REQUEST, NOT_FOUND, CONFLICT,
// FORBIDDEN for schedules, …), forwarding the sentinel's text exactly as the
// REST handler does. Callers reach it ONLY after errors.Is matched a sentinel
// whose message the domain composes from literals and the caller's own input;
// service, repository and provider failures go through adminInternalError or
// ToolError. Table tests pin the allowed sentinels and their safe messages.
func adminValidationError(code string, err error) *gomcp.CallToolResult {
	message := err.Error()
	return ToolErrorCode(code, message)
}

// adminInternalError reports a server-side failure under the REST handler's own
// 5xx code (the settings, token and user handlers use "INTERNAL", schedules and
// notifications "INTERNAL_ERROR", schedule run-now "UNAVAILABLE"). Diagnostic
// detail is discarded unless it names the settings store's fixed failure
// message. Only that literal or safe metadata is logged; clients always see
// the sanitized message.
func adminInternalError(code, detail string) *gomcp.CallToolResult {
	if detail == "system settings unavailable" {
		slog.Error("system settings unavailable")
	} else {
		slog.Error("internal server error", "code", code)
	}
	return ToolErrorCode(code, sanitizedInternalMessage)
}
