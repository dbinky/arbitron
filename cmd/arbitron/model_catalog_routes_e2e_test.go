package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	adaptcrypto "github.com/arbitron/arbitron/adapter/crypto"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
	settingsdomain "github.com/arbitron/arbitron/domain/settings"
)

const (
	restCatalogOldModel = "deepseek/deepseek-v4-flash"
	restCatalogNewModel = "deepseek/deepseek-v4.1-flash"
)

// bootCatalogRESTRoot reuses the TestModelCatalogToolsRootRefreshAndList
// fixture: an unstarted sink root, a following profile on an openrouter
// connection, a token-bearing catalog URL and a fixture-backed refresh that
// replaces ds.modelRefresh (safe: bootSinkRoot never starts the stack).
func bootCatalogRESTRoot(t *testing.T) (*domainStack, context.Context, *fixtureFetcher) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil ||
			r.Header.Get("Authorization") != "Bearer sk-test-SYNTHETIC-0001" ||
			(body.Model != restCatalogOldModel && body.Model != restCatalogNewModel) {
			http.Error(w, "invalid fixture binding", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, body.Model)
	}))
	t.Cleanup(upstream.Close)
	ds := bootSinkRoot(t, `profiles:
  - alias: worker
    kind: chat
    backend: claude-code
    connectionref: refresh-sink
    model: `+restCatalogOldModel+`
    selection_mode: following
    follow_target:
      provider: openrouter
      tier: flash
`, func(string) {})
	ctx := adminCtxForLocalUser(t, ds)
	crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
	require.NoError(t, err)
	require.NoError(t, newSyncingConnStore(adaptsqlite.NewConnectionRepoWithPolicy(ds.db, crypto, provider.AllowAnyURLPolicy), ds.runners.refreshInventory).Create(ctx,
		provider.Connection{Name: "refresh-sink", Provider: "openrouter", BaseURL: upstream.URL}, "sk-test-SYNTHETIC-0001"))
	storeConfiguredFollowing(t, ctx, ds, "worker")
	catalogURL := "https://catalog.example.test/api.json?token=URLSECRET"
	_, err = ds.SystemSettings.Update(ctx, settingsdomain.Patch{CatalogURL: &catalogURL})
	require.NoError(t, err)
	fetcher := &fixtureFetcher{body: refreshCatalogFixture}
	deps := ds.refreshDeps
	deps.Fetcher = fetcher
	refresh, err := newModelRefresh(deps)
	require.NoError(t, err)
	ds.modelRefresh = refresh
	return ds, ctx, fetcher
}

func assertNoCatalogSecrets(t *testing.T, body string) {
	t.Helper()
	assert.NotContains(t, body, "URLSECRET")
	assert.NotContains(t, body, "catalog.example.test")
	assert.NotContains(t, body, "SYNTHETIC-0001")
}

func TestModelCatalogRoutes_HTTPDepsShareMCPAdmin(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	require.NotNil(t, ds.modelRefresh)
	require.NotNil(t, ds.modelRefresh.admin)
	assert.Same(t, ds.modelRefresh.admin, ds.httpDeps().ModelCatalog, "REST must reuse the one refresh coordinator's admin face")
	assert.Same(t, ds.modelRefresh.admin, ds.mcpDeps().ModelCatalog)
	saved := ds.modelRefresh
	ds.modelRefresh = nil
	assert.Nil(t, ds.httpDeps().ModelCatalog, "no typed-nil interface when the refresh is absent")
	h := apiRouterLocal(t, ds)
	rec := apiCall(t, h, http.MethodGet, "/api/v1/model-catalog", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "nil dependency omits the list route")
	rec = apiCall(t, h, http.MethodPost, "/api/v1/model-catalog/refresh", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "nil dependency omits the refresh route")
	ds.modelRefresh = saved
}

