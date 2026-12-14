package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/provider"
)

const (
	connTestKey = "sk-test-SYNTHETIC-0001"
	connTestURL = "https://user:SYNTHETIC-PW@example.invalid/x"
)

// restConnStore is an in-memory provider.ConnectionStore. List is ordered by
// name like the SQLite store; createErr forces Create to fail.
type restConnStore struct {
	conns     map[string]provider.Connection
	keys      map[string]string
	createErr error
}

func newRestConnStore() *restConnStore {
	return &restConnStore{conns: map[string]provider.Connection{}, keys: map[string]string{}}
}

func (s *restConnStore) Create(_ context.Context, c provider.Connection, apiKey string) error {
	if s.createErr != nil {
		return s.createErr
	}
	if err := provider.ValidateConnection(c); err != nil {
		return err
	}
	if _, ok := s.conns[c.Name]; ok {
		return provider.ErrConnectionExists
	}
	s.conns[c.Name] = c
	s.keys[c.Name] = apiKey
	return nil
}

func (s *restConnStore) Update(_ context.Context, c provider.Connection, apiKey *string) error {
	if err := provider.ValidateConnection(c); err != nil {
		return err
	}
	if _, ok := s.conns[c.Name]; !ok {
		return provider.ErrConnectionNotFound
	}
	s.conns[c.Name] = c
	if apiKey != nil {
		s.keys[c.Name] = *apiKey
	}
	return nil
}

func (s *restConnStore) Delete(_ context.Context, name string) error {
	if _, ok := s.conns[name]; !ok {
		return provider.ErrConnectionNotFound
	}
	delete(s.conns, name)
	delete(s.keys, name)
	return nil
}

func (s *restConnStore) Get(_ context.Context, name string) (provider.Connection, error) {
	c, ok := s.conns[name]
	if !ok {
		return provider.Connection{}, provider.ErrConnectionNotFound
	}
	return c, nil
}

func (s *restConnStore) List(_ context.Context) ([]provider.Connection, error) {
	out := make([]provider.Connection, 0, len(s.conns))
	for _, c := range s.conns {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *restConnStore) Reveal(_ context.Context, name string) (string, error) {
	k, ok := s.keys[name]
	if !ok {
		return "", provider.ErrConnectionNotFound
	}
	return k, nil
}

// restProfiles is a provider.ProfileLister for the delete-in-use check.
type restProfiles []provider.Profile

func (p restProfiles) List(context.Context) ([]provider.Profile, error) { return p, nil }

// restProbes is a provider.ProbeSelector: noProbe → ErrNoProbeForProvider,
// err → the probe fails with err, otherwise the probe lists models.
type restProbes struct {
	models  []string
	err     error
	noProbe bool
}

func (p restProbes) ProbeFor(b provider.ResolvedBinding) (provider.ConnectionProbe, error) {
	if b.ConnectionRef == "" || b.BaseURL == "" || b.RevealKey == nil {
		return nil, errors.New("missing connection binding")
	}
	if p.noProbe && b.Provider == "mystery-provider" {
		return nil, provider.ErrNoProbeForProvider
	}
	if b.Provider != "openrouter" {
		return nil, errors.New("unexpected probe provider")
	}
	return restProbe{models: p.models, err: p.err, binding: b}, nil
}

type restProbe struct {
	models  []string
	err     error
	binding provider.ResolvedBinding
}

func (p restProbe) Probe(ctx context.Context, b provider.ResolvedBinding) (provider.ProbeResult, error) {
	if b.ConnectionRef != p.binding.ConnectionRef || b.Provider != p.binding.Provider || b.BaseURL != p.binding.BaseURL || b.RevealKey == nil {
		return provider.ProbeResult{}, errors.New("probe binding changed")
	}
	key, err := b.RevealKey(ctx)
	if err != nil {
		return provider.ProbeResult{}, err
	}
	if key != connTestKey {
		return provider.ProbeResult{}, errors.New("unexpected probe credential")
	}
	if p.err != nil {
		return provider.ProbeResult{}, p.err
	}
	return provider.ProbeResult{Reachable: true, Models: p.models}, nil
}

// newConnRouter builds the real router with only the connection deps set and
// no auth middleware; tests inject identities with restAs.
func newConnRouter(store provider.ConnectionStore, profiles provider.ProfileLister, probes provider.ProbeSelector) http.Handler {
	var discovery *provider.ModelDiscoveryService
	if probes != nil {
		discovery = provider.NewModelDiscoveryService(store, probes, provider.CapabilityRules{})
	}
	return adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:         &config.Config{},
		Connections:    provider.NewConnectionService(store, profiles),
		ModelDiscovery: discovery,
	})
}

