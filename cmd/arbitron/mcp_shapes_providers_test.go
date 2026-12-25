package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
)

// Synthetic secrets only. shapeCredURL carries a password in its userinfo,
// which apimap.Connection must redact on both surfaces.
const (
	shapeProviderKey = "sk-test-SYNTHETIC-0001"
	shapeCredPW      = "SYNTHETIC-PW"
	shapeCredURL     = "https://user:SYNTHETIC-PW@example.invalid/x"
	shapeCredAltURL  = "https://user:SYNTHETIC-PW@example.invalid/y"
	shapeConn        = "shape-conn"
	shapeConnB       = "shape-conn-b"
	shapeGateway     = "shape-gateway"
	shapeProfile     = "shape-chat"
	shapeModel       = "claude-sonnet-4-5"
	shapeModelNext   = "claude-haiku-4-5"
)

// checkRefreshReportRaw validates the production report identity against the
// durable catalog cycle before either generated scalar can be masked.
func checkRefreshReportRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		body, ok := o.Value.(map[string]any)
		require.True(t, ok)
		id, ok := body["id"].(string)
		require.True(t, ok)
		require.Regexp(t, `^refresh-[0-9a-f]{16}$`, id, "modelcatalog.newReportID format; not a UUID")
		rawAt, ok := body["at"].(string)
		require.True(t, ok)
		at, err := time.Parse(time.RFC3339, rawAt)
		require.NoError(t, err)
		require.False(t, at.IsZero())
		view, err := o.Stack.catalogStore.Snapshot(o.Context)
		require.NoError(t, err)
		found := false
		for _, report := range view.Reports {
			if report.ID == id {
				require.Equal(t, report.At.UTC().Format(time.RFC3339), rawAt)
				require.JSONEq(t, shapeJSON(t, apimap.RefreshReport(modelcatalog.ProjectReport(report))), shapeJSON(t, o.Value), "the entire returned report must match its durable row")
				found = true
			}
		}
		require.True(t, found, "returned report must be committed by this stack's real refresh cycle")
	}
}

// shapeProviderTools is this task's slice of the parity table.
var shapeProviderTools = []string{
	"connection_create", "connection_update", "connection_delete", "connection_get", "connection_list", "connection_models",
	"profile_create", "profile_update", "profile_delete", "profile_get", "profile_list", "provider_capabilities",
	"model_catalog_list", "model_catalog_refresh", "model_identity_policy_get", "model_identity_policy_update",
}

// TestMCPShapes_Providers compares every provider-administration tool with its
// REST route on the same seeded stack and identity.
func TestMCPShapes_Providers(t *testing.T) {
	setShapeMasterKey(t)
	runShapeGroup(t, shapeProviderTools...)
}

// setShapeMasterKey lets the stack seal connection keys. It must run before
// bootShapeStack; t.Setenv restores the previous value.
func setShapeMasterKey(t *testing.T) {
	t.Helper()
	t.Setenv("ARBITRON_MASTER_KEY", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5d}, 32)))
}

func shapeJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// shapeDecode re-decodes a parsed JSON value into T, rejecting unknown keys.
func shapeDecode[T any](t *testing.T, v any) T {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader([]byte(shapeJSON(t, v))))
	dec.DisallowUnknownFields()
	var out T
	require.NoError(t, dec.Decode(&out), shapeJSON(t, v))
	return out
}

// shapeAnonymous is a caller with no identity.
func shapeAnonymous(*testing.T, *domainStack) context.Context { return context.Background() }

func seedShapeConnections(names ...string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		ctx := adminCtxForLocalUser(t, ds)
		for _, name := range names {
			require.NoError(t, ds.connSvc.Create(ctx, provider.Connection{
				Name: name, Provider: "openrouter", BaseURL: shapeCredURL, Extras: map[string]string{"team": "shape"},
			}, shapeProviderKey))
		}
	}
}

// seedShapeConnectionInUse points the configured default-chat profile at name,
// so deleting the connection is refused as in use.
func seedShapeConnectionInUse(name string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		res, err := ds.db.Exec("UPDATE profiles SET connection_ref = ? WHERE alias = ?", name, "default-chat")
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "default-chat must be a stored profile")
	}
}

