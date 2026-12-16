package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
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

// A redacted readback is not a replacement secret or an omitted field. Catch
// either transport accepting the marker and applying the rest of the patch.
func TestSystemAdminE2E_RedactedTeamsUpdateIsRejectedAtomically(t *testing.T) {
	for _, transport := range []string{"REST", "MCP"} {
		for _, enabled := range []bool{false, true} {
			t.Run(transport+"/enabled="+strconv.FormatBool(enabled), func(t *testing.T) {
				ds, _ := bootGroupAuthoringStack(t)
				url := "https://example.invalid/webhook/original"
				ds.settings.SetTeams(&url, &enabled)
				if transport == "REST" {
					body, err := json.Marshal(map[string]any{"webhookUrl": config.RedactedSecret, "enabled": !enabled})
					require.NoError(t, err)
					rec := apiCall(t, apiRouterLocal(t, ds), http.MethodPut, "/api/v1/system/config/teams", body)
					assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
					var got struct {
						Code string `json:"code"`
					}
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
					assert.Equal(t, "BAD_REQUEST", got.Code)
				} else {
					res := callMCPTool(t, newMCPServer(ds), adminCtxForLocalUser(t, ds), "system_update_teams_config",
						map[string]any{"webhookUrl": config.RedactedSecret, "enabled": !enabled})
					assert.True(t, res.IsError, mcpText(t, res))
					var got struct {
						Error struct {
							Code string `json:"code"`
						} `json:"error"`
					}
					require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &got))
					assert.Equal(t, "BAD_REQUEST", got.Error.Code)
				}
				assert.Equal(t, config.TeamsConfig{WebhookURL: url, Enabled: enabled}, ds.settings.GetTeams(),
					"a refused patch must preserve the notifier's URL and enabled flag")
			})
		}
	}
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

