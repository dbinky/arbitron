package mcp_test

import (
	"context"
	"encoding/json"
	"testing"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/settings"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Forward to SQLite so authorization checks observe both reads and writes.
type observedSettingsStore struct {
	settings.SystemSettings
	calls int
}

func (s *observedSettingsStore) Read(ctx context.Context) (settings.Values, error) {
	s.calls++
	return s.SystemSettings.Read(ctx)
}

func (s *observedSettingsStore) Update(ctx context.Context, patch settings.Patch) (settings.Values, error) {
	s.calls++
	return s.SystemSettings.Update(ctx, patch)
}

func TestModelSettingsMCP(t *testing.T) {
	db, err := sqlite.Open(":memory:")
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, sqlite.RunMigrations(db))
	store := &observedSettingsStore{SystemSettings: sqlite.NewSettingsRepo(db)}
	svc := settings.NewService(store)
	srv := adaptmcp.NewServerWithDeps("settings", "test", &adaptmcp.Deps{SystemSettings: svc})
	adaptmcp.RegisterSystemTools(srv)
	admin := adminIdentityCtx(uuid.New())
	initial, err := svc.ReadInternal(admin)
	require.NoError(t, err)
	store.calls = 0

	// Unauthorized callers get REST's codes and never reach the store, whatever
	// the arguments (including the retired snake_case names).
	for _, caller := range []struct {
		ctx  context.Context
		code string
	}{{context.Background(), "UNAUTHENTICATED"}, {nonAdminIdentityCtx(uuid.New()), "FORBIDDEN"}} {
		for _, tool := range []string{"system_settings_get", "system_settings_update"} {
			for _, args := range []map[string]any{{}, {"catalogUrl": "https://unauthorized.example.invalid/x.json"}, {"teamsWebhookUrl": nil}, {"catalog_url": "x"}, {"unknown": 42}} {
				requireToolErrorCode(t, callToolCtx(t, srv, caller.ctx, tool, args), caller.code)
				assert.Zero(t, store.calls, "unauthorized tool call must not read or write settings")
			}
		}
	}
	unchanged, err := svc.ReadInternal(admin)
	require.NoError(t, err)
	assert.Equal(t, initial, unchanged, "unauthorized updates must not persist")

	const secret = "https://teams.example.invalid/hooks/SYNTHETIC-PW"
	result := callToolCtx(t, srv, admin, "system_settings_update", map[string]any{"catalogUrl": "https://catalog.example.invalid/mcp.json", "teamsWebhookUrl": secret})
	require.False(t, result.IsError, extractText(t, result))
	assert.JSONEq(t, `{"catalogUrl":"https://catalog.example.invalid/mcp.json","teamsWebhookUrl":"**REDACTED**","teamsConfigured":true}`, extractText(t, result))
	stored, err := svc.ReadInternal(admin)
	require.NoError(t, err)
	assert.Equal(t, secret, stored.TeamsWebhookURL)

	for _, tc := range []struct {
		args     map[string]any
		code     string
		contains string
	}{
		{map[string]any{"unknown": secret}, "BAD_REQUEST", "unknown settings field"},
		{map[string]any{"teams_webhook_url": secret}, "BAD_REQUEST", `use "teamsWebhookUrl"`},
		{map[string]any{"catalog_url": "https://catalog.example.invalid/x.json"}, "BAD_REQUEST", `use "catalogUrl"`},
		{map[string]any{"teamsWebhookUrl": "**REDACTED**"}, "INVALID_SETTINGS", "redacted placeholder"},
		{map[string]any{"teamsWebhookUrl": nil}, "BAD_REQUEST", "settings fields must be strings"},
		{map[string]any{"catalogUrl": 42}, "BAD_REQUEST", "settings fields must be strings"},
		{map[string]any{"catalogUrl": "http://catalog.example.invalid/x.json"}, "INVALID_SETTINGS", "absolute HTTPS URL"},
	} {
		result = callToolCtx(t, srv, admin, "system_settings_update", tc.args)
		assert.Contains(t, requireToolErrorCode(t, result, tc.code), tc.contains, "%v", tc.args)
		data, err := json.Marshal(result)
		require.NoError(t, err)
		assert.NotContains(t, string(data), secret)
		after, err := svc.ReadInternal(admin)
		require.NoError(t, err)
		assert.Equal(t, stored, after)
	}

	require.False(t, callToolCtx(t, srv, admin, "system_settings_update", map[string]any{"catalogUrl": "https://catalog.example.invalid/only.json"}).IsError)
	after, err := svc.ReadInternal(admin)
	require.NoError(t, err)
	assert.Equal(t, secret, after.TeamsWebhookURL, "an omitted argument retains the stored value")
	got := callToolCtx(t, srv, admin, "system_settings_get", nil)
	require.False(t, got.IsError, extractText(t, got))
	assert.JSONEq(t, `{"catalogUrl":"https://catalog.example.invalid/only.json","teamsWebhookUrl":"**REDACTED**","teamsConfigured":true}`, extractText(t, got))

	_, err = db.Exec(`CREATE TRIGGER fail_settings BEFORE UPDATE ON system_settings BEGIN SELECT RAISE(ABORT, 'https://teams.example.invalid/hooks/SYNTHETIC-PW'); END;`)
	require.NoError(t, err)
	result = callToolCtx(t, srv, admin, "system_settings_update", map[string]any{"catalogUrl": "https://catalog.example.invalid/fault.json"})
	assert.Equal(t, "internal server error", requireToolErrorCode(t, result, "INTERNAL"))
	data, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(data), secret)
	unchanged, err = svc.ReadInternal(admin)
	require.NoError(t, err)
	assert.Equal(t, after, unchanged)
	_, err = db.Exec(`DROP TRIGGER fail_settings`)
	require.NoError(t, err)

	require.False(t, callToolCtx(t, srv, admin, "system_settings_update", map[string]any{"teamsWebhookUrl": ""}).IsError)
	after, err = svc.ReadInternal(admin)
	require.NoError(t, err)
	assert.Empty(t, after.TeamsWebhookURL)

	require.NoError(t, db.Close())
	for _, tool := range []string{"system_settings_get", "system_settings_update"} {
		assert.Equal(t, "internal server error", requireToolErrorCode(t, callToolCtx(t, srv, admin, tool, map[string]any{}), "INTERNAL"))
	}
	srv = adaptmcp.NewServerWithDeps("missing", "test", &adaptmcp.Deps{})
	adaptmcp.RegisterSystemTools(srv)
	for _, tool := range []string{"system_settings_get", "system_settings_update"} {
		assert.Equal(t, "system settings not available", requireToolErrorCode(t, callToolCtx(t, srv, admin, tool, map[string]any{}), "UNAVAILABLE"))
	}
}
