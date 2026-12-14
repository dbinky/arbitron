package mcp

import (
	"encoding/json"
	"errors"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolErrorCodeAndMessage(t *testing.T, res *gomcp.CallToolResult) (string, string) {
	t.Helper()
	require.True(t, res.IsError)
	tc, ok := res.Content[0].(gomcp.TextContent)
	require.True(t, ok)
	var body ToolErrorBody
	require.NoError(t, json.Unmarshal([]byte(tc.Text), &body), tc.Text)
	return body.Error.Code, body.Error.Message
}

// An unexpected failure carries the same stable code as REST's runner
// handlers (INTERNAL for runners, INTERNAL_ERROR for runner keys) and never
// the server-side error text.
func TestRunnerToolErrors_UnexpectedFailureMatchesRESTCodeAndIsSanitized(t *testing.T) {
	cause := errors.New("database is locked at /srv/secret/path")
	code, msg := toolErrorCodeAndMessage(t, runnerErrorResult(cause))
	assert.Equal(t, "INTERNAL", code)
	assert.NotContains(t, msg, "/srv/secret/path")
	code, msg = toolErrorCodeAndMessage(t, runnerKeyErrorResult(cause))
	assert.Equal(t, "INTERNAL_ERROR", code)
	assert.NotContains(t, msg, "/srv/secret/path")
}
