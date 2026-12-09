package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/provider"
	settingsdomain "github.com/arbitron/arbitron/domain/settings"
)

const (
	wiringConnKey = "sk-test-SYNTHETIC-0001"
	wiringConnURL = "https://user:SYNTHETIC-PW@example.invalid/x"
)

func setConnMasterKey(t *testing.T) {
	t.Helper()
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5d}, 32)))
}

func connRows(t *testing.T, ds *domainStack, name string) int {
	t.Helper()
	var n int
	require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM connections WHERE name = ?`, name).Scan(&n))
	return n
}

func connRouteErr(t *testing.T, body []byte) (code, message string) {
	t.Helper()
	var env struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(body, &env), string(body))
	return env.Code, env.Error
}

// Drives every connection route through the production router built from
// ds.httpDeps() and asserts the SINKS: the connections row and the sealed
// key (ds.connStore.Reveal). It fails if httpDeps drops Connections or
// ModelDiscovery.
func TestConnectionRoutesWiring_RealRouterLifecycleAndSinks(t *testing.T) {
	setConnMasterKey(t)
	ds, _ := bootGroupAuthoringStack(t)
	h := apiRouterLocal(t, ds)
	rawURL := wiringConnURL + "?token=" + wiringConnKey

	rec := apiCall(t, h, http.MethodPost, "/api/v1/connections", []byte(`{"name":"conn-one","provider":"openrouter","baseUrl":"`+rawURL+`","apiKey":"`+wiringConnKey+`","extras":{"session-token":"`+wiringConnKey+`","endpoint":"user:SYNTHETIC-PW@example.invalid/x","region":"us-east-1","api-version":"2024-02-01"}}`))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-PW")
	assert.NotContains(t, rec.Body.String(), wiringConnKey)
	assert.Equal(t, apidto.ConnectionMutation{Status: "created", Connection: apidto.Connection{
		Name: "conn-one", Provider: "openrouter", BaseURL: "https://example.invalid/x?token=REDACTED",
		Extras: map[string]string{"session-token": "REDACTED", "endpoint": "REDACTED", "region": "us-east-1", "api-version": "2024-02-01"},
	}}, apiJSON[apidto.ConnectionMutation](t, rec))

	var prov, base string
	require.NoError(t, ds.db.QueryRow(`SELECT provider, base_url FROM connections WHERE name = ?`, "conn-one").Scan(&prov, &base))
	assert.Equal(t, "openrouter", prov)
	assert.Equal(t, rawURL, base, "the store keeps the operator's URL; only the projection redacts")
	key, err := ds.connStore.Reveal(context.Background(), "conn-one")
	require.NoError(t, err)
	assert.Equal(t, wiringConnKey, key, "the request key was sealed by the production store")
	stored, err := ds.connStore.Get(context.Background(), "conn-one")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"session-token": wiringConnKey, "endpoint": "user:SYNTHETIC-PW@example.invalid/x", "region": "us-east-1", "api-version": "2024-02-01"}, stored.Extras)
	var sealed string
	require.NoError(t, ds.db.QueryRow(`SELECT api_key_cipher FROM connections WHERE name = ?`, "conn-one").Scan(&sealed))
	assert.NotEmpty(t, sealed)
	assert.NotContains(t, sealed, wiringConnKey, "the database contains ciphertext, not the request key")

	rec = apiCall(t, h, http.MethodGet, "/api/v1/connections/conn%2Done", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "conn-one", apiJSON[apidto.Connection](t, rec).Name)
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-PW")

	// A provider with no probe: discovery answers without any network call.
	rec = apiCall(t, h, http.MethodPost, "/api/v1/connections", []byte(`{"name":"conn-two","provider":"mystery-provider","baseUrl":"https://api.example.invalid/v1","apiKey":"`+wiringConnKey+`"}`))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = apiCall(t, h, http.MethodGet, "/api/v1/connections/conn-two/models", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	view := apiJSON[apidto.DiscoveryView](t, rec)
	assert.Equal(t, "conn-two", view.Connection)
	assert.False(t, view.ListingSupported)
	assert.NotNil(t, view.Models)
	assert.Empty(t, view.Models)

	rec = apiCall(t, h, http.MethodGet, "/api/v1/connections?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	page := apiJSON[[]apidto.Connection](t, rec)
	require.Len(t, page, 1)
	assert.Equal(t, "conn-two", page[0].Name, "ordered by name like the store")

	rec = apiCall(t, h, http.MethodPut, "/api/v1/connections/conn%2Done", []byte(`{"provider":"openrouter","baseUrl":"https://api.example.invalid/v2","extras":{"region-hint":"eu"}}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.Connection{Name: "conn-one", Provider: "openrouter", BaseURL: "https://api.example.invalid/v2", Extras: map[string]string{"region-hint": "eu"}},
		apiJSON[apidto.ConnectionMutation](t, rec).Connection)
	require.NoError(t, ds.db.QueryRow(`SELECT base_url FROM connections WHERE name = ?`, "conn-one").Scan(&base))
	assert.Equal(t, "https://api.example.invalid/v2", base)
	key, err = ds.connStore.Reveal(context.Background(), "conn-one")
	require.NoError(t, err)
	assert.Equal(t, wiringConnKey, key, "an update without apiKey keeps the sealed key")

	rec = apiCall(t, h, http.MethodDelete, "/api/v1/connections/conn%2Done", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.ConnectionDeleteResult{Status: "deleted", Connection: "conn-one"}, apiJSON[apidto.ConnectionDeleteResult](t, rec))
	assert.Zero(t, connRows(t, ds, "conn-one"))

	rec = apiCall(t, h, http.MethodGet, "/api/v1/connections/conn-one", nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	code, _ := connRouteErr(t, rec.Body.Bytes())
	assert.Equal(t, "NOT_FOUND", code)
}

