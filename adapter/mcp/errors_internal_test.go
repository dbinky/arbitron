package mcp

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeInternalToolError(t *testing.T, res *gomcp.CallToolResult) ToolErrorDetail {
	t.Helper()
	require.NotNil(t, res)
	require.True(t, res.IsError)
	tc, ok := res.Content[0].(gomcp.TextContent)
	require.True(t, ok)
	var body ToolErrorBody
	require.NoError(t, json.Unmarshal([]byte(tc.Text), &body))
	return body.Error
}

func TestBadRequestAndUnavailableHelpers(t *testing.T) {
	assert.Equal(t, ToolErrorDetail{Code: "BAD_REQUEST", Message: "name is required"}, decodeInternalToolError(t, badRequest("name is required")))
	assert.Equal(t, ToolErrorDetail{Code: "UNAVAILABLE", Message: "interactive sessions not available"}, decodeInternalToolError(t, unavailable("interactive sessions")))
}

func TestUUIDArg(t *testing.T) {
	good := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	req := gomcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"id": good.String(), "bad": "not-a-uuid", "num": 7.0}

	id, refused := uuidArg(req, "id")
	require.Nil(t, refused)
	assert.Equal(t, good, id)

	for _, key := range []string{"bad", "num", "missing"} {
		id, refused := uuidArg(req, key)
		assert.Equal(t, uuid.Nil, id)
		got := decodeInternalToolError(t, refused)
		assert.Equal(t, "BAD_REQUEST", got.Code, key)
		assert.Contains(t, got.Message, key, "message names the argument")
	}
}
