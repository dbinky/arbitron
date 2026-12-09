package arbcli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
)

func TestAdminCommandsRegistered(t *testing.T) {
	requireArbTableCommands(t, []arbTableWant{
		{"connection list", "connection_list", nil},
		{"connection get", "connection_get", []string{"name"}},
		{"connection create", "connection_create", []string{"name"}},
		{"connection update", "connection_update", []string{"name"}},
		{"connection delete", "connection_delete", []string{"name"}},
		{"connection models", "connection_models", []string{"name"}},
		{"profile list", "profile_list", nil},
		{"profile get", "profile_get", []string{"alias"}},
		{"profile create", "profile_create", []string{"alias"}},
		{"profile update", "profile_update", []string{"alias"}},
		{"profile delete", "profile_delete", []string{"alias"}},
		{"provider capabilities", "provider_capabilities", nil},
		{"model-catalog list", "model_catalog_list", nil},
		{"model-catalog refresh", "model_catalog_refresh", nil},
		{"model-identity-policy get", "model_identity_policy_get", nil},
		{"model-identity-policy update", "model_identity_policy_update", nil},
		{"system settings get", "system_settings_get", nil},
		{"system settings update", "system_settings_update", nil},
		{"system config", "system_config", nil},
		{"system update-queue-config", "system_update_queue_config", nil},
		{"system update-teams-config", "system_update_teams_config", nil},
		{"notification list", "notification_list", nil},
		{"notification unread-count", "notification_unread_count", nil},
		{"notification mark-read", "notification_mark_read", nil},
		{"notification dismiss", "notification_dismiss", []string{"id"}},
		{"user list", "user_list", nil},
		{"user set-role", "user_set_role", []string{"id"}},
		{"schedule list", "schedule_list", nil},
		{"schedule get", "schedule_get", []string{"id"}},
		{"schedule create", "schedule_create", []string{"workflowName"}},
		{"schedule update", "schedule_update", []string{"id"}},
		{"schedule delete", "schedule_delete", []string{"id"}},
		{"schedule run-now", "schedule_run_now", []string{"id"}},
	})
	require.Equal(t, "connection.name", arbTableCommand(t, "connection create").QuietField)
	require.Equal(t, "profile.alias", arbTableCommand(t, "profile create").QuietField)
	require.Equal(t, "id", arbTableCommand(t, "schedule create").QuietField)
	runNow := arbTableCommand(t, "schedule run-now")
	require.Equal(t, "instanceId", runNow.QuietField)
	require.Equal(t, "fired", runNow.QuietAbsentWhenFalse)
}

func TestAdminSecretsHaveNoValueFlag(t *testing.T) {
	secretArgs := map[string]string{
		"connection create/api_key":                "api-key-file",
		"connection update/api_key":                "api-key-file",
		"system settings update/catalog_url":       "catalog-url-file",
		"system settings update/teams_webhook_url": "teams-webhook-url-file",
		"system update-teams-config/webhookUrl":    "webhook-url-file",
	}
	for key, flag := range secretArgs {
		path, name, _ := strings.Cut(key, "/")
		var found bool
		for _, a := range arbTableCommand(t, path).Args {
			if a.Name == name {
				found = true
				require.Equal(t, arbcli.SourceSecret, a.Source, key)
				require.Equal(t, flag, a.Flag, key)
			}
		}
		require.True(t, found, key)
	}
	for _, path := range []string{"connection create", "connection update"} {
		for _, a := range arbTableCommand(t, path).Args {
			if a.Name == "api_key" {
				require.Equal(t, "ARB_API_KEY", a.EnvVar, path)
			}
			if a.Name == "extras" {
				require.Equal(t, arbcli.SourceDocument, a.Source, path)
				require.Equal(t, "file", a.Flag, path)
			}
		}
	}
	forbidden := map[string]bool{"api-key": true, "webhook-url": true, "catalog-url": true, "teams-webhook-url": true, "extras": true}
	for _, c := range arbcli.CommandTable() {
		for _, a := range c.Args {
			require.False(t, forbidden[a.Flag], "%s declares forbidden value flag --%s", strings.Join(c.Path, " "), a.Flag)
		}
	}
}

// DEP-TOKEN-POLICY (owner decision 2026-12-04): token management is a
// permanent spec non-goal for the CLI; no token command is ever built.
func TestNoTokenCommands(t *testing.T) {
	for _, c := range arbcli.CommandTable() {
		require.NotEqual(t, "token", c.Path[0], "token management is a CLI non-goal (DEP-TOKEN-POLICY)")
		require.False(t, strings.HasPrefix(c.Tool, "token_"), "token management is a CLI non-goal (DEP-TOKEN-POLICY)")
	}
}