func TestModelCatalogRoutes_RefreshAndListThroughRealRouter(t *testing.T) {
	ds, ctx, fetcher := bootCatalogRESTRoot(t)
	h := apiRouterLocal(t, ds)

	rec := apiCall(t, h, http.MethodPost, "/api/v1/model-catalog/refresh", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertNoCatalogSecrets(t, rec.Body.String())
	report := apiJSON[apidto.RefreshReport](t, rec)
	require.NotEmpty(t, report.ID)
	_, err := time.Parse(time.RFC3339, report.At)
	require.NoError(t, err)
	require.Len(t, report.Changes, 1)
	assert.Equal(t, restCatalogNewModel, report.Changes[0].ToModel)
	assert.False(t, report.PublicationPending)
	fetcher.mu.Lock()
	assert.Equal(t, []string{"https://catalog.example.test/api.json?token=URLSECRET"}, fetcher.urls, "the real settings value feeds the cycle")
	fetcher.mu.Unlock()
	stored, err := ds.profileSvc.Get(ctx, "worker")
	require.NoError(t, err)
	assert.Equal(t, restCatalogNewModel, stored.Model, "SINK: the following profile advanced")

	rec = apiCall(t, h, http.MethodGet, "/api/v1/model-catalog", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertNoCatalogSecrets(t, rec.Body.String())
	view := apiJSON[apidto.CatalogView](t, rec)
	ids := []string{}
	for _, r := range view.Reports {
		ids = append(ids, r.ID)
	}
	assert.Contains(t, ids, report.ID, "SINK: the POST report is the stored report")
	usability := map[string]string{}
	for _, e := range view.Entries {
		usability[e.NativeID] = e.Usability
	}
	assert.Equal(t, modelcatalog.UsabilityConfirmed, usability[restCatalogNewModel])
	require.GreaterOrEqual(t, len(view.Entries), 2)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/model-catalog?limit=1&offset=0", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	windowed := apiJSON[apidto.CatalogView](t, rec)
	assert.Len(t, windowed.Entries, 1)
	assert.Len(t, windowed.Reports, len(view.Reports))
}

func TestModelCatalogRoutes_FetchFailureRedactedThroughRealRouter(t *testing.T) {
	ds, ctx, fetcher := bootCatalogRESTRoot(t)
	fetcher.err = errors.New("GET https://catalog.example.test/api.json?token=URLSECRET: upstream failed")
	h := apiRouterLocal(t, ds)
	rec := apiCall(t, h, http.MethodPost, "/api/v1/model-catalog/refresh", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertNoCatalogSecrets(t, rec.Body.String())
	report := apiJSON[apidto.RefreshReport](t, rec)
	assert.Equal(t, map[string]string{"catalog": "fetch_failed"}, report.PathStatus)
	assert.Empty(t, report.SliceStatus, "no provider slice was fetched")
	assert.Empty(t, report.Changes)
	stored, err := ds.profileSvc.Get(ctx, "worker")
	require.NoError(t, err)
	assert.Equal(t, restCatalogOldModel, stored.Model, "SINK: failed fetch cannot advance a profile")
	rec = apiCall(t, h, http.MethodGet, "/api/v1/model-catalog", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertNoCatalogSecrets(t, rec.Body.String())
	view := apiJSON[apidto.CatalogView](t, rec)
	require.NotEmpty(t, view.Reports)
	assert.Equal(t, report, view.Reports[0], "SINK: only the redacted failure report is returned from storage")
}

func TestModelCatalogRoutes_RegularUserForbiddenNoCycle(t *testing.T) {
	ds, ctx, fetcher := bootCatalogRESTRoot(t)
	h := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	rec := apiCall(t, h, http.MethodGet, "/api/v1/model-catalog", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = apiCall(t, h, http.MethodPost, "/api/v1/model-catalog/refresh", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	fetcher.mu.Lock()
	assert.Empty(t, fetcher.urls, "SINK: no refresh cycle ran")
	fetcher.mu.Unlock()
	stored, err := ds.profileSvc.Get(ctx, "worker")
	require.NoError(t, err)
	assert.Equal(t, restCatalogOldModel, stored.Model)
}

func TestIdentityPolicyRoutes_HTTPDepsCarryPolicyService(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	require.NotNil(t, ds.IdentityPolicy)
	assert.Same(t, ds.IdentityPolicy, ds.httpDeps().IdentityPolicy)
}

func TestIdentityPolicyRoutes_GetAndPutThroughRealRouter(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	h := apiRouterLocal(t, ds)
	current, err := ds.IdentityPolicy.Get(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, current.Rules)

	rec := apiCall(t, h, http.MethodGet, "/api/v1/model-identity-policy", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := apiJSON[apidto.IdentityPolicy](t, rec)
	assert.Equal(t, apimap.IdentityPolicy(current), got)

	rules := []apidto.PatternRule{{Providers: []string{"anthropic"}, Tier: "opus", Pattern: `claude-opus-(\d+)`, VersionGroups: []int{1}}}
	require.NotEqual(t, got.Rules, rules, "the request must change policy content, not just its revision")
	body, err := json.Marshal(map[string]any{"expectedRevision": got.Revision, "rules": rules})
	require.NoError(t, err)
	rec = apiCall(t, h, http.MethodPut, "/api/v1/model-identity-policy", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	put := apiJSON[apidto.IdentityPolicy](t, rec)
	assert.Equal(t, got.Revision+1, put.Revision)
	after, err := ds.IdentityPolicy.Get(ctx)
	require.NoError(t, err)
	assert.Equal(t, got.Revision+1, after.Revision, "SINK: the persisted policy advanced")
	assert.Equal(t, rules, put.Rules)
	assert.Equal(t, rules, apimap.IdentityPolicy(after).Rules, "SINK: the exact submitted rules were persisted")

	rec = apiCall(t, h, http.MethodPut, "/api/v1/model-identity-policy", body)
	assert.Equal(t, http.StatusConflict, rec.Code, "the same expectedRevision is now stale")
	unchanged, err := ds.IdentityPolicy.Get(ctx)
	require.NoError(t, err)
	assert.Equal(t, after.Revision, unchanged.Revision)
}

func TestIdentityPolicyRoutes_RegularUserForbidden(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	current, err := ds.IdentityPolicy.Get(ctx)
	require.NoError(t, err)
	h := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	rec := apiCall(t, h, http.MethodGet, "/api/v1/model-identity-policy", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	body, err := json.Marshal(map[string]any{"expectedRevision": current.Revision, "rules": apimap.IdentityPolicy(current).Rules})
	require.NoError(t, err)
	rec = apiCall(t, h, http.MethodPut, "/api/v1/model-identity-policy", body)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	after, err := ds.IdentityPolicy.Get(ctx)
	require.NoError(t, err)
	assert.Equal(t, current.Revision, after.Revision, "SINK: no write happened")
}
