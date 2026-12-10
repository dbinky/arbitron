package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/arbitron/arbitron/domain/workflow"
)

// adminCodedDetail decodes a coded tool error strictly (no extra keys).
func adminCodedDetail(t *testing.T, res *gomcp.CallToolResult) ToolErrorDetail {
	t.Helper()
	require.NotNil(t, res)
	require.True(t, res.IsError, "expected a tool error")
	dec := json.NewDecoder(strings.NewReader(toolText(t, res)))
	dec.DisallowUnknownFields()
	var body ToolErrorBody
	require.NoError(t, dec.Decode(&body), "not the coded envelope: %s", toolText(t, res))
	return body.Error
}

// failingTokenRepo fails listing with a detail that must never reach a client.
type failingTokenRepo struct{ *memTokenRepo }

func (failingTokenRepo) ListByUser(context.Context, uuid.UUID) ([]identity.Token, error) {
	return nil, errors.New("sqlite: /SYNTHETIC/tokens.db locked")
}

// Token errors carry adapter/http/token_handler.go:writeTokenError's codes.
func TestTokenTools_CodedErrors(t *testing.T) {
	srv := tokenToolServer(identity.NewTokenService(newMemTokenRepo()))
	nilSrv := NewServerWithDeps("test", "0.0.0", &Deps{})
	ctx := userCtx(uuid.New())
	for _, tc := range []struct {
		name    string
		res     *gomcp.CallToolResult
		code    string
		message string
	}{
		{"blank label", mustTool(tokenCreateHandler(srv)(ctx, callReq(map[string]any{"label": "  "}))), "INVALID_LABEL", "label is required"},
		{"missing label", mustTool(tokenCreateHandler(srv)(ctx, callReq(map[string]any{}))), "INVALID_LABEL", "label is required"},
		{"unauthenticated", mustTool(tokenCreateHandler(srv)(context.Background(), callReq(map[string]any{"label": "ci"}))), "UNAUTHENTICATED", "authentication required"},
		{"unknown id", mustTool(tokenRevokeHandler(srv)(ctx, callReq(map[string]any{"id": uuid.New().String()}))), "NOT_FOUND", "token not found"},
		{"malformed id", mustTool(tokenRevokeHandler(srv)(ctx, callReq(map[string]any{"id": "nope"}))), "BAD_REQUEST", "invalid id: nope"},
		{"missing id", mustTool(tokenRevokeHandler(srv)(ctx, callReq(map[string]any{}))), "BAD_REQUEST", "id is required"},
		{"negative window", mustTool(tokenListHandler(srv)(ctx, callReq(map[string]any{"limit": -1.0}))), "BAD_REQUEST", ""},
		{"no service", mustTool(tokenListHandler(nilSrv)(ctx, callReq(nil))), "UNAVAILABLE", "token service not available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := adminCodedDetail(t, tc.res)
			assert.Equal(t, tc.code, got.Code)
			if tc.message != "" {
				assert.Equal(t, tc.message, got.Message)
			}
		})
	}
}

func TestTokenTools_InternalFailureIsSanitized(t *testing.T) {
	srv := tokenToolServer(identity.NewTokenService(failingTokenRepo{newMemTokenRepo()}))
	got := adminCodedDetail(t, mustTool(tokenListHandler(srv)(userCtx(uuid.New()), callReq(nil))))
	assert.Equal(t, "INTERNAL", got.Code, "REST writeTokenError uses INTERNAL")
	assert.Equal(t, sanitizedInternalMessage, got.Message)
}