func TestSystemAdminE2E_ConcurrentPartialCapsAndAdmissionUseOneStore(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t) // initStartedDomain, real SQLite and manager
	ctx := adminCtxForLocalUser(t, ds)
	router, srv := apiRouterLocal(t, ds), newMCPServer(ds)
	const queuePath = "/api/v1/system/config/queue"
	patch := func(body string) {
		t.Helper()
		rec := apiCall(t, router, http.MethodPut, queuePath, []byte(body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	mcpCaps := func() config.QueueConfig {
		t.Helper()
		res := callMCPTool(t, srv, ctx, "system_config", nil)
		require.False(t, res.IsError, mcpText(t, res))
		var got config.RedactedConfig
		require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &got))
		return config.QueueConfig{GlobalCap: got.Queue.GlobalCap, PerUserCap: got.Queue.PerUserCap}
	}
	mcpWrite := func(g, p string) {
		t.Helper()
		res := callMCPTool(t, srv, ctx, "system_update_queue_config", map[string]any{"globalCap": g, "perUserCap": p})
		require.False(t, res.IsError, mcpText(t, res))
		assert.JSONEq(t, `{"globalCap":7,"perUserCap":3}`, mcpText(t, res))
	}

	// Repository sinks supply real running counts: per-user cap 3 must deny
	// this owner even though global cap 7 still has room.
	for range 3 {
		require.NoError(t, ds.instanceRepo.Create(ctx, &instance.Instance{
			ID: uuid.New(), OwnerID: localDefaultUser, WorkflowName: "capacity-fixture",
			State: instance.StateRunning, Priority: instance.PriorityNormal,
			WorkflowSnapshot: map[string]any{}, Variables: map[string]any{}, OriginalVariables: map[string]any{},
			ModelPinsVersion: instance.ModelPinsVersionSnapshot, ModelPins: map[string]string{},
		}))
	}
	running, err := ds.queueRepo.CountRunning(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, running)

	// Each barrier overlaps the independent partial patches with actual
	// admission/evaluation and both transports' config readers. Some rounds
	// also overlap a full MCP mutation of the same desired caps.
	for round := range 30 {
		patch(`{"globalCap":5,"perUserCap":5}`)
		start := make(chan struct{})
		var wg sync.WaitGroup
		jobs := []func(){
			func() { patch(`{"globalCap":7}`) },
			func() { patch(`{"perUserCap":3}`) },
			func() {
				for range 4 {
					_, err := ds.queueMgr.CanStart(ctx, localDefaultUser)
					require.NoError(t, err)
					require.NoError(t, ds.queueMgr.Evaluate(ctx))
					_, err = ds.queueMgr.QueuePositions(ctx)
					require.NoError(t, err)
				}
			},
			func() {
				for range 4 {
					rec := apiCall(t, router, http.MethodGet, "/api/v1/system/config", nil)
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					got := apiJSON[config.RedactedConfig](t, rec)
					assert.Contains(t, []int{5, 7}, got.Queue.GlobalCap)
					assert.Contains(t, []int{5, 3}, got.Queue.PerUserCap)
					caps := mcpCaps()
					assert.Contains(t, []int{5, 7}, caps.GlobalCap)
					assert.Contains(t, []int{5, 3}, caps.PerUserCap)
				}
			},
		}
		if round%2 == 0 {
			jobs = append(jobs, func() { mcpWrite("7", "3") })
		}
		for _, job := range jobs {
			wg.Add(1)
			go func() { defer wg.Done(); <-start; job() }()
		}
		close(start)
		wg.Wait()
		require.Equal(t, config.QueueConfig{GlobalCap: 7, PerUserCap: 3}, mcpCaps(), "both partial fields must survive round %d", round)
		allowed, err := ds.queueMgr.CanStart(ctx, localDefaultUser)
		require.NoError(t, err)
		require.False(t, allowed, "admission must use the final per-user cap")
	}

	// Omitted fields, invalid bodies and forbidden writes preserve the sink.
	patch(`{}`)
	for _, body := range []string{`{"globalCap":-1}`, `{"perUserCap":-1}`, `{"globalCap":"bad"}`} {
		rec := apiCall(t, router, http.MethodPut, queuePath, []byte(body))
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}
	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	require.Equal(t, http.StatusForbidden, apiCall(t, regular, http.MethodPut, queuePath, []byte(`{"globalCap":99}`)).Code)
	for _, args := range []map[string]any{{}, {"globalCap": "-1", "perUserCap": "99"}} {
		res := callMCPTool(t, srv, ctx, "system_update_queue_config", args)
		require.True(t, res.IsError)
	}
	require.Equal(t, config.QueueConfig{GlobalCap: 7, PerUserCap: 3}, mcpCaps())

	// A real trigger stays queued at the per-user cap; a raised cap must drain
	// that repository row through the engine, not just update a config object.
	id, started, err := ds.eng.Trigger(ctx, "group-child", map[string]any{"topic": "capacity"}, "normal")
	require.NoError(t, err)
	require.False(t, started)
	run, err := ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, instance.StateQueued, run.State)
	patch(`{"globalCap":2,"perUserCap":7}`)
	allowed, err := ds.queueMgr.CanStart(ctx, localDefaultUser)
	require.NoError(t, err)
	require.False(t, allowed, "global cap independently denies admission")
	require.NoError(t, ds.queueMgr.Evaluate(ctx))
	run, err = ds.instanceRepo.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, instance.StateQueued, run.State)
	patch(`{"globalCap":7,"perUserCap":4}`)
	require.Equal(t, instance.StateCompleted, waitForTerminalState(t, ds, id))
	allowed, err = ds.queueMgr.CanStart(ctx, localDefaultUser)
	require.NoError(t, err)
	require.True(t, allowed)

	// MCP now shares REST's asynchronous evaluation: cancelling the request
	// cannot undo the cap mutation or leak a database evaluation error.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	res := callMCPTool(t, srv, cancelled, "system_update_queue_config", map[string]any{"globalCap": "8", "perUserCap": "4"})
	require.False(t, res.IsError, mcpText(t, res))
	assert.JSONEq(t, `{"globalCap":8,"perUserCap":4}`, mcpText(t, res))
	assert.NotContains(t, mcpText(t, res), "context canceled")
	require.Equal(t, config.QueueConfig{GlobalCap: 8, PerUserCap: 4}, mcpCaps())

	// Explicit identity checks make omission of root transport wiring visible;
	// the admission/reader races above also detect a manager-local lock/store.
	require.NotNil(t, ds.queueCaps)
	require.Same(t, ds.queueCaps, ds.mcpDeps().QueueCaps)
	require.Same(t, ds.systemAdmin, ds.mcpDeps().SystemAdmin)
	require.Equal(t, config.QueueConfig{GlobalCap: 8, PerUserCap: 4}, ds.queueCaps.Caps())
}
