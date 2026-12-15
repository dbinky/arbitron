package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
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

// An unexpected runner failure carries REST's code for that handler
// (INTERNAL for runners, INTERNAL_ERROR for runner keys) and the documented
// sanitized 5xx message, even when it wraps an error the general classifier
// would report as a 4xx with its text.
func TestRunnerToolErrors_UnexpectedFailureMatchesRESTCodeAndIsSanitized(t *testing.T) {
	causes := map[string]error{
		"plain":             errors.New("database is locked at /srv/secret/path"),
		"wrapped not-found": fmt.Errorf("lookup /srv/secret/path: %w", instance.ErrNotFound),
	}
	for name, cause := range causes {
		t.Run(name, func(t *testing.T) {
			code, msg := toolErrorCodeAndMessage(t, runnerErrorResult(cause))
			assert.Equal(t, "INTERNAL", code)
			assert.Equal(t, sanitizedInternalMessage, msg)
			code, msg = toolErrorCodeAndMessage(t, runnerKeyErrorResult(cause))
			assert.Equal(t, "INTERNAL_ERROR", code)
			assert.Equal(t, sanitizedInternalMessage, msg)
		})
	}
}
