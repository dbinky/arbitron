package mcp_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

func toolErrorText(t *testing.T, res *gomcp.CallToolResult) string {
	t.Helper()
	require.NotNil(t, res)
	require.True(t, res.IsError, "tool error results must set isError")
	require.Len(t, res.Content, 1)
	tc, ok := res.Content[0].(gomcp.TextContent)
	require.True(t, ok, "expected TextContent, got %T", res.Content[0])
	return tc.Text
}

func strictToolError(t *testing.T, text string) adaptmcp.ToolErrorDetail {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var body adaptmcp.ToolErrorBody
	require.NoError(t, dec.Decode(&body), "not the coded envelope: %s", text)
	require.Equal(t, io.EOF, dec.Decode(new(any)), "exactly one error value")
	return body.Error
}

func TestToolErrorCode_ExactNestedEnvelope(t *testing.T) {
	res := adaptmcp.ToolErrorCode("BAD_REQUEST", "priority must be high, normal, or low")
	text := toolErrorText(t, res)
	assert.JSONEq(t, `{"error":{"code":"BAD_REQUEST","message":"priority must be high, normal, or low"}}`, text)
	var generic map[string]map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &generic))
	require.Len(t, generic, 1, "only the error key at the top level")
	require.Len(t, generic["error"], 2, "error carries exactly code and message")
}

func TestToolError_KnownSentinelUsesSharedCode(t *testing.T) {
	for _, err := range []error{
		instance.ErrNotFound,
		instance.ErrForbidden,
		instance.ErrNotRunning,
		fmt.Errorf("pause %s: %w", "x", instance.ErrNotPaused),
	} {
		want := apimap.Classify(err)
		require.Less(t, want.Status, 500, "fixture must be a client error: %v", err)
		got := strictToolError(t, toolErrorText(t, adaptmcp.ToolError(err)))
		assert.Equal(t, want.Code, got.Code, "code for %v", err)
		assert.Equal(t, err.Error(), got.Message, "4xx messages keep the domain text")
	}
}

func TestToolError_UnknownErrorIsSanitized(t *testing.T) {
	raw := errors.New(`provider call failed: POST https://user:SYNTHETIC-PW@example.invalid/x api_key=sk-test-SYNTHETIC-0001`)
	text := toolErrorText(t, adaptmcp.ToolError(raw))
	got := strictToolError(t, text)
	assert.Equal(t, "INTERNAL_ERROR", got.Code)
	assert.Equal(t, "internal server error", got.Message)
	for _, secret := range []string{"SYNTHETIC-PW", "sk-test-SYNTHETIC-0001", "example.invalid", "provider call failed"} {
		assert.NotContains(t, text, secret)
	}
}

func TestToolError_5xxClassifiedErrorIsSanitized(t *testing.T) {
	want := apimap.Classify(engine.ErrTurnServiceNotStarted)
	require.GreaterOrEqual(t, want.Status, 500, "fixture must classify as a server error")
	got := strictToolError(t, toolErrorText(t, adaptmcp.ToolError(fmt.Errorf("wrapped: %w", engine.ErrTurnServiceNotStarted))))
	assert.Equal(t, want.Code, got.Code)
	assert.Equal(t, "internal server error", got.Message)
}

func TestToolError_NilIsInternal(t *testing.T) {
	got := strictToolError(t, toolErrorText(t, adaptmcp.ToolError(nil)))
	assert.Equal(t, "INTERNAL_ERROR", got.Code)
	assert.Equal(t, "internal server error", got.Message)
}

type secretMarshalFailure struct{}

func (secretMarshalFailure) MarshalJSON() ([]byte, error) {
	return nil, errors.New("marshal failed: sk-test-SYNTHETIC-0001")
}

func TestToolError_InternalDetailNeverLogged(t *testing.T) {
	const secret = "sk-test-SYNTHETIC-0001"
	for _, name := range []string{"unknown", "wrapped", "nil", "marshal"} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			var res *gomcp.CallToolResult
			wantCode := "INTERNAL_ERROR"
			switch name {
			case "unknown":
				res = adaptmcp.ToolError(errors.New("provider credential: " + secret))
			case "wrapped":
				res = adaptmcp.ToolError(fmt.Errorf("credential %s: %w", secret, engine.ErrTurnServiceNotStarted))
				wantCode = "UNAVAILABLE"
			case "nil":
				res = adaptmcp.ToolError(nil)
			case "marshal":
				var err error
				res, err = adaptmcp.MarshalResult(secretMarshalFailure{})
				require.NoError(t, err)
			}
			text := toolErrorText(t, res)
			assert.Equal(t, adaptmcp.ToolErrorDetail{Code: wantCode, Message: "internal server error"}, strictToolError(t, text))
			assert.NotContains(t, text, secret)
			require.NotEmpty(t, logs.String(), "internal failures must produce safe diagnostic logs")
			assert.NotContains(t, logs.String(), secret)
			assert.Contains(t, logs.String(), wantCode)
		})
	}
}

func TestMarshalResult_UnmarshalableIsCodedInternal(t *testing.T) {
	res, err := adaptmcp.MarshalResult(make(chan int))
	require.NoError(t, err)
	text := toolErrorText(t, res)
	got := strictToolError(t, text)
	assert.Equal(t, "INTERNAL_ERROR", got.Code)
	assert.Equal(t, "internal server error", got.Message)
	assert.NotContains(t, text, "unsupported type")
}