func connErr(t *testing.T, body string) (code, message string) {
	t.Helper()
	var env struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &env), body)
	return env.Code, env.Error
}

func assertNoConnSecrets(t *testing.T, body string) {
	t.Helper()
	assert.NotContains(t, body, "SYNTHETIC-PW")
	assert.NotContains(t, body, connTestKey)
}

func createBody(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(fields)
	require.NoError(t, err)
	return b
}

func TestConnectionRoutes_AdminLifecycle(t *testing.T) {
	store := newRestConnStore()
	admin := restAs(newConnRouter(store, restProfiles{}, nil), restAdmin)

	rec := restDo(t, admin, http.MethodPost, "/api/v1/connections", createBody(t, map[string]any{
		"name": "c1", "provider": "openrouter", "baseUrl": "https://api.example.invalid/v1", "apiKey": connTestKey,
	}))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assertNoConnSecrets(t, rec.Body.String())
	assert.Equal(t, apidto.ConnectionMutation{Status: "created", Connection: apidto.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}},
		restJSON[apidto.ConnectionMutation](t, rec))
	assert.Equal(t, connTestKey, store.keys["c1"], "the key reaches the store (sealed there) and nowhere else")

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections/c1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}, restJSON[apidto.Connection](t, rec))

	rec = restDo(t, admin, http.MethodPost, "/api/v1/connections", createBody(t, map[string]any{
		"name": "c2", "provider": "openrouter", "baseUrl": "https://api.example.invalid/v1", "apiKey": connTestKey,
	}))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	list := restJSON[[]apidto.Connection](t, rec)
	require.Len(t, list, 2)
	assert.Equal(t, []string{"c1", "c2"}, []string{list[0].Name, list[1].Name})

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	page := restJSON[[]apidto.Connection](t, rec)
	require.Len(t, page, 1)
	assert.Equal(t, "c2", page[0].Name)
	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections?offset=9", nil)
	assert.Equal(t, "[]\n", rec.Body.String())
	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections?limit=0", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))

	rec = restDo(t, admin, http.MethodPut, "/api/v1/connections/c1", createBody(t, map[string]any{
		"provider": "openrouter", "baseUrl": "https://api.example.invalid/v2", "extras": map[string]string{"region-hint": "eu"},
	}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.ConnectionMutation{Status: "updated", Connection: apidto.Connection{
		Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v2", Extras: map[string]string{"region-hint": "eu"},
	}}, restJSON[apidto.ConnectionMutation](t, rec))
	assert.Equal(t, connTestKey, store.keys["c1"], "an update without apiKey keeps the sealed key")

	rec = restDo(t, admin, http.MethodDelete, "/api/v1/connections/c1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.ConnectionDeleteResult{Status: "deleted", Connection: "c1"}, restJSON[apidto.ConnectionDeleteResult](t, rec))
	assert.NotContains(t, store.conns, "c1")

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections/c1", nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	code, msg := connErr(t, rec.Body.String())
	assert.Equal(t, "NOT_FOUND", code)
	assert.Equal(t, `connection "c1" not found`, msg)
}

func TestConnectionRoutes_RegularUsersAreRefusedByTheService(t *testing.T) {
	store := newRestConnStore()
	store.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
	store.keys["c1"] = connTestKey
	router := newConnRouter(store, restProfiles{}, restProbes{models: []string{"m"}})
	put := createBody(t, map[string]any{"provider": "openrouter", "baseUrl": "https://api.example.invalid/v9", "apiKey": connTestKey})
	post := createBody(t, map[string]any{"name": "c2", "provider": "openrouter", "baseUrl": "https://api.example.invalid/v1", "apiKey": connTestKey})

	for name, id := range map[string]identity.Identity{"same department": restUser, "other department": restOther} {
		t.Run(name, func(t *testing.T) {
			h := restAs(router, id)
			for _, req := range []struct {
				method, target string
				body           []byte
			}{
				{http.MethodGet, "/api/v1/connections", nil},
				{http.MethodGet, "/api/v1/connections/c1", nil},
				{http.MethodPost, "/api/v1/connections", post},
				{http.MethodPut, "/api/v1/connections/c1", put},
				{http.MethodDelete, "/api/v1/connections/c1", nil},
				{http.MethodGet, "/api/v1/connections/c1/models", nil},
			} {
				rec := restDo(t, h, req.method, req.target, req.body)
				require.Equal(t, http.StatusForbidden, rec.Code, "%s %s: %s", req.method, req.target, rec.Body.String())
				code, msg := connErr(t, rec.Body.String())
				assert.Equal(t, "FORBIDDEN", code)
				assert.Equal(t, "forbidden: admin only", msg)
			}
			assert.Len(t, store.conns, 1, "no regular-user write reached the store")
			assert.Equal(t, "https://api.example.invalid/v1", store.conns["c1"].BaseURL)
			assert.Equal(t, connTestKey, store.keys["c1"])
		})
	}

	// Authorization is asserted at the services, not the handler.
	regular := identity.WithIdentity(context.Background(), restUser)
	_, err := provider.NewConnectionService(store, restProfiles{}).List(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)
	_, err = provider.NewModelDiscoveryService(store, restProbes{}, provider.CapabilityRules{}).Discover(regular, "c1")
	assert.ErrorIs(t, err, identity.ErrForbidden)
}

func TestConnectionRoutes_AnonymousIs401(t *testing.T) {
	rec := restDo(t, newConnRouter(newRestConnStore(), restProfiles{}, nil), http.MethodGet, "/api/v1/connections", nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	code, msg := connErr(t, rec.Body.String())
	assert.Equal(t, "UNAUTHENTICATED", code)
	assert.Equal(t, "authentication required", msg)
}

func TestConnectionRoutes_ProjectionNeverEchoesCredentials(t *testing.T) {
	store := newRestConnStore()
	admin := restAs(newConnRouter(store, restProfiles{}, nil), restAdmin)
	raw := connTestURL + "?token=" + connTestKey
	proxy := "https://user:SYNTHETIC-PW@proxy.example.invalid/p"

	rec := restDo(t, admin, http.MethodPost, "/api/v1/connections", createBody(t, map[string]any{
		"name": "c1", "provider": "openrouter", "baseUrl": raw, "apiKey": connTestKey,
		"extras": map[string]string{"proxy": proxy, "api-version": "2024-02-01", "session-token": connTestKey, "endpoint": "user:SYNTHETIC-PW@example.invalid/x", "region": "us-east-1"},
	}))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assertNoConnSecrets(t, rec.Body.String())
	want := apidto.Connection{
		Name: "c1", Provider: "openrouter", BaseURL: "https://example.invalid/x?token=REDACTED",
		Extras: map[string]string{"proxy": "https://proxy.example.invalid/p", "api-version": "2024-02-01", "session-token": "REDACTED", "endpoint": "REDACTED", "region": "us-east-1"},
	}
	assert.Equal(t, want, restJSON[apidto.ConnectionMutation](t, rec).Connection)

	for _, target := range []string{"/api/v1/connections/c1", "/api/v1/connections"} {
		rec = restDo(t, admin, http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		assertNoConnSecrets(t, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"baseUrl":"https://example.invalid/x?token=REDACTED"`)
	}
	rec = restDo(t, admin, http.MethodPut, "/api/v1/connections/c1", createBody(t, map[string]any{"provider": "openrouter", "baseUrl": raw, "apiKey": connTestKey}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertNoConnSecrets(t, rec.Body.String())

	// The SINK keeps the operator's exact values; only the projection redacts.
	assert.Equal(t, raw, store.conns["c1"].BaseURL)
	assert.Equal(t, proxy, store.conns["c1"].Extras["proxy"])
	assert.Equal(t, connTestKey, store.conns["c1"].Extras["session-token"])
	assert.Equal(t, "user:SYNTHETIC-PW@example.invalid/x", store.conns["c1"].Extras["endpoint"])
	assert.Equal(t, "us-east-1", store.conns["c1"].Extras["region"])
	assert.Equal(t, "2024-02-01", store.conns["c1"].Extras["api-version"])
	assert.Equal(t, connTestKey, store.keys["c1"])
}

func TestConnectionRoutes_BodyValidation(t *testing.T) {
	store := newRestConnStore()
	store.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
	store.keys["c1"] = connTestKey
	admin := restAs(newConnRouter(store, restProfiles{}, nil), restAdmin)
	big := `{"name":"` + strings.Repeat("a", 1<<20) + `"}`

	for _, tc := range []struct {
		method, target, body, msg string
	}{
		{http.MethodPost, "/api/v1/connections", `{"name":"c9","apiKey":"` + connTestKey + `","bogus":1}`, `unknown field "bogus"`},
		{http.MethodPost, "/api/v1/connections", `{"name":"c9","api_key":"` + connTestKey + `"}`, `unknown field "api_key"`},
		{http.MethodPost, "/api/v1/connections", `[1,2]`, "request body must be a JSON object"},
		{http.MethodPost, "/api/v1/connections", `null`, "request body must be a JSON object"},
		{http.MethodPost, "/api/v1/connections", `{"name":"c9"} {"x":1}`, "unexpected data after the JSON object"},
		{http.MethodPost, "/api/v1/connections", ``, "name is required"},
		{http.MethodPost, "/api/v1/connections", `{"apiKey":"` + connTestKey + `"}`, "name is required"},
		{http.MethodPost, "/api/v1/connections", `{"name":"c9"}`, "apiKey is required"},
		{http.MethodPost, "/api/v1/connections", `{"name":"c9","apiKey":""}`, "apiKey is required"},
		{http.MethodPost, "/api/v1/connections", `{"name":7,"apiKey":"` + connTestKey + `"}`, "name must be a string"},
		{http.MethodPost, "/api/v1/connections", `{"name":"c9","apiKey":"` + connTestKey + `","extras":{"a":1}}`, "extras must be an object of strings"},
		{http.MethodPost, "/api/v1/connections", `{"name":"c9","apiKey":"` + connTestKey + `","extras":[]}`, "extras must be an object of strings"},
		{http.MethodPost, "/api/v1/connections", big, "request body exceeds 1 MiB"},
		{http.MethodPut, "/api/v1/connections/c1", `{"name":"c2"}`, `unknown field "name"`},
		{http.MethodPut, "/api/v1/connections/c1", `{"apiKey":null}`, "apiKey must be a string"},
		{http.MethodPut, "/api/v1/connections/c1", `{"baseUrl":5}`, "baseUrl must be a string"},
	} {
		rec := restDo(t, admin, tc.method, tc.target, []byte(tc.body))
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s %.60s: %s", tc.method, tc.body, rec.Body.String())
		code, msg := connErr(t, rec.Body.String())
		assert.Equal(t, "BAD_REQUEST", code)
		assert.Equal(t, tc.msg, msg, "%.60s", tc.body)
		assertNoConnSecrets(t, rec.Body.String())
	}
	assert.Len(t, store.conns, 1, "no invalid body reached the store")
	assert.Equal(t, "https://api.example.invalid/v1", store.conns["c1"].BaseURL)
}

func TestConnectionRoutes_DomainErrorsAreClassified(t *testing.T) {
	type setup func(s *restConnStore)
	seedC1 := func(s *restConnStore) {
		s.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
		s.keys["c1"] = connTestKey
	}
	cases := []struct {
		name           string
		setup          setup
		profiles       restProfiles
		method, target string
		body           map[string]any
		status         int
		code, msg      string
	}{
		{"duplicate", seedC1, nil, http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "c1", "provider": "openrouter", "baseUrl": "https://api.example.invalid/v1", "apiKey": connTestKey},
			http.StatusConflict, "CONFLICT", `connection "c1" already exists`},
		{"get missing", nil, nil, http.MethodGet, "/api/v1/connections/nope", nil, http.StatusNotFound, "NOT_FOUND", `connection "nope" not found`},
		{"update missing", nil, nil, http.MethodPut, "/api/v1/connections/nope",
			map[string]any{"provider": "openrouter", "baseUrl": "https://api.example.invalid/v1"}, http.StatusNotFound, "NOT_FOUND", `connection "nope" not found`},
		{"delete missing", nil, nil, http.MethodDelete, "/api/v1/connections/nope", nil, http.StatusNotFound, "NOT_FOUND", `connection "nope" not found`},
		{"azure without api-version", nil, nil, http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "az", "provider": "azure", "baseUrl": "https://api.example.invalid", "apiKey": connTestKey},
			http.StatusBadRequest, "BAD_REQUEST", `connection "az": azure connections require an api-version in extras`},
		{"bedrock without region", nil, nil, http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "br", "provider": "bedrock", "baseUrl": "https://api.example.invalid", "apiKey": connTestKey},
			http.StatusBadRequest, "BAD_REQUEST", `connection "br": bedrock connections require region and access-key-id in extras`},
		{"lunaroute with a foreign key", nil, nil, http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "lr", "provider": "lunaroute", "apiKey": connTestKey},
			http.StatusBadRequest, "BAD_REQUEST", `connection "lr": LunaRoute keys start with "lr_"; keys from other providers are rejected, never forwarded through LunaRoute`},
		{"in use", seedC1, restProfiles{{Alias: "p1", ConnectionRef: "c1"}}, http.MethodDelete, "/api/v1/connections/c1", nil,
			http.StatusConflict, "CONFLICT", `connection in use by profiles: connection "c1" in use by profiles [p1]`},
		{"invalid base url", func(s *restConnStore) {
			s.createErr = fmt.Errorf("connection %q: %w: parse %q", "c9", provider.ErrInvalidBaseURL, connTestURL)
		}, nil,
			http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "c9", "provider": "openrouter", "baseUrl": connTestURL, "apiKey": connTestKey},
			http.StatusBadRequest, "BAD_REQUEST", `connection "c9": baseUrl must be an https URL on a public host`},
		{"master key missing", func(s *restConnStore) { s.createErr = provider.ErrMasterKeyMissing }, nil,
			http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "c9", "provider": "openrouter", "baseUrl": "https://api.example.invalid", "apiKey": connTestKey},
			http.StatusServiceUnavailable, "UNAVAILABLE", "internal server error"},
		{"unexpected store error", func(s *restConnStore) {
			s.createErr = errors.New("disk failure near " + connTestURL + " key " + connTestKey)
		}, nil,
			http.MethodPost, "/api/v1/connections",
			map[string]any{"name": "c9", "provider": "openrouter", "baseUrl": "https://api.example.invalid", "apiKey": connTestKey},
			http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newRestConnStore()
			if tc.setup != nil {
				tc.setup(store)
			}
			admin := restAs(newConnRouter(store, tc.profiles, nil), restAdmin)
			var body []byte
			if tc.body != nil {
				body = createBody(t, tc.body)
			}
			rec := restDo(t, admin, tc.method, tc.target, body)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			code, msg := connErr(t, rec.Body.String())
			assert.Equal(t, tc.code, code)
			assert.Equal(t, tc.msg, msg)
			assertNoConnSecrets(t, rec.Body.String())
		})
	}
}

func TestConnectionRoutes_UpdateExtrasAndKeySemantics(t *testing.T) {
	store := newRestConnStore()
	store.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1", Extras: map[string]string{"a": "1"}}
	store.keys["c1"] = "placeholder-not-a-secret"
	admin := restAs(newConnRouter(store, restProfiles{}, nil), restAdmin)
	put := func(extra map[string]any) apidto.Connection {
		t.Helper()
		body := map[string]any{"provider": "openrouter", "baseUrl": "https://api.example.invalid/v1"}
		for k, v := range extra {
			body[k] = v
		}
		rec := restDo(t, admin, http.MethodPut, "/api/v1/connections/c1", createBody(t, body))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assertNoConnSecrets(t, rec.Body.String())
		got := restJSON[apidto.ConnectionMutation](t, rec)
		assert.Equal(t, "updated", got.Status)
		return got.Connection
	}

	assert.Equal(t, map[string]string{"a": "1"}, put(nil).Extras, "absent extras preserve the stored map")
	assert.Equal(t, map[string]string{"a": "1"}, store.conns["c1"].Extras)

	assert.Nil(t, put(map[string]any{"extras": nil}).Extras, "null clears to {} (omitted in the projection)")
	assert.Equal(t, map[string]string{}, store.conns["c1"].Extras)

	assert.Equal(t, map[string]string{"b": "2"}, put(map[string]any{"extras": map[string]string{"b": "2"}}).Extras)
	assert.Equal(t, map[string]string{"b": "2"}, store.conns["c1"].Extras)

	put(map[string]any{"apiKey": ""})
	assert.Equal(t, "placeholder-not-a-secret", store.keys["c1"], `"" preserves the sealed key`)
	put(map[string]any{"apiKey": connTestKey})
	assert.Equal(t, connTestKey, store.keys["c1"], "a non-empty apiKey re-seals")
}

func TestConnectionRoutes_EscapedNameRoundTrips(t *testing.T) {
	store := newRestConnStore()
	store.conns["conn-one"] = provider.Connection{Name: "conn-one", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
	store.keys["conn-one"] = connTestKey
	admin := restAs(newConnRouter(store, restProfiles{}, restProbes{models: []string{"m"}}), restAdmin)

	rec := restDo(t, admin, http.MethodGet, "/api/v1/connections/conn%2Done", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "conn-one", restJSON[apidto.Connection](t, rec).Name)

	rec = restDo(t, admin, http.MethodPut, "/api/v1/connections/conn%2Done", createBody(t, map[string]any{"provider": "openrouter", "baseUrl": "https://api.example.invalid/v2"}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "https://api.example.invalid/v2", store.conns["conn-one"].BaseURL)

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections/conn%2Done/models", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "conn-one", restJSON[apidto.DiscoveryView](t, rec).Connection)

	rec = restDo(t, admin, http.MethodDelete, "/api/v1/connections/conn%2Done", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.ConnectionDeleteResult{Status: "deleted", Connection: "conn-one"}, restJSON[apidto.ConnectionDeleteResult](t, rec))
	assert.Empty(t, store.conns)
}

func TestConnectionModels_WindowAndCamelCaseProjection(t *testing.T) {
	store := newRestConnStore()
	store.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
	store.keys["c1"] = connTestKey
	admin := restAs(newConnRouter(store, restProfiles{}, restProbes{models: []string{"m-c", "m-a", "m-b"}}), restAdmin)

	rec := restDo(t, admin, http.MethodGet, "/api/v1/connections/c1/models", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertNoConnSecrets(t, rec.Body.String())
	body := rec.Body.String()
	for _, key := range []string{`"listingSupported":true`, `"contextTokens":`, `"outputTokens":`, `"requestSettings":`, `"levels":[]`} {
		assert.Contains(t, body, key)
	}
	for _, key := range []string{`listing_supported`, `context_tokens`, `request_settings`} {
		assert.NotContains(t, body, key)
	}
	view := restJSON[apidto.DiscoveryView](t, rec)
	assert.Equal(t, "c1", view.Connection)
	assert.Equal(t, provider.DiscoveryNote, view.Note)
	ids := make([]string, 0, len(view.Models))
	for _, m := range view.Models {
		ids = append(ids, m.ID)
	}
	assert.Equal(t, []string{"m-a", "m-b", "m-c"}, ids)

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections/c1/models?limit=2&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	view = restJSON[apidto.DiscoveryView](t, rec)
	require.Len(t, view.Models, 2)
	assert.Equal(t, []string{"m-b", "m-c"}, []string{view.Models[0].ID, view.Models[1].ID})

	rec = restDo(t, admin, http.MethodGet, "/api/v1/connections/c1/models?limit=abc", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
}

func TestConnectionModels_NoProbeMeansListingUnsupported(t *testing.T) {
	store := newRestConnStore()
	store.conns["c1"] = provider.Connection{Name: "c1", Provider: "mystery-provider", BaseURL: "https://api.example.invalid/v1"}
	store.keys["c1"] = connTestKey
	admin := restAs(newConnRouter(store, restProfiles{}, restProbes{noProbe: true}), restAdmin)

	rec := restDo(t, admin, http.MethodGet, "/api/v1/connections/c1/models", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, apidto.DiscoveryView{Connection: "c1", Provider: "mystery-provider", ListingSupported: false, Note: provider.DiscoveryNote, Models: []apidto.DiscoveredModel{}},
		restJSON[apidto.DiscoveryView](t, rec))
}

func TestConnectionModels_UnavailableAndUnexpectedErrors(t *testing.T) {
	seed := func() *restConnStore {
		s := newRestConnStore()
		s.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://api.example.invalid/v1"}
		s.keys["c1"] = connTestKey
		return s
	}

	// Nil discovery: the route answers 503 rather than disappearing.
	rec := restDo(t, restAs(newConnRouter(seed(), restProfiles{}, nil), restAdmin), http.MethodGet, "/api/v1/connections/c1/models", nil)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "UNAVAILABLE", restErrCode(t, rec))

	// Nil ports inside the service: ErrSelectionPortsMissing → 503.
	portless := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:         &config.Config{},
		Connections:    provider.NewConnectionService(seed(), restProfiles{}),
		ModelDiscovery: provider.NewModelDiscoveryService(nil, nil, nil),
	})
	rec = restDo(t, restAs(portless, restAdmin), http.MethodGet, "/api/v1/connections/c1/models", nil)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "UNAVAILABLE", restErrCode(t, rec))

	for name, tc := range map[string]struct {
		probes restProbes
		target string
		status int
		code   string
	}{
		"unexpected probe error": {restProbes{err: errors.New("dial " + connTestURL + " with " + connTestKey)}, "/api/v1/connections/c1/models", http.StatusInternalServerError, "INTERNAL_ERROR"},
		"gateway failure": {restProbes{err: &provider.LunaRouteFailure{Kind: errors.New("gateway unavailable"), Operation: provider.LunaRouteListModels, Status: 503}},
			"/api/v1/connections/c1/models", http.StatusBadGateway, "UPSTREAM_ERROR"},
		"missing connection": {restProbes{models: []string{"m"}}, "/api/v1/connections/nope/models", http.StatusNotFound, "NOT_FOUND"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := restDo(t, restAs(newConnRouter(seed(), restProfiles{}, tc.probes), restAdmin), http.MethodGet, tc.target, nil)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			assert.Equal(t, tc.code, restErrCode(t, rec))
			assertNoConnSecrets(t, rec.Body.String())
		})
	}
}

// G-1: a client that PUTs back what GET returned must not replace the stored
// secret extra (masked as REDACTED on read) or the URL credentials.
func TestConnectionRoutes_ReadEditWriteKeepsStoredSecrets(t *testing.T) {
	store := newRestConnStore()
	store.conns["bed"] = provider.Connection{
		Name: "bed", Provider: "bedrock", BaseURL: "https://bedrock-runtime.us-east-1.amazonaws.com",
		Extras: map[string]string{"region": "us-east-1", "access-key-id": "AKIA-SYNTHETIC", "proxy": "https://u:pw@p.example.invalid/?token=real"},
	}
	admin := restAs(newConnRouter(store, restProfiles{}, nil), restAdmin)

	rec := restDo(t, admin, http.MethodGet, "/api/v1/connections/bed", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	read := restJSON[apidto.Connection](t, rec)
	require.Equal(t, "REDACTED", read.Extras["access-key-id"])

	// Unchanged write-back with the URL extra still redacted: refused, nothing stored.
	body := map[string]any{"provider": "bedrock", "baseUrl": read.BaseURL, "extras": read.Extras}
	rec = restDo(t, admin, http.MethodPut, "/api/v1/connections/bed", createBody(t, body))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, "AKIA-SYNTHETIC", store.conns["bed"].Extras["access-key-id"])
	assert.Equal(t, "https://u:pw@p.example.invalid/?token=real", store.conns["bed"].Extras["proxy"])

	// Dropping the redacted URL extra, the masked secret merges back to the stored value.
	delete(read.Extras, "proxy")
	body["extras"] = read.Extras
	rec = restDo(t, admin, http.MethodPut, "/api/v1/connections/bed", createBody(t, body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]string{"region": "us-east-1", "access-key-id": "AKIA-SYNTHETIC"}, store.conns["bed"].Extras)
	assertNoConnSecrets(t, rec.Body.String())
}
