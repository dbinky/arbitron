package mcp_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
)

// The queue caps and the Teams alert webhook are server-wide: a regular user
// is refused and nothing changes.
func TestSystemUpdateQueueConfig_NonAdmin_Refused(t *testing.T) {
	cfg := &config.Config{}
	cfg.Queue.GlobalCap, cfg.Queue.PerUserCap = 5, 2
	srv := newSystemServer(cfg, &stubQueueRepo{}, &stubQueueManager{}, &stubNotificationRepo{}, &stubInstanceRepo{})

	result := callTool(t, srv, "system_update_queue_config", map[string]any{
		"globalCap": "30", "perUserCap": "10",
	})

	require.True(t, result.IsError)
	assert.Contains(t, extractText(t, result), "admin")
	assert.Equal(t, 5, cfg.Queue.GlobalCap)
	assert.Equal(t, 2, cfg.Queue.PerUserCap)
}

func TestSystemUpdateQueueConfig_Admin_Allowed(t *testing.T) {
	cfg := &config.Config{}
	srv := newSystemServer(cfg, &stubQueueRepo{}, &stubQueueManager{}, &stubNotificationRepo{}, &stubInstanceRepo{})

	result := callToolAdmin(t, srv, "system_update_queue_config", map[string]any{
		"globalCap": "30", "perUserCap": "10",
	})

	require.False(t, result.IsError, extractText(t, result))
	assert.Equal(t, 30, cfg.Queue.GlobalCap)
}

func TestSystemUpdateTeamsConfig_NonAdmin_Refused(t *testing.T) {
	cfg := &config.Config{}
	cfg.Notifications.Teams.WebhookURL = "https://example.com/original"
	srv := newSystemServer(cfg, &stubQueueRepo{}, &stubQueueManager{}, &stubNotificationRepo{}, &stubInstanceRepo{})

	result := callToolWithIdentity(t, srv, "system_update_teams_config", map[string]any{
		"webhookUrl": "https://example.com/attacker", "enabled": true,
	}, identity.Identity{UserID: uuid.New(), Username: "peer", Role: identity.RoleUser})

	require.True(t, result.IsError)
	assert.Contains(t, extractText(t, result), "admin")
	assert.Equal(t, "https://example.com/original", cfg.Notifications.Teams.WebhookURL)
}

func TestSystemUpdateTeamsConfig_Admin_Allowed(t *testing.T) {
	cfg := &config.Config{}
	srv := newSystemServer(cfg, &stubQueueRepo{}, &stubQueueManager{}, &stubNotificationRepo{}, &stubInstanceRepo{})

	result := callToolAdmin(t, srv, "system_update_teams_config", map[string]any{
		"webhookUrl": "https://example.com/hook", "enabled": true,
	})

	require.False(t, result.IsError, extractText(t, result))
	assert.Equal(t, "https://example.com/hook", cfg.Notifications.Teams.WebhookURL)
}