// No regular user may use any connection route: refused by the production
// services through the real router, with no row written.
func TestConnectionRoutesWiring_RegularUserRefusedThroughRealRouter(t *testing.T) {
	setConnMasterKey(t)
	ds, _ := bootGroupAuthoringStack(t)
	admin := adminCtxForLocalUser(t, ds)
	require.NoError(t, ds.connSvc.Create(admin, connectionFixture(), wiringConnKey))
	regular := apiRegular(apiRegularUser)
	h := apiRouterAs(t, ds, regular)

	for _, req := range []struct {
		method, target string
		body           []byte
	}{
		{http.MethodGet, "/api/v1/connections", nil},
		{http.MethodGet, "/api/v1/connections/conn-admin", nil},
		{http.MethodPost, "/api/v1/connections", []byte(`{"name":"regular-attempt","provider":"openrouter","baseUrl":"https://api.example.invalid/v1","apiKey":"` + wiringConnKey + `"}`)},
		{http.MethodPut, "/api/v1/connections/conn-admin", []byte(`{"provider":"openrouter","baseUrl":"https://api.example.invalid/v9"}`)},
		{http.MethodDelete, "/api/v1/connections/conn-admin", nil},
		{http.MethodGet, "/api/v1/connections/conn-admin/models", nil},
	} {
		rec := apiCall(t, h, req.method, req.target, req.body)
		require.Equal(t, http.StatusForbidden, rec.Code, "%s %s: %s", req.method, req.target, rec.Body.String())
		code, msg := connRouteErr(t, rec.Body.Bytes())
		assert.Equal(t, "FORBIDDEN", code)
		assert.Equal(t, "forbidden: admin only", msg)
	}
	assert.Zero(t, connRows(t, ds, "regular-attempt"))
	assert.Equal(t, 1, connRows(t, ds, "conn-admin"))
	var base string
	require.NoError(t, ds.db.QueryRow(`SELECT base_url FROM connections WHERE name = ?`, "conn-admin").Scan(&base))
	assert.Equal(t, "https://api.example.invalid/v1", base)

	regularCtx := identity.WithIdentity(context.Background(), regular)
	_, err := ds.connSvc.List(regularCtx)
	assert.ErrorIs(t, err, identity.ErrForbidden)
	_, err = ds.modelDiscovery.Discover(regularCtx, "conn-admin")
	assert.ErrorIs(t, err, identity.ErrForbidden)
}

// TestDEPSecretOutput_SystemSettingsCatalogURLIsRedacted pins the owner
// decision DEP-SECRET-OUTPUT (2026-12-04): GET /api/v1/system/settings returns
// catalogUrl through apimap.RedactURLCredentials; the stored value is intact.
func TestDEPSecretOutput_SystemSettingsCatalogURLIsRedacted(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	catalog := "https://catalog.example.invalid/api.json?token=sk-test-SYNTHETIC-0001"
	_, err := ds.SystemSettings.Update(adminCtxForLocalUser(t, ds), settingsdomain.Patch{CatalogURL: &catalog})
	require.NoError(t, err)

	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/system/settings", nil)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "sk-test-SYNTHETIC-0001")
	assert.Equal(t,
		`{"catalogUrl":"https://catalog.example.invalid/api.json?token=REDACTED","teamsWebhookUrl":"","teamsConfigured":false}`+"\n",
		rec.Body.String())
	// Both settings write responses and subsequent reads use the public mapper.
	rec = apiCall(t, apiRouterLocal(t, ds), http.MethodPut, "/api/v1/system/settings", []byte(`{"catalogUrl":"`+catalog+`"}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "sk-test-SYNTHETIC-0001")
	assert.Contains(t, rec.Body.String(), `"catalogUrl":"https://catalog.example.invalid/api.json?token=REDACTED"`)

	// A public placeholder cannot round-trip into the internal catalog source.
	rec = apiCall(t, apiRouterLocal(t, ds), http.MethodPut, "/api/v1/system/settings", []byte(`{"catalogUrl":"https://catalog.example.invalid/api.json?token=REDACTED"}`))
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	code, message := connRouteErr(t, rec.Body.Bytes())
	assert.Equal(t, "INVALID_SETTINGS", code)
	assert.Contains(t, message, "catalog URL must not contain a redacted value")
	stored, err := ds.SystemSettings.ReadInternal(adminCtxForLocalUser(t, ds))
	require.NoError(t, err)
	assert.Equal(t, catalog, stored.CatalogURL, "redaction is output-only; refusal preserves the source")
}

// connectionFixture is an admin-created connection the regular-user test
// tries (and fails) to read, change and delete.
func connectionFixture() provider.Connection {
	return provider.Connection{Name: "conn-admin", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
}
