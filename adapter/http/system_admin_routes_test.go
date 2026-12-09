package http_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/settings"
)

// sarQueue records UpdateConfig arguments and Evaluate calls.
type sarQueue struct {
	mu        sync.Mutex
	updates   [][2]int
	evaluated chan struct{}
}

func newSARQueue() *sarQueue { return &sarQueue{evaluated: make(chan struct{}, 8)} }

func (q *sarQueue) UpdateConfig(g, p int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.updates = append(q.updates, [2]int{g, p})
}

func (q *sarQueue) Evaluate(context.Context) error {
	q.evaluated <- struct{}{}
	return nil
}

func (q *sarQueue) calls() [][2]int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([][2]int(nil), q.updates...)
}

type sarFixture struct {
	cfg    *config.Config
	store  *config.SettingsStore
	queue  *sarQueue
	unused *sarQueue
	router http.Handler
}

// newSARFixture routes through RouterDeps.SystemAdmin; RouterDeps.QueueManager
// is a different recorder that must never be used when SystemAdmin is set.
func newSARFixture(t *testing.T) sarFixture {
	t.Helper()
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: 5, PerUserCap: 2}}
	store := config.NewSettingsStore(&cfg.Notifications.Teams)
	q, unused := newSARQueue(), newSARQueue()
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:       cfg,
		Settings:     store,
		QueueManager: unused,
		SystemAdmin:  settings.NewSystemAdmin(store, q, config.NewQueueCapsStore(cfg)),
	})
	return sarFixture{cfg: cfg, store: store, queue: q, unused: unused, router: router}
}

func TestSystemAdminRoutes_Roles(t *testing.T) {
	for _, tc := range []struct {
		name string
		who  *identity.Identity
		want int
	}{
		{"admin", &restAdmin, http.StatusOK},
		{"regular user", &restUser, http.StatusForbidden},
		{"no identity", nil, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSARFixture(t)
			h := f.router
			if tc.who != nil {
				h = restAs(f.router, *tc.who)
			}

			rec := restDo(t, h, http.MethodPut, "/api/v1/system/config/queue", []byte(`{"globalCap":7}`))
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			rec2 := restDo(t, h, http.MethodPut, "/api/v1/system/config/teams", []byte(`{"webhookUrl":"https://example.invalid/webhook/SYNTHETIC-0001","enabled":true}`))
			require.Equal(t, tc.want, rec2.Code, rec2.Body.String())

			if tc.want != http.StatusOK {
				assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, f.cfg.Queue, "the service refused before any write")
				assert.Empty(t, f.queue.calls())
				assert.Equal(t, config.TeamsConfig{}, f.store.GetTeams())
				return
			}
			assert.Equal(t, apidto.QueueConfig{GlobalCap: 7, PerUserCap: 2}, restJSON[apidto.QueueConfig](t, rec))
			assert.Equal(t, config.QueueConfig{GlobalCap: 7, PerUserCap: 2}, f.cfg.Queue)
			assert.Equal(t, [][2]int{{7, 2}}, f.queue.calls(), "the injected SystemAdmin's queue is told")
			assert.Empty(t, f.unused.calls(), "RouterDeps.QueueManager is bypassed when SystemAdmin is set")
			select {
			case <-f.queue.evaluated:
			case <-time.After(5 * time.Second):
				t.Fatal("raising globalCap must start an evaluation")
			}

			teams := restJSON[apidto.TeamsConfig](t, rec2)
			assert.True(t, teams.Enabled)
			assert.Equal(t, config.RedactWebhookURL("https://example.invalid/webhook/SYNTHETIC-0001"), teams.WebhookURL)
			assert.Equal(t, "https://example.invalid/webhook/SYNTHETIC-0001", f.store.GetTeams().WebhookURL)
		})
	}
}