// seedShapeGateway stores a connection whose provider has no model-listing
// probe, so the production discovery path answers without a network call.
func seedShapeGateway(t *testing.T, ds *domainStack) {
	t.Helper()
	require.NoError(t, ds.connSvc.Create(adminCtxForLocalUser(t, ds), provider.Connection{
		Name: shapeGateway, Provider: "custom-gateway", BaseURL: "https://example.invalid/gateway",
	}, shapeProviderKey))
}

// shapeProbes is an in-process probe selector: it lists models or fails.
type shapeProbes struct {
	t      *testing.T
	models []string
	err    error
}

func (p shapeProbes) ProbeFor(b provider.ResolvedBinding) (provider.ConnectionProbe, error) {
	p.t.Helper()
	require.Equal(p.t, "openrouter", b.Provider)
	require.Contains(p.t, []string{shapeConn, "secret-mcp", "secret-rest"}, b.ConnectionRef)
	require.Contains(p.t, []string{shapeCredURL, shapeCredAltURL}, b.BaseURL)
	return p, nil
}

func (p shapeProbes) Probe(ctx context.Context, b provider.ResolvedBinding) (provider.ProbeResult, error) {
	p.t.Helper()
	require.NotNil(p.t, b.RevealKey)
	key, err := b.RevealKey(ctx)
	require.NoError(p.t, err)
	require.Equal(p.t, shapeProviderKey, key, "discovery must consume the stored connection credential")
	if p.err != nil {
		return provider.ProbeResult{}, p.err
	}
	return provider.ProbeResult{Reachable: true, Models: p.models}, nil
}

// shapeSecretProbeErr is an unclassified probe failure whose text carries both
// synthetic secrets.
var shapeSecretProbeErr = errors.New("probe " + shapeCredURL + " rejected " + shapeProviderKey)

// seedShapeDiscovery replaces the stack's discovery service. mcpDeps and
// httpDeps both read ds.modelDiscovery after Seed, so both surfaces use it.
func seedShapeDiscovery(probes shapeProbes) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		probes.t = t
		ds.modelDiscovery = provider.NewModelDiscoveryService(ds.connStore, probes, ds.capabilityRules)
	}
}

func seedShapeProfile(t *testing.T, ds *domainStack) {
	t.Helper()
	_, _, err := ds.profileSvc.Create(adminCtxForLocalUser(t, ds), provider.Profile{
		Alias: shapeProfile, Kind: provider.ProfileKindChat, Model: shapeModel,
		ContextWindow: provider.ContextDefault, Effort: provider.EffortDefault,
	})
	require.NoError(t, err)
}

func requireNoProviderSecrets(t *testing.T, label, raw string) {
	t.Helper()
	for _, secret := range []string{shapeCredPW, shapeProviderKey} {
		require.NotContains(t, raw, secret, "%s leaked a credential", label)
	}
}

func checkNoProviderSecrets(t *testing.T, mcp, rest any) {
	t.Helper()
	requireNoProviderSecrets(t, "MCP", shapeJSON(t, mcp))
	requireNoProviderSecrets(t, "REST", shapeJSON(t, rest))
}

func requireRedactedConnection(t *testing.T, c apidto.Connection) {
	t.Helper()
	assert.NotEmpty(t, c.BaseURL)
	assert.NotContains(t, c.BaseURL, shapeCredPW)
	assert.Contains(t, c.BaseURL, "example.invalid", "redaction keeps the host")
}

func checkRedactedRow(t *testing.T, mcp, rest any) {
	t.Helper()
	checkNoProviderSecrets(t, mcp, rest)
	requireRedactedConnection(t, shapeDecode[apidto.Connection](t, mcp))
}

func checkListLen(n int) func(*testing.T, any, any) {
	return func(t *testing.T, mcp, rest any) {
		t.Helper()
		checkNoProviderSecrets(t, mcp, rest)
		items := shapeDecode[[]json.RawMessage](t, mcp)
		require.NotNil(t, items, "a list is [] never null")
		assert.Len(t, items, n)
	}
}

