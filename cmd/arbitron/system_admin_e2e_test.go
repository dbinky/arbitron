package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/config"
)

func TestHTTPDeps_SharedAdminServicesWired(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	deps := ds.httpDeps()
	require.NotNil(t, deps.SystemAdmin)
	require.Same(t, ds.systemAdmin, deps.SystemAdmin)
	require.NotNil(t, deps.InstanceList)
	require.Same(t, ds.instanceListQuery, deps.InstanceList)
}

func TestSystemAdminE2E_QueueCapsReachSharedConfig(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t) // config: globalcap 5, perusercap 5
	router := apiRouterLocal(t, ds)

	rec := apiCall(t, router, http.MethodPut, "/api/v1/system/config/queue", []byte(`{"globalCap":7}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.QueueConfig{GlobalCap: 7, PerUserCap: 5}, apiJSON[apidto.QueueConfig](t, rec))

	// The queue manager holds ds.cfg (domain/queue/manager.go:71): this is the
	// value queue admission reads.
	var caps config.QueueConfig
	ds.systemAdmin.ReadConfigLocked(func() { caps = ds.cfg.Queue })
	assert.Equal(t, config.QueueConfig{GlobalCap: 7, PerUserCap: 5}, caps)

	rec = apiCall(t, router, http.MethodGet, "/api/v1/system/config", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := apiJSON[config.RedactedConfig](t, rec)
	assert.Equal(t, 7, got.Queue.GlobalCap)
	assert.Equal(t, 5, got.Queue.PerUserCap)
}

func TestSystemAdminE2E_TeamsReachesSettingsStore(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodPut, "/api/v1/system/config/teams",
		[]byte(`{"webhookUrl":"https://example.invalid/webhook/SYNTHETIC-0001","enabled":true}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-0001")
	teams := ds.settings.GetTeams()
	assert.Equal(t, "https://example.invalid/webhook/SYNTHETIC-0001", teams.WebhookURL, "the notifier's SettingsStore is the sink")
	assert.True(t, teams.Enabled)
}

func TestSystemAdminE2E_RegularUserForbidden(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))

	rec := apiCall(t, regular, http.MethodPut, "/api/v1/system/config/queue", []byte(`{"globalCap":50}`))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = apiCall(t, regular, http.MethodPut, "/api/v1/system/config/teams", []byte(`{"enabled":true}`))
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	var caps config.QueueConfig
	ds.systemAdmin.ReadConfigLocked(func() { caps = ds.cfg.Queue })
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 5}, caps)
	assert.False(t, ds.settings.GetTeams().Enabled)
}
