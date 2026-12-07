package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
)

// requireToolErrorCode asserts res is a coded MCP tool error with wantCode and
// returns its message.
func requireToolErrorCode(t *testing.T, res *gomcp.CallToolResult, wantCode string) string {
	t.Helper()
	require.NotNil(t, res)
	require.True(t, res.IsError, "expected a tool error")
	require.Len(t, res.Content, 1)
	tc, ok := res.Content[0].(gomcp.TextContent)
	require.True(t, ok, "expected TextContent, got %T", res.Content[0])
	dec := json.NewDecoder(strings.NewReader(tc.Text))
	dec.DisallowUnknownFields()
	var body adaptmcp.ToolErrorBody
	require.NoError(t, dec.Decode(&body), "not the coded envelope: %s", tc.Text)
	require.Equal(t, wantCode, body.Error.Code, "tool error: %s", tc.Text)
	require.NotEmpty(t, body.Error.Message)
	return body.Error.Message
}
