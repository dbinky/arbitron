package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
)

func TestProfileRoutes_HTTPDepsCarryProfileService(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	require.NotNil(t, ds.profileSvc)
	assert.Same(t, ds.profileSvc, ds.httpDeps().Profiles, "REST must use the same profile service as MCP")
}

func TestProfileRoutes_AdminLifecycleThroughRealRouter(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	h := apiRouterLocal(t, ds)

	rec := apiCall(t, h, http.MethodPost, "/api/v1/profiles", []byte(`{"alias":"p2-chat","kind":"chat","model":"claude-sonnet-4-5"}`))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	created := apiJSON[apidto.ProfileMutation](t, rec)
	assert.Equal(t, "created", created.Status)
	assert.Equal(t, "p2-chat", created.Profile.Alias)
	assert.Equal(t, "pinned", created.Profile.SelectionMode)
	stored, err := ds.profileSvc.Get(ctx, "p2-chat")
	require.NoError(t, err, "SINK: the profile row exists in the stack's store")
	assert.Equal(t, "claude-sonnet-4-5", stored.Model)
	assert.Equal(t, created.Profile.Revision, stored.Revision)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/profiles", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	aliases := map[string]bool{}
	for _, p := range apiJSON[[]apidto.Profile](t, rec) {
		aliases[p.Alias] = true
	}
	assert.True(t, aliases["p2-chat"])
	assert.True(t, aliases["default-chat"])

	rec = apiCall(t, h, http.MethodGet, "/api/v1/profiles/p2-chat", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "claude-sonnet-4-5", apiJSON[apidto.Profile](t, rec).Model)

	body := fmt.Sprintf(`{"model":"claude-haiku-4-5","revision":%d}`, stored.Revision)
	rec = apiCall(t, h, http.MethodPut, "/api/v1/profiles/p2-chat", []byte(body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	updated := apiJSON[apidto.ProfileMutation](t, rec)
	assert.Equal(t, "updated", updated.Status)
	assert.Equal(t, "claude-haiku-4-5", updated.Profile.Model)
	after, err := ds.profileSvc.Get(ctx, "p2-chat")
	require.NoError(t, err)
	assert.Equal(t, "claude-haiku-4-5", after.Model)
	assert.Equal(t, provider.ProfileKindChat, after.Kind, "absent keys keep their stored value")
	assert.Greater(t, after.Revision, stored.Revision)

	rec = apiCall(t, h, http.MethodPut, "/api/v1/profiles/p2-chat", []byte(`{"model":"claude-sonnet-4-5","revision":99}`))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, "CONFLICT", apiJSON[map[string]string](t, rec)["code"])
	unchanged, err := ds.profileSvc.Get(ctx, "p2-chat")
	require.NoError(t, err)
	assert.Equal(t, after, unchanged, "a stale revision must not write")

	rec = apiCall(t, h, http.MethodDelete, "/api/v1/profiles/p2-chat", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"deleted","alias":"p2-chat"}`, rec.Body.String())
	_, err = ds.profileSvc.Get(ctx, "p2-chat")
	assert.ErrorIs(t, err, provider.ErrProfileNotFound)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/profiles/p2-chat", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestProfileRoutes_RegularUserReadsButCannotWrite(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	h := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	before, err := ds.profileSvc.Get(ctx, "default-chat")
	require.NoError(t, err)

	rec := apiCall(t, h, http.MethodGet, "/api/v1/profiles", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotEmpty(t, apiJSON[[]apidto.Profile](t, rec))
	rec = apiCall(t, h, http.MethodGet, "/api/v1/profiles/default-chat", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = apiCall(t, h, http.MethodGet, "/api/v1/providers/capabilities", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = apiCall(t, h, http.MethodPost, "/api/v1/profiles", []byte(`{"alias":"p2-chat","kind":"chat","model":"claude-sonnet-4-5"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	_, err = ds.profileSvc.Get(ctx, "p2-chat")
	assert.ErrorIs(t, err, provider.ErrProfileNotFound, "SINK: nothing was created")

	rec = apiCall(t, h, http.MethodPut, "/api/v1/profiles/default-chat", []byte(`{"model":"claude-haiku-4-5"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = apiCall(t, h, http.MethodDelete, "/api/v1/profiles/default-chat", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	after, err := ds.profileSvc.Get(ctx, "default-chat")
	require.NoError(t, err)
	assert.Equal(t, before, after, "SINK: the stored row is unchanged")
}

func TestProfileRoutes_CapabilitiesMatchComposedRules(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	require.NotEmpty(t, ds.capabilityRules.Describe(), "the composed ruleset must be loaded")
	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/providers/capabilities", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	want, err := json.Marshal(apimap.CapabilityRules(ds.capabilityRules))
	require.NoError(t, err)
	assert.JSONEq(t, string(want), rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"claude-code"`)
}