func checkModelsLen(n int) func(*testing.T, any, any) {
	return func(t *testing.T, mcp, rest any) {
		t.Helper()
		checkNoProviderSecrets(t, mcp, rest)
		view := shapeDecode[apidto.DiscoveryView](t, mcp)
		assert.True(t, view.ListingSupported)
		assert.Len(t, view.Models, n)
	}
}

var shapeListedModels = []string{"anthropic/claude-sonnet-4.5", "openai/gpt-5.2", "z-ai/glm-5.3"}

func checkDiscoveryFamilies(t *testing.T, mcp, rest any) {
	t.Helper()
	checkNoProviderSecrets(t, mcp, rest)
	view := shapeDecode[apidto.DiscoveryView](t, mcp)
	assert.True(t, view.ListingSupported)
	families := map[string]string{
		"anthropic/claude-sonnet-4.5": "anthropic",
		"openai/gpt-5.2":              "openai",
		"z-ai/glm-5.3":                "zhipuai",
	}
	ids := make([]string, 0, len(view.Models))
	for _, m := range view.Models {
		ids = append(ids, m.ID)
		assert.Equal(t, families[m.ID], m.Family, "%s: the real vendor family reaches the sink", m.ID)
	}
	assert.ElementsMatch(t, shapeListedModels, ids)
}

func checkListingUnsupported(t *testing.T, mcp, rest any) {
	t.Helper()
	checkNoProviderSecrets(t, mcp, rest)
	view := shapeDecode[apidto.DiscoveryView](t, mcp)
	assert.False(t, view.ListingSupported)
	require.NotNil(t, view.Models, "models is [] never null")
	assert.Empty(t, view.Models)
}

