package mcp_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/config"
)

var systemAdminToolCalls = []struct {
	tool string
	args map[string]any
}{
	{"system_update_queue_config", map[string]any{"globalCap": "30", "perUserCap": "10"}},
	{"system_update_teams_config", map[string]any{"webhookUrl": "https://teams.example.invalid/hooks/replacement", "enabled": true}},
}

func systemAdminTestConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Queue.GlobalCap, cfg.Queue.PerUserCap = 5, 2
	cfg.Notifications.Teams.WebhookURL = "https://teams.example.invalid/hooks/original"
	return cfg
}

// The queue caps and the Teams alert webhook are server-wide: a regular or an
// anonymous caller gets REST's code before any argument is read, and nothing
// changes.
func TestSystemAdminTools_NonAdminRefused(t *testing.T) {
	for _, c := range systemAdminToolCalls {
		t.Run(c.tool, func(t *testing.T) {
			cfg := systemAdminTestConfig()
			srv := newSystemServer(cfg, &stubQueueRepo{}, &stubQueueManager{}, &stubNotificationRepo{}, &stubInstanceRepo{})
			assert.Equal(t, "admin only", requireToolErrorCode(t, callTool(t, srv, c.tool, c.args), "FORBIDDEN"))
			assert.Equal(t, "authentication required",
				requireToolErrorCode(t, callToolCtx(t, srv, context.Background(), c.tool, c.args), "UNAUTHENTICATED"))
			assert.Equal(t, systemAdminTestConfig(), cfg, "a refused call must not change the configuration")
		})
	}
}

// Without the shared SystemAdmin an admin's valid update is UNAVAILABLE: the
// tools never fall back to writing the in-memory config themselves.
func TestSystemAdminTools_UnavailableWithoutService(t *testing.T) {
	for _, c := range systemAdminToolCalls {
		t.Run(c.tool, func(t *testing.T) {
			cfg := systemAdminTestConfig()
			var updated bool
			mgr := &stubQueueManager{updateConfigFn: func(int, int) { updated = true }}
			srv := newSystemServer(cfg, &stubQueueRepo{}, mgr, &stubNotificationRepo{}, &stubInstanceRepo{})
			msg := requireToolErrorCode(t, callToolAdmin(t, srv, c.tool, c.args), "UNAVAILABLE")
			assert.Equal(t, "system administration not available", msg)
			assert.False(t, updated)
			assert.Equal(t, systemAdminTestConfig(), cfg)
		})
	}
}