func TestSystemAdminRoutes_ValidationTextsUnchanged(t *testing.T) {
	f := newSARFixture(t)
	as := restAs(f.router, restAdmin)
	for _, tc := range []struct{ path, body, want string }{
		// G-26 (owner decision 2026-12-09): both caps accept exactly 1..256.
		{"/api/v1/system/config/queue", `{"globalCap":-1}`, "globalCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"perUserCap":-1}`, "perUserCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"globalCap":0}`, "globalCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"perUserCap":0}`, "perUserCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"globalCap":257}`, "globalCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"perUserCap":257}`, "perUserCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"globalCap":2147483648}`, "globalCap must be between 1 and 256"},
		{"/api/v1/system/config/queue", `{"perUserCap":2147483648}`, "perUserCap must be between 1 and 256"},
		{"/api/v1/system/config/teams", `{"webhookUrl":"http://example.invalid/webhook/SYNTHETIC-0002"}`, "webhookUrl must be an absolute https URL"},
	} {
		rec := restDo(t, as, http.MethodPut, tc.path, []byte(tc.body))
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		e := restJSON[adapthttp.ErrorResponse](t, rec)
		assert.Equal(t, "BAD_REQUEST", e.Code)
		assert.Equal(t, tc.want, e.Error)
	}
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, f.cfg.Queue)
	assert.Empty(t, f.queue.calls())
}

func TestSystemAdminRoutes_QueueUnavailableIs503(t *testing.T) {
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: 5, PerUserCap: 2}}
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{Config: cfg})
	rec := restDo(t, restAs(router, restAdmin), http.MethodPut, "/api/v1/system/config/queue", []byte(`{"globalCap":9}`))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Equal(t, adapthttp.ErrorResponse{Error: "internal server error", Code: "UNAVAILABLE"}, restJSON[adapthttp.ErrorResponse](t, rec))
	assert.Equal(t, 5, cfg.Queue.GlobalCap)
}

func TestSystemAdminRoutes_GetConfigReadsUpdatedCaps(t *testing.T) {
	f := newSARFixture(t)
	as := restAs(f.router, restAdmin)
	require.Equal(t, http.StatusOK, restDo(t, as, http.MethodPut, "/api/v1/system/config/queue", []byte(`{"perUserCap":4}`)).Code)
	rec := restDo(t, as, http.MethodGet, "/api/v1/system/config", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[config.RedactedConfig](t, rec)
	assert.Equal(t, 5, got.Queue.GlobalCap)
	assert.Equal(t, 4, got.Queue.PerUserCap)
}

// A decoder that reads only the first value would commit the prefix of these
// invalid requests, including bodies whose unread suffix exceeds the limit.
func TestSystemAdminRoutes_RejectsIncompleteJSONValidationBeforeMutation(t *testing.T) {
	for _, endpoint := range []struct{ name, body string }{
		{"queue", `{"globalCap":9,"perUserCap":8}`},
		{"teams", `{"webhookUrl":"https://example.invalid/webhook/replacement","enabled":true}`},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			for _, tc := range []struct{ name, body string }{
				{"null", `null`},
				{"second object", endpoint.body + ` {}`},
				{"second scalar", endpoint.body + ` true`},
				{"trailing garbage", endpoint.body + ` broken`},
				{"truncated second object", endpoint.body + ` {`},
				{"oversized whitespace suffix", endpoint.body + strings.Repeat(" ", 1<<20)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f := newSARFixture(t)
					original := "https://example.invalid/webhook/original"
					f.store.SetTeams(&original, nil)
					rec := restDo(t, restAs(f.router, restAdmin), http.MethodPut,
						"/api/v1/system/config/"+endpoint.name, []byte(tc.body))
					assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
					assert.Equal(t, "BAD_REQUEST", restJSON[adapthttp.ErrorResponse](t, rec).Code)
					assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, f.cfg.Queue)
					assert.Empty(t, f.queue.calls(), "invalid JSON must not propagate queue changes")
					assert.Equal(t, config.TeamsConfig{WebhookURL: original}, f.store.GetTeams())
				})
			}
		})
	}
}
