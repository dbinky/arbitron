package mcp

import (
	gomcp "github.com/mark3labs/mcp-go/mcp"

	"github.com/arbitron/arbitron/adapter/apimap"
)

// Shared schema descriptions for the optional list-window arguments.
const (
	windowLimitDescription  = "Optional page size: an integer >= 1. Omit for the full list."
	windowOffsetDescription = "Optional number of items to skip: an integer >= 0. Omit to start at the first item."
)

// windowFromArgs parses the optional limit/offset arguments. A malformed value
// returns a tool error result carrying the apimap window error text.
func windowFromArgs(args map[string]any) (apimap.Window, *gomcp.CallToolResult) {
	w, err := apimap.ParseWindowArgs(args)
	if err != nil {
		return apimap.Window{}, gomcp.NewToolResultError(err.Error())
	}
	return w, nil
}