// User errors carry adapter/http/user_handler.go:writeUserError's codes.
func TestUserTools_CodedErrors(t *testing.T) {
	repo := newMemUserRepo()
	srv := userToolServer(repo)
	target := uuid.New()
	repo.byID[target] = &instance.User{ID: target, Username: "t", Role: identity.RoleUser}
	lastRepo := newMemUserRepo()
	lastSrv := userToolServer(lastRepo)
	only := uuid.New()
	lastRepo.byID[only] = &instance.User{ID: only, Subject: sp("a"), Role: identity.RoleAdmin}

	for _, tc := range []struct {
		name    string
		res     *gomcp.CallToolResult
		code    string
		message string
	}{
		{"forbidden", mustTool(userSetRoleHandler(srv)(userToolCtx(), callReq(map[string]any{"id": target.String(), "role": "admin"}))), "FORBIDDEN", "admin only"},
		{"unauthenticated", mustTool(userListHandler(srv)(context.Background(), callReq(nil))), "UNAUTHENTICATED", "authentication required"},
		{"invalid role", mustTool(userSetRoleHandler(srv)(adminToolCtx(), callReq(map[string]any{"id": target.String(), "role": "superuser"}))), "INVALID_ROLE", "role must be 'user' or 'admin'"},
		{"missing role", mustTool(userSetRoleHandler(srv)(adminToolCtx(), callReq(map[string]any{"id": target.String()}))), "INVALID_ROLE", "role must be 'user' or 'admin'"},
		{"unknown user", mustTool(userSetRoleHandler(srv)(adminToolCtx(), callReq(map[string]any{"id": uuid.New().String(), "role": "admin"}))), "NOT_FOUND", "user not found"},
		{"malformed id", mustTool(userSetRoleHandler(srv)(adminToolCtx(), callReq(map[string]any{"id": "nope", "role": "admin"}))), "BAD_REQUEST", "invalid id: nope"},
		{"last admin", mustTool(userSetRoleHandler(lastSrv)(adminToolCtx(), callReq(map[string]any{"id": only.String(), "role": "user"}))), "LAST_ADMIN", "cannot demote the last admin"},
		{"negative window", mustTool(userListHandler(srv)(adminToolCtx(), callReq(map[string]any{"offset": -1.0}))), "BAD_REQUEST", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := adminCodedDetail(t, tc.res)
			assert.Equal(t, tc.code, got.Code)
			if tc.message != "" {
				assert.Equal(t, tc.message, got.Message)
			}
		})
	}

	ok := mustTool(userSetRoleHandler(srv)(adminToolCtx(), callReq(map[string]any{"id": target.String(), "role": "admin"})))
	require.False(t, ok.IsError, toolText(t, ok))
	assert.JSONEq(t, `{"status":"ok"}`, toolText(t, ok), "REST PUT /users/{id}/role body")
}

// System admin failures carry adapter/http/server.go:writeSystemAdminError's
// codes (phase 2 task 9); 5xx messages are sanitized exactly like REST
// WriteError, so the 503 UNAVAILABLE text is not the sentinel's.
func TestSystemAdminToolError_MirrorsREST(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		code    string
		message string
	}{
		{"queue unavailable", settings.ErrQueueUnavailable, "UNAVAILABLE", sanitizedInternalMessage},
		{"teams unavailable", settings.ErrTeamsUnavailable, "UNAVAILABLE", sanitizedInternalMessage},
		{"unauthenticated", identity.ErrUnauthenticated, "UNAUTHENTICATED", "authentication required"},
		{"forbidden", identity.ErrForbidden, "FORBIDDEN", "admin only"},
		{"store fault", errors.New("SYNTHETIC store fault https://teams.example.invalid/hooks/x"), "INTERNAL", sanitizedInternalMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, ToolErrorDetail{Code: tc.code, Message: tc.message}, adminCodedDetail(t, systemAdminToolError(tc.err)))
		})
	}
}

// Only explicitly allowed domain validation sentinels may forward text.
func TestAdminValidationErrors_SafeSentinelMessages(t *testing.T) {
	for _, tc := range []struct {
		name          string
		result        *gomcp.CallToolResult
		code, message string
	}{
		{"settings sentinel", settingsToolError(settings.ErrInvalid), "INVALID_SETTINGS", "invalid system settings"},
		{"settings validation", settingsToolError(fmt.Errorf("%w: webhook URL must not be a redacted placeholder", settings.ErrInvalid)), "INVALID_SETTINGS", "invalid system settings: webhook URL must not be a redacted placeholder"},
		{"stats range", adminValidationError("BAD_REQUEST", fmt.Errorf("%w: window exceeds the %s maximum", workflow.ErrInvalidStatsRange, workflow.MaxStatsWindow)), "BAD_REQUEST", "invalid stats range: window exceeds the 8784h0m0s maximum"},
		{"unknown settings failure", settingsToolError(errors.New("SYNTHETIC-PW /settings.db")), "INTERNAL", sanitizedInternalMessage},
		{"unknown user failure", userToolError(errors.New("SYNTHETIC-PW /users.db")), "INTERNAL", sanitizedInternalMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, ToolErrorDetail{Code: tc.code, Message: tc.message}, adminCodedDetail(t, tc.result))
		})
	}
}

func TestSettingsStoreFailure_LogsOnlyLiteral(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	result := settingsToolError(errors.New("https://teams.example.invalid/hooks/SYNTHETIC-PW"))
	require.Equal(t, ToolErrorDetail{Code: "INTERNAL", Message: sanitizedInternalMessage}, adminCodedDetail(t, result))
	var record map[string]any
	require.NoError(t, json.Unmarshal(logs.Bytes(), &record), "exactly one safe log entry")
	require.Equal(t, "system settings unavailable", record["msg"])
	require.NotContains(t, logs.String(), "SYNTHETIC-PW")
	require.NotContains(t, logs.String(), "teams.example.invalid")
}

// mustTool unwraps a handler's (result, error) pair; handlers never return a
// Go error.
func mustTool(res *gomcp.CallToolResult, err error) *gomcp.CallToolResult {
	if err != nil {
		panic(err)
	}
	return res
}
