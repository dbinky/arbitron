package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptprobe "github.com/arbitron/arbitron/adapter/probe"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	settingsdomain "github.com/arbitron/arbitron/domain/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExplicitConnectionDiscoveryReadiness(t *testing.T) {
	store := newMetadataConnStore()
	store.conns["cli"] = provider.Connection{Name: "cli", Provider: "claude-cli"}
	readiness := newReadinessState()
	runnerFake := newStartupCountedRunner("")
	probes := adaptprobe.NewProbeFactory(adaptprobe.Deps{Runner: runnerFake, ClaudeBinaryPath: "/opt/claude"})
	svc := provider.NewModelDiscoveryService(admissionConnectionStore{ConnectionStore: store, admitted: readiness.Ready}, probes, provider.CapabilityRules{})
	ctx := registrationAdminCtx()

	_, err := svc.Discover(ctx, "cli")
	require.ErrorIs(t, err, runner.ErrRunnerInventoryNotReady)
	assert.Zero(t, runnerFake.total(), "closed readiness launches nothing")
	assert.Zero(t, store.listCalls)

	readiness.Signal()
	view, err := svc.Discover(ctx, "cli")
	require.NoError(t, err)
	assert.Equal(t, "cli", view.Connection)
	assert.False(t, view.ListingSupported, "keyless Claude CLI probe reports listing unsupported")
	assert.Equal(t, 1, runnerFake.total(), "admitted discovery actually runs the version probe")
}

func TestFollowingProfileDiscoveryReadiness(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	f := newStartupFixture(t, 60)
	var fetches, providerCalls atomic.Int32
	runnerFake := newStartupCountedRunner("")
	ds, err := initDomainWithModelDependencies(context.Background(), f.configPath, f.deps(runnerFake, &fetches, &providerCalls))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	admin := registrationAdminCtx()
	catalogURL := "https://catalog.example.com/api.json"
	_, err = ds.SystemSettings.Update(admin, settingsdomain.Patch{CatalogURL: &catalogURL})
	require.NoError(t, err)

	deps := ds.httpDeps()
	deps.Auth = nil
	router := adapthttp.NewRouterFromDeps(deps)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	requireNotReadyREST := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		var body struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		require.NoError(t, jsonUnmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "UNAVAILABLE", body.Code)
		assert.Equal(t, "runner inventory not ready", body.Error)
	}

	// Pre-readiness cold following create is refused with no discovery I/O and no write.
	rec := do(http.MethodPost, "/api/v1/profiles", `{"alias":"cold-follow","kind":"chat","selectionMode":"following","followTarget":{"provider":"anthropic","tier":"sonnet"}}`)
	requireNotReadyREST(rec)
	_, err = ds.profileSvc.Get(admin, "cold-follow")
	require.ErrorIs(t, err, provider.ErrProfileNotFound)
	assert.Zero(t, runnerFake.total())
	assert.Zero(t, runnerFake.modelProbeCount())
	assert.Zero(t, fetches.Load())

	// Positive controls: pinned create and pinned edit stay local pre-readiness.
	rec = do(http.MethodPost, "/api/v1/profiles", `{"alias":"fixed","kind":"chat","model":"claude-haiku-4-5"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = do(http.MethodPut, "/api/v1/profiles/fixed", `{"model":"claude-sonnet-4-5"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	pinned, err := ds.profileSvc.Get(admin, "fixed")
	require.NoError(t, err)
	assert.Equal(t, provider.SelectionPinned, pinned.SelectionMode)
	assert.Equal(t, "claude-sonnet-4-5", pinned.Model)
	assert.Zero(t, runnerFake.total())
	assert.Zero(t, fetches.Load())

	// Cold following update refuses and leaves the stored profile/revision intact.
	rec = do(http.MethodPut, "/api/v1/profiles/fixed", `{"selectionMode":"following","followTarget":{"provider":"anthropic","tier":"sonnet"}}`)
	requireNotReadyREST(rec)
	unchanged, err := ds.profileSvc.Get(admin, "fixed")
	require.NoError(t, err)
	assert.Equal(t, pinned, unchanged)
	assert.Zero(t, runnerFake.total())
	assert.Zero(t, fetches.Load())

	// After transport admission the same requests run real discovery and write.
	ds.readiness.Signal()
	rec = do(http.MethodPost, "/api/v1/profiles", `{"alias":"cold-follow","kind":"chat","selectionMode":"following","followTarget":{"provider":"anthropic","tier":"sonnet"}}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	created, err := ds.profileSvc.Get(admin, "cold-follow")
	require.NoError(t, err)
	assert.Equal(t, provider.SelectionFollowing, created.SelectionMode)
	assert.Equal(t, "claude-sonnet-4-6", created.Model)
	assert.GreaterOrEqual(t, fetches.Load(), int32(1))
	assert.GreaterOrEqual(t, runnerFake.modelProbeCount(), 1)

	rec = do(http.MethodPut, "/api/v1/profiles/fixed", `{"selectionMode":"following","followTarget":{"provider":"anthropic","tier":"sonnet"}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	updated, err := ds.profileSvc.Get(admin, "fixed")
	require.NoError(t, err)
	assert.Equal(t, provider.SelectionFollowing, updated.SelectionMode)
}

func jsonUnmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}
