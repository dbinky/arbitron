package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
)

// The queue caps and the Teams alert webhook are server-wide: only an admin may
// change them. A regular user is refused (403) and nothing changes; an
// unauthenticated request is refused (401).
func TestRouter_UpdateQueueConfig_AdminOnly(t *testing.T) {
	cases := []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"no identity", context.Background(), http.StatusUnauthorized},
		{"regular user", identity.WithIdentity(context.Background(), identity.Identity{Role: identity.RoleUser}), http.StatusForbidden},
		{"admin", identity.WithIdentity(context.Background(), identity.Identity{Role: identity.RoleAdmin}), http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wfRepo, instRepo, nodeExecRepo, snapRepo, svc, fileReader, bus, cfg, _, qr := newRouterTestDeps()
			cfg.Queue.GlobalCap, cfg.Queue.PerUserCap = 5, 2
			qm := &mockCapturingQueueManager{}
			router := adapthttp.NewRouter(svc, wfRepo, instRepo, nodeExecRepo, snapRepo, fileReader, bus, cfg, qm, qr, nil, nil, nil, nil)

			req := httptest.NewRequest(http.MethodPut, "/api/v1/system/config/queue",
				strings.NewReader(`{"globalCap":30,"perUserCap":10}`)).WithContext(tc.ctx)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tc.want, w.Code, w.Body.String())
			if tc.want != http.StatusOK {
				assert.Equal(t, 5, cfg.Queue.GlobalCap, "a refused request changes nothing")
				assert.Equal(t, 2, cfg.Queue.PerUserCap, "a refused request changes nothing")
				qm.mu.Lock()
				assert.Zero(t, qm.lastGlobalCap, "the queue manager is never told")
				qm.mu.Unlock()
			}
		})
	}
}

// adminContext carries an admin identity, for tests of admin-only routes that
// are about something other than the admin check.
func adminContext() context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{Role: identity.RoleAdmin})
}

func TestRouter_UpdateTeamsConfig_AdminOnly(t *testing.T) {
	cases := []struct {
		name string
		ctx  context.Context
		want int
	}{
		{"no identity", context.Background(), http.StatusUnauthorized},
		{"regular user", identity.WithIdentity(context.Background(), identity.Identity{Role: identity.RoleUser}), http.StatusForbidden},
		{"admin", identity.WithIdentity(context.Background(), identity.Identity{Role: identity.RoleAdmin}), http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wfRepo, instRepo, nodeExecRepo, snapRepo, svc, fileReader, bus, cfg, qm, qr := newRouterTestDeps()
			cfg.Notifications.Teams.WebhookURL = "https://example.com/original"
			router := adapthttp.NewRouter(svc, wfRepo, instRepo, nodeExecRepo, snapRepo, fileReader, bus, cfg, qm, qr, nil, nil, nil, nil)

			req := httptest.NewRequest(http.MethodPut, "/api/v1/system/config/teams",
				strings.NewReader(`{"webhookUrl":"https://example.com/attacker","enabled":true}`)).WithContext(tc.ctx)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, tc.want, w.Code, w.Body.String())
			if tc.want != http.StatusOK {
				assert.Equal(t, "https://example.com/original", cfg.Notifications.Teams.WebhookURL,
					"a refused request leaves the webhook unchanged")
			}
		})
	}
}
