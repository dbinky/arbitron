package mcp

import (
	"errors"

	gomcp "github.com/mark3labs/mcp-go/mcp"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/runner"
)

// providerToolError is the single failure path of the connection, discovery,
// profile, catalog and identity-policy tools. The code is the one REST returns
// for err (apimap.Classify). A client error carries the caller's static
// message; a 5xx carries the sanitized REST text. err is never returned and
// never logged: provider chains can carry credential URLs and api keys, so
// this deliberately does not reuse ToolError or classifiedToolError.
func providerToolError(err error, message string) *gomcp.CallToolResult {
	if errors.Is(err, runner.ErrRunnerInventoryNotReady) {
		return ToolErrorCode("UNAVAILABLE", "runner inventory not ready")
	}
	class := apimap.Classify(err)
	if class.Status >= 500 {
		return ToolErrorCode(class.Code, sanitizedInternalMessage)
	}
	return ToolErrorCode(class.Code, message)
}

// inputError reports an argument-parse failure. A classified client error (for
// example apimap.ErrInvalidWindow) keeps its REST code and its text, which is
// built from the request alone; anything else is a BAD_REQUEST with the
// parser's request-derived text.
func inputError(err error) *gomcp.CallToolResult {
	if apimap.Classify(err).Status < 500 {
		return ToolError(err)
	}
	return badRequest(err.Error())
}