func init() {
	createArgs := func(name, prov, base string) func(shapeState) map[string]any {
		return shapeArgs("name", name, "provider", prov, "base_url", base, "api_key", shapeProviderKey, "extras", map[string]any{"team": "shape"})
	}
	createBody := func(name, prov, base string) map[string]any {
		return map[string]any{"name": name, "provider": prov, "baseUrl": base, "apiKey": shapeProviderKey, "extras": map[string]any{"team": "shape"}}
	}
	createCall := func(name, prov, base string) func(shapeState) shapeREST {
		return shapeCall(http.MethodPost, "/connections", createBody(name, prov, base))
	}
	oneConn := seedShapes(seedShapeConnections(shapeConn))
	twoConns := seedShapes(seedShapeConnections(shapeConn, shapeConnB))
	listed := shapeProbes{models: shapeListedModels}
	policyArgs := func(expected float64, pattern string) func(shapeState) map[string]any {
		return shapeArgs("expected_revision", expected, "rules", []any{map[string]any{
			"providers": []any{"anthropic"}, "tier": "opus", "pattern": pattern, "version_groups": []any{float64(1)},
		}})
	}
	policyCall := func(expected int, pattern string) func(shapeState) shapeREST {
		return shapeCall(http.MethodPut, "/model-identity-policy", map[string]any{"expectedRevision": expected, "rules": []any{map[string]any{
			"providers": []any{"anthropic"}, "tier": "opus", "pattern": pattern, "versionGroups": []any{1},
		}}})
	}
	const opusPattern = `claude-opus-(\d+)`

	registerShapeCases(
		// connection_create
		shapeCase{Tool: "connection_create", Name: "request row echoed with credentials redacted", Mutates: true,
			MCPArgs: createArgs(shapeConn, "openrouter", shapeCredURL), REST: createCall(shapeConn, "openrouter", shapeCredURL),
			Check: func(t *testing.T, mcp, rest any) {
				checkNoProviderSecrets(t, mcp, rest)
				m := shapeDecode[apidto.ConnectionMutation](t, mcp)
				assert.Equal(t, "created", m.Status)
				requireRedactedConnection(t, m.Connection)
			}},
		shapeCase{Tool: "connection_create", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: createArgs(shapeConn, "openrouter", shapeCredURL), REST: createCall(shapeConn, "openrouter", shapeCredURL)},
		shapeCase{Tool: "connection_create", Name: "duplicate name conflicts", Failure: true, Seed: oneConn,
			MCPArgs: createArgs(shapeConn, "openrouter", shapeCredURL), REST: createCall(shapeConn, "openrouter", shapeCredURL)},
		shapeCase{Tool: "connection_create", Name: "azure without api-version is invalid", Failure: true,
			MCPArgs: createArgs(shapeConn, "azure-openai", "https://example.invalid/azure"), REST: createCall(shapeConn, "azure-openai", "https://example.invalid/azure")},
		shapeCase{Tool: "connection_create", Name: "plain http base url is invalid", Failure: true,
			MCPArgs: createArgs(shapeConn, "openrouter", "http://example.invalid/x"), REST: createCall(shapeConn, "openrouter", "http://example.invalid/x")},

		// connection_update
		shapeCase{Tool: "connection_update", Name: "stored row echoed with extras preserved", Mutates: true, Seed: oneConn,
			MCPArgs: shapeArgs("name", shapeConn, "provider", "openrouter", "base_url", shapeCredAltURL),
			REST:    shapeCall(http.MethodPut, "/connections/"+shapeConn, map[string]any{"provider": "openrouter", "baseUrl": shapeCredAltURL}),
			Check: func(t *testing.T, mcp, rest any) {
				checkNoProviderSecrets(t, mcp, rest)
				m := shapeDecode[apidto.ConnectionMutation](t, mcp)
				assert.Equal(t, "updated", m.Status)
				assert.Equal(t, map[string]string{"team": "shape"}, m.Connection.Extras)
				requireRedactedConnection(t, m.Connection)
			}},
		shapeCase{Tool: "connection_update", Name: "missing connection is not found", Failure: true,
			MCPArgs: shapeArgs("name", "ghost-conn", "provider", "openrouter", "base_url", shapeCredAltURL),
			REST:    shapeCall(http.MethodPut, "/connections/ghost-conn", map[string]any{"provider": "openrouter", "baseUrl": shapeCredAltURL})},
		shapeCase{Tool: "connection_update", Name: "non-admin is forbidden", Failure: true, Seed: oneConn, Ctx: shapeAsUser,
			MCPArgs: shapeArgs("name", shapeConn, "provider", "openrouter", "base_url", shapeCredAltURL),
			REST:    shapeCall(http.MethodPut, "/connections/"+shapeConn, map[string]any{"provider": "openrouter", "baseUrl": shapeCredAltURL})},
		shapeCase{Tool: "connection_update", Name: "switch to azure without api-version is invalid", Failure: true, Seed: oneConn,
			MCPArgs: shapeArgs("name", shapeConn, "provider", "azure-openai", "base_url", "https://example.invalid/azure"),
			REST:    shapeCall(http.MethodPut, "/connections/"+shapeConn, map[string]any{"provider": "azure-openai", "baseUrl": "https://example.invalid/azure"})},

		// connection_delete
		shapeCase{Tool: "connection_delete", Name: "deleted status names the connection", Mutates: true, Seed: oneConn,
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodDelete, "/connections/"+shapeConn, nil)},
		shapeCase{Tool: "connection_delete", Name: "missing connection is not found", Failure: true,
			MCPArgs: shapeArgs("name", "ghost-conn"), REST: shapeCall(http.MethodDelete, "/connections/ghost-conn", nil)},
		shapeCase{Tool: "connection_delete", Name: "non-admin is forbidden", Failure: true, Seed: oneConn, Ctx: shapeAsUser,
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodDelete, "/connections/"+shapeConn, nil)},
		shapeCase{Tool: "connection_delete", Name: "connection in use conflicts", Failure: true,
			Seed:    seedShapes(seedShapeConnections(shapeConn), seedShapeConnectionInUse(shapeConn)),
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodDelete, "/connections/"+shapeConn, nil)},

		// connection_get
		shapeCase{Tool: "connection_get", Name: "credential redaction hides the base url password", Seed: oneConn,
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodGet, "/connections/"+shapeConn, nil),
			Check: checkRedactedRow},
		shapeCase{Tool: "connection_get", Name: "missing connection is not found", Failure: true,
			MCPArgs: shapeArgs("name", "ghost-conn"), REST: shapeCall(http.MethodGet, "/connections/ghost-conn", nil)},
		shapeCase{Tool: "connection_get", Name: "non-admin is forbidden", Failure: true, Seed: oneConn, Ctx: shapeAsUser,
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodGet, "/connections/"+shapeConn, nil)},

		// connection_list
		shapeCase{Tool: "connection_list", Name: "empty store lists nothing",
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/connections", nil), Check: checkListLen(0)},
		shapeCase{Tool: "connection_list", Name: "lists every connection redacted", Seed: twoConns,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/connections", nil), Check: checkListLen(2)},
		shapeCase{Tool: "connection_list", Name: "explicit pagination slices the sorted list", Seed: twoConns,
			MCPArgs: shapeArgs("limit", float64(1), "offset", float64(1)), REST: shapeCall(http.MethodGet, "/connections?limit=1&offset=1", nil),
			Check: func(t *testing.T, mcp, rest any) {
				checkListLen(1)(t, mcp, rest)
				assert.Equal(t, shapeConnB, shapeDecode[[]apidto.Connection](t, mcp)[0].Name)
			}},
		shapeCase{Tool: "connection_list", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/connections", nil)},
		shapeCase{Tool: "connection_list", Name: "invalid window is a bad request", Failure: true,
			MCPArgs: shapeArgs("limit", float64(-1)), REST: shapeCall(http.MethodGet, "/connections?limit=-1", nil)},

		// connection_models
		shapeCase{Tool: "connection_models", Name: "unlisted provider reports listing unsupported", Seed: seedShapes(seedShapeGateway),
			MCPArgs: shapeArgs("name", shapeGateway), REST: shapeCall(http.MethodGet, "/connections/"+shapeGateway+"/models", nil),
			Check: checkListingUnsupported},
		shapeCase{Tool: "connection_models", Name: "lists probed models with their vendor family",
			Seed:    seedShapes(seedShapeConnections(shapeConn), seedShapeDiscovery(listed)),
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodGet, "/connections/"+shapeConn+"/models", nil),
			Check: checkDiscoveryFamilies},
		shapeCase{Tool: "connection_models", Name: "explicit pagination slices the listed models",
			Seed:    seedShapes(seedShapeConnections(shapeConn), seedShapeDiscovery(listed)),
			MCPArgs: shapeArgs("name", shapeConn, "limit", float64(2), "offset", float64(1)),
			REST:    shapeCall(http.MethodGet, "/connections/"+shapeConn+"/models?limit=2&offset=1", nil),
			Check:   checkModelsLen(2)},
		shapeCase{Tool: "connection_models", Name: "missing connection is not found", Failure: true, Seed: seedShapes(seedShapeDiscovery(listed)),
			MCPArgs: shapeArgs("name", "ghost-conn"), REST: shapeCall(http.MethodGet, "/connections/ghost-conn/models", nil)},
		shapeCase{Tool: "connection_models", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			Seed:    seedShapes(seedShapeConnections(shapeConn), seedShapeDiscovery(listed)),
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodGet, "/connections/"+shapeConn+"/models", nil)},
		shapeCase{Tool: "connection_models", Name: "secret-bearing probe failure is sanitized", Failure: true,
			Seed:    seedShapes(seedShapeConnections(shapeConn), seedShapeDiscovery(shapeProbes{err: shapeSecretProbeErr})),
			MCPArgs: shapeArgs("name", shapeConn), REST: shapeCall(http.MethodGet, "/connections/"+shapeConn+"/models", nil)},

		// profile_create
		shapeCase{Tool: "profile_create", Name: "created profile with effective axes", Mutates: true,
			MCPArgs: shapeArgs("alias", shapeProfile, "kind", "chat", "model", shapeModel),
			REST:    shapeCall(http.MethodPost, "/profiles", map[string]any{"alias": shapeProfile, "kind": "chat", "model": shapeModel}),
			Check: func(t *testing.T, mcp, _ any) {
				m := shapeDecode[apidto.ProfileMutation](t, mcp)
				assert.Equal(t, "created", m.Status)
				assert.Equal(t, shapeProfile, m.Profile.Alias)
			}},
		shapeCase{Tool: "profile_create", Name: "duplicate alias conflicts", Failure: true,
			MCPArgs: shapeArgs("alias", "default-chat", "kind", "chat", "model", shapeModel),
			REST:    shapeCall(http.MethodPost, "/profiles", map[string]any{"alias": "default-chat", "kind": "chat", "model": shapeModel})},
		shapeCase{Tool: "profile_create", Name: "unknown effort is invalid", Failure: true,
			MCPArgs: shapeArgs("alias", shapeProfile, "kind", "chat", "model", shapeModel, "effort", "extreme"),
			REST:    shapeCall(http.MethodPost, "/profiles", map[string]any{"alias": shapeProfile, "kind": "chat", "model": shapeModel, "effort": "extreme"})},
		shapeCase{Tool: "profile_create", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: shapeArgs("alias", shapeProfile, "kind", "chat", "model", shapeModel),
			REST:    shapeCall(http.MethodPost, "/profiles", map[string]any{"alias": shapeProfile, "kind": "chat", "model": shapeModel})},

		// profile_update
		shapeCase{Tool: "profile_update", Name: "merged profile with effective axes", Mutates: true, Seed: seedShapes(seedShapeProfile),
			MCPArgs: shapeArgs("alias", shapeProfile, "model", shapeModelNext, "revision", float64(1)),
			REST:    shapeCall(http.MethodPut, "/profiles/"+shapeProfile, map[string]any{"model": shapeModelNext, "revision": 1}),
			Check: func(t *testing.T, mcp, _ any) {
				m := shapeDecode[apidto.ProfileMutation](t, mcp)
				assert.Equal(t, "updated", m.Status)
				assert.Equal(t, shapeModelNext, m.Profile.Model)
			}},
		shapeCase{Tool: "profile_update", Name: "stale revision conflicts", Failure: true, Seed: seedShapes(seedShapeProfile),
			MCPArgs: shapeArgs("alias", shapeProfile, "model", shapeModelNext, "revision", float64(99)),
			REST:    shapeCall(http.MethodPut, "/profiles/"+shapeProfile, map[string]any{"model": shapeModelNext, "revision": 99})},
		shapeCase{Tool: "profile_update", Name: "missing profile is not found", Failure: true,
			MCPArgs: shapeArgs("alias", "ghost-profile", "model", shapeModelNext),
			REST:    shapeCall(http.MethodPut, "/profiles/ghost-profile", map[string]any{"model": shapeModelNext})},
		shapeCase{Tool: "profile_update", Name: "non-admin is forbidden", Failure: true, Seed: seedShapes(seedShapeProfile), Ctx: shapeAsUser,
			MCPArgs: shapeArgs("alias", shapeProfile, "model", shapeModelNext),
			REST:    shapeCall(http.MethodPut, "/profiles/"+shapeProfile, map[string]any{"model": shapeModelNext})},

		// profile_delete
		shapeCase{Tool: "profile_delete", Name: "deleted status names the alias", Mutates: true, Seed: seedShapes(seedShapeProfile),
			MCPArgs: shapeArgs("alias", shapeProfile), REST: shapeCall(http.MethodDelete, "/profiles/"+shapeProfile, nil)},
		shapeCase{Tool: "profile_delete", Name: "missing profile is not found", Failure: true,
			MCPArgs: shapeArgs("alias", "ghost-profile"), REST: shapeCall(http.MethodDelete, "/profiles/ghost-profile", nil)},
		shapeCase{Tool: "profile_delete", Name: "non-admin is forbidden", Failure: true, Seed: seedShapes(seedShapeProfile), Ctx: shapeAsUser,
			MCPArgs: shapeArgs("alias", shapeProfile), REST: shapeCall(http.MethodDelete, "/profiles/"+shapeProfile, nil)},

		// profile_get
		shapeCase{Tool: "profile_get", Name: "configured profile read by a user", Ctx: shapeAsUser,
			MCPArgs: shapeArgs("alias", "default-chat"), REST: shapeCall(http.MethodGet, "/profiles/default-chat", nil)},
		shapeCase{Tool: "profile_get", Name: "missing profile is not found", Failure: true,
			MCPArgs: shapeArgs("alias", "ghost-profile"), REST: shapeCall(http.MethodGet, "/profiles/ghost-profile", nil)},

		// profile_list
		shapeCase{Tool: "profile_list", Name: "every profile read by a user", Ctx: shapeAsUser,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/profiles", nil), Check: checkListLen(2)},
		shapeCase{Tool: "profile_list", Name: "explicit pagination slices the alias-ordered list",
			MCPArgs: shapeArgs("limit", float64(1), "offset", float64(1)), REST: shapeCall(http.MethodGet, "/profiles?limit=1&offset=1", nil),
			Check: checkListLen(1)},
		shapeCase{Tool: "profile_list", Name: "offset past the end is an empty list",
			MCPArgs: shapeArgs("offset", float64(50)), REST: shapeCall(http.MethodGet, "/profiles?offset=50", nil), Check: checkListLen(0)},
		shapeCase{Tool: "profile_list", Name: "invalid window is a bad request", Failure: true,
			MCPArgs: shapeArgs("limit", float64(0)), REST: shapeCall(http.MethodGet, "/profiles?limit=0", nil)},

		// provider_capabilities
		shapeCase{Tool: "provider_capabilities", Name: "capability rules read by a user", Ctx: shapeAsUser,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/providers/capabilities", nil)},
		shapeCase{Tool: "provider_capabilities", Name: "anonymous caller is unauthenticated", Failure: true, Ctx: shapeAnonymous,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/providers/capabilities", nil)},

		// model_catalog_list
		shapeCase{Tool: "model_catalog_list", Name: "stored catalog view",
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/model-catalog", nil)},
		shapeCase{Tool: "model_catalog_list", Name: "explicit pagination slices entries only",
			MCPArgs: shapeArgs("limit", float64(1)), REST: shapeCall(http.MethodGet, "/model-catalog?limit=1", nil)},
		shapeCase{Tool: "model_catalog_list", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/model-catalog", nil)},
		shapeCase{Tool: "model_catalog_list", Name: "invalid window is a bad request", Failure: true,
			MCPArgs: shapeArgs("offset", float64(-1)), REST: shapeCall(http.MethodGet, "/model-catalog?offset=-1", nil)},

		// model_catalog_refresh
		shapeCase{Tool: "model_catalog_refresh", Name: "refresh report", Mutates: true, Volatile: []string{"/id", "/at"}, RawCheck: checkRefreshReportRaw,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodPost, "/model-catalog/refresh", map[string]any{})},
		shapeCase{Tool: "model_catalog_refresh", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodPost, "/model-catalog/refresh", map[string]any{})},

		// model_identity_policy_get
		shapeCase{Tool: "model_identity_policy_get", Name: "shipped policy and revision",
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/model-identity-policy", nil)},
		shapeCase{Tool: "model_identity_policy_get", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/model-identity-policy", nil)},

		// model_identity_policy_update
		shapeCase{Tool: "model_identity_policy_update", Name: "replaced policy at the next revision", Mutates: true,
			MCPArgs: policyArgs(1, opusPattern), REST: policyCall(1, opusPattern)},
		shapeCase{Tool: "model_identity_policy_update", Name: "stale revision conflicts", Failure: true,
			MCPArgs: policyArgs(7, opusPattern), REST: policyCall(7, opusPattern)},
		shapeCase{Tool: "model_identity_policy_update", Name: "uncompilable pattern is invalid", Failure: true,
			MCPArgs: policyArgs(1, `claude-(`), REST: policyCall(1, `claude-(`)},
		shapeCase{Tool: "model_identity_policy_update", Name: "non-admin is forbidden", Failure: true, Ctx: shapeAsUser,
			MCPArgs: policyArgs(1, opusPattern), REST: policyCall(1, opusPattern)},
	)
}

// bootShapeStackWithLogger is bootShapeStack with the stack's logger replaced
// before Start: startup launches goroutines that read ds.logger, so it must not
// be assigned afterwards.
func bootShapeStackWithLogger(t *testing.T, logger *slog.Logger) *domainStack {
	t.Helper()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		groupTestProfilesYAML
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initDomainWithModelDependencies(context.Background(), configPath, ModelDependencies{
		FetchTransport: catalogHTTPLeaf(func(*http.Request) (*http.Response, error) { return nil, errOfflineCatalog }),
	})
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	ds.logger = logger
	require.NoError(t, ds.Start(context.Background()))
	return ds
}

// TestProviderToolSecretsNeverReachEitherSurface reads the raw bytes of both
// surfaces for every credential-handling path, success and failure alike.
func TestProviderToolSecretsNeverReachEitherSurface(t *testing.T) {
	setShapeMasterKey(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ds := bootShapeStackWithLogger(t, logger)
	previous := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(previous) })
	seedShapeDiscovery(shapeProbes{err: shapeSecretProbeErr})(t, ds)
	ctx := adminCtxForLocalUser(t, ds)
	srv := newMCPServer(ds)
	router := shapeRouter(ds)
	unparsable := "https://user:" + shapeCredPW + "@exa mple.invalid/x"

	for _, step := range []struct {
		label   string
		tool    string
		args    map[string]any
		rest    shapeREST
		isError bool
		status  int
	}{
		{"create", "connection_create",
			map[string]any{"name": "secret-mcp", "provider": "openrouter", "base_url": shapeCredURL, "api_key": shapeProviderKey, "extras": map[string]any{"endpoint": shapeCredURL + "?token=" + shapeProviderKey}},
			shapeREST{Method: http.MethodPost, Target: "/connections", Body: map[string]any{"name": "secret-rest", "provider": "openrouter", "baseUrl": shapeCredURL, "apiKey": shapeProviderKey, "extras": map[string]any{"endpoint": shapeCredURL + "?token=" + shapeProviderKey}}},
			false, http.StatusCreated},
		{"get", "connection_get", map[string]any{"name": "secret-mcp"},
			shapeREST{Method: http.MethodGet, Target: "/connections/secret-rest"}, false, http.StatusOK},
		{"list", "connection_list", map[string]any{},
			shapeREST{Method: http.MethodGet, Target: "/connections"}, false, http.StatusOK},
		{"update", "connection_update",
			map[string]any{"name": "secret-mcp", "provider": "openrouter", "base_url": shapeCredAltURL, "api_key": shapeProviderKey},
			shapeREST{Method: http.MethodPut, Target: "/connections/secret-rest", Body: map[string]any{"provider": "openrouter", "baseUrl": shapeCredAltURL, "apiKey": shapeProviderKey}},
			false, http.StatusOK},
		{"models", "connection_models", map[string]any{"name": "secret-mcp"},
			shapeREST{Method: http.MethodGet, Target: "/connections/secret-rest/models"}, true, http.StatusInternalServerError},
		{"unparsable base url", "connection_create",
			map[string]any{"name": "secret-bad", "provider": "openrouter", "base_url": unparsable, "api_key": shapeProviderKey},
			shapeREST{Method: http.MethodPost, Target: "/connections", Body: map[string]any{"name": "secret-bad-rest", "provider": "openrouter", "baseUrl": unparsable, "apiKey": shapeProviderKey}},
			true, http.StatusBadRequest},
	} {
		t.Run(step.label, func(t *testing.T) {
			status, body := restDo(t, router, ctx, step.rest)
			assert.Equal(t, step.status, status, string(body))
			requireNoProviderSecrets(t, "REST "+step.label, string(body))
			res := callMCPTool(t, srv, ctx, step.tool, step.args)
			assert.Equal(t, step.isError, res.IsError, mcpText(t, res))
			requireNoProviderSecrets(t, "MCP "+step.label, mcpText(t, res))
			requireNoProviderSecrets(t, "logs "+step.label, logs.String())
		})
	}
	require.Contains(t, logs.String(), "connection_models failed", "capture must observe the real diagnostic sink")
}
