package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/provider"
)

// restProfileStore is an in-memory provider.ProfileStore. It honours every
// argument (alias lookups, duplicate/missing errors) and can inject errors.
type restProfileStore struct {
	mu      sync.Mutex
	rows    map[string]provider.Profile
	getErr  error
	listErr error
	writes  int
}

func newRestProfileStore(ps ...provider.Profile) *restProfileStore {
	s := &restProfileStore{rows: map[string]provider.Profile{}}
	for _, p := range ps {
		p.Revision = 1
		s.rows[p.Alias] = p
	}
	return s
}

func (s *restProfileStore) Create(_ context.Context, p provider.Profile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[p.Alias]; ok {
		return provider.ErrProfileExists
	}
	s.writes++
	p.Revision = 1
	s.rows[p.Alias] = p
	return nil
}

func (s *restProfileStore) Update(_ context.Context, p provider.Profile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prior, ok := s.rows[p.Alias]
	if !ok {
		return provider.ErrProfileNotFound
	}
	s.writes++
	p.Revision = prior.Revision + 1
	s.rows[p.Alias] = p
	return nil
}

func (s *restProfileStore) Delete(_ context.Context, alias string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[alias]; !ok {
		return provider.ErrProfileNotFound
	}
	s.writes++
	delete(s.rows, alias)
	return nil
}

func (s *restProfileStore) Get(_ context.Context, alias string) (provider.Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return provider.Profile{}, s.getErr
	}
	p, ok := s.rows[alias]
	if !ok {
		return provider.Profile{}, provider.ErrProfileNotFound
	}
	return p, nil
}

func (s *restProfileStore) List(_ context.Context) ([]provider.Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := make([]provider.Profile, 0, len(s.rows))
	for _, p := range s.rows {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out, nil
}

func (s *restProfileStore) Count(_ context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rows), nil
}

func (s *restProfileStore) snapshot(alias string) (provider.Profile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.rows[alias]
	return p, ok
}

func profileFixture() (*restProfileStore, *provider.ProfileService) {
	store := newRestProfileStore(
		provider.Profile{Alias: "b-agent", Kind: provider.ProfileKindAgent, Backend: "claude-code", Model: "claude-sonnet-4-5"},
		provider.Profile{Alias: "a-chat", Kind: provider.ProfileKindChat, Model: "claude-sonnet-4-5"},
	)
	rules := provider.NewCapabilityRules(map[string]provider.BackendCapability{
		"claude-code": {
			Backend:      "claude-code",
			ContextTiers: []provider.ContextWindow{provider.ContextDefault, provider.Context1M},
			EffortLevels: []provider.Effort{provider.EffortDefault, provider.EffortHigh},
			ModelOverrides: map[string]provider.ModelCapability{
				"claude-opus-4-1": {EffortFloor: map[provider.Effort]provider.Effort{provider.EffortMax: provider.EffortHigh}},
			},
		},
		"codex": {Backend: "codex", EffortLevels: []provider.Effort{provider.EffortDefault, provider.EffortLow}},
	})
	return store, provider.NewProfileService(store, rules, nil)
}

func profileMux(svc *provider.ProfileService) chi.Router {
	h := adapthttp.NewProfileHandler(svc)
	r := chi.NewRouter()
	r.Get("/profiles", h.List)
	r.Post("/profiles", h.Create)
	r.Get("/profiles/{alias}", h.Get)
	r.Put("/profiles/{alias}", h.Update)
	r.Delete("/profiles/{alias}", h.Delete)
	r.Get("/providers/capabilities", h.Capabilities)
	return r
}

func profileRouter(svc *provider.ProfileService, id identity.Identity) http.Handler {
	return restAs(profileMux(svc), id)
}

func TestProfileHandler_ListReadableByAdminAndRegularUser(t *testing.T) {
	_, svc := profileFixture()
	for _, id := range []identity.Identity{restAdmin, restUser} {
		rec := restDo(t, profileRouter(svc, id), http.MethodGet, "/profiles", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		got := restJSON[[]apidto.Profile](t, rec)
		require.Len(t, got, 2)
		assert.Equal(t, "a-chat", got[0].Alias)
		assert.Equal(t, "pinned", got[0].SelectionMode)
		assert.Equal(t, "b-agent", got[1].Alias)
		assert.Equal(t, "claude-code", got[1].Backend)
	}
}

func TestProfileHandler_ListWindow(t *testing.T) {
	_, svc := profileFixture()
	rec := restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[[]apidto.Profile](t, rec)
	require.Len(t, got, 1)
	assert.Equal(t, "b-agent", got[0].Alias)

	rec = restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles?limit=abc", nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
}

func TestProfileHandler_ListUnauthenticated(t *testing.T) {
	_, svc := profileFixture()
	rec := restDo(t, profileMux(svc), http.MethodGet, "/profiles", nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, "UNAUTHENTICATED", restErrCode(t, rec))
}

func TestProfileHandler_GetMissingIs404(t *testing.T) {
	_, svc := profileFixture()
	rec := restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles/ghost", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "NOT_FOUND", restErrCode(t, rec))
	assert.Equal(t, "profile not found", restJSON[adapthttp.ErrorResponse](t, rec).Error)
}

func TestProfileHandler_GetEscapedAlias(t *testing.T) {
	_, svc := profileFixture()
	rec := restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles/a%2Dchat", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "a-chat", restJSON[apidto.Profile](t, rec).Alias)
}

func TestProfileHandler_CreateRejectsMalformedBodies(t *testing.T) {
	cases := []struct {
		name string
		body string
		msg  string
	}{
		{"missing alias", `{}`, "alias is required"},
		{"missing kind", `{"alias":"x"}`, "kind is required"},
		{"alias not a string", `{"alias":5,"kind":"chat"}`, ""},
		{"unknown field", `{"alias":"x","kind":"chat","bogus":1}`, ""},
		{"bad context window", `{"alias":"x","kind":"chat","contextWindow":"huge"}`, "invalid context window; check provider_capabilities for supported context tiers"},
		{"bad effort", `{"alias":"x","kind":"chat","effort":"turbo"}`, "invalid effort; check provider_capabilities for supported effort levels"},
		{"follow target not object", `{"alias":"x","kind":"chat","followTarget":"openrouter"}`, "followTarget must be an object with provider and tier"},
		{"follow target provider type", `{"alias":"x","kind":"chat","followTarget":{"provider":1}}`, "followTarget.provider must be a string"},
		{"allowed tools type", `{"alias":"x","kind":"agent","allowedTools":"Read"}`, ""},
		{"not an object", `[1,2]`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, svc := profileFixture()
			rec := restDo(t, profileRouter(svc, restAdmin), http.MethodPost, "/profiles", []byte(tc.body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
			if tc.msg != "" {
				assert.Equal(t, tc.msg, restJSON[adapthttp.ErrorResponse](t, rec).Error)
			}
			_, created := store.snapshot("x")
			assert.False(t, created)
			assert.Zero(t, store.writes)
		})
	}
}

func TestProfileHandler_WritesForbiddenForRegularUser(t *testing.T) {
	store, svc := profileFixture()
	h := profileRouter(svc, restUser)
	before, _ := store.snapshot("a-chat")

	rec := restDo(t, h, http.MethodPost, "/profiles", []byte(`{"alias":"x","kind":"chat","model":"claude-sonnet-4-5"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))
	assert.Equal(t, "forbidden: admin only", restJSON[adapthttp.ErrorResponse](t, rec).Error)

	rec = restDo(t, h, http.MethodPut, "/profiles/a-chat", []byte(`{"model":"claude-haiku-4-5"}`))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))

	rec = restDo(t, h, http.MethodDelete, "/profiles/a-chat", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))

	after, ok := store.snapshot("a-chat")
	require.True(t, ok)
	assert.Equal(t, before, after)
	_, created := store.snapshot("x")
	assert.False(t, created)
	assert.Zero(t, store.writes)
}

func TestProfileHandler_UpdateRejectsBadRevision(t *testing.T) {
	for _, body := range []string{`{"revision":0}`, `{"revision":-3}`, `{"revision":"1"}`, `{"revision":1.5}`} {
		t.Run(body, func(t *testing.T) {
			store, svc := profileFixture()
			rec := restDo(t, profileRouter(svc, restAdmin), http.MethodPut, "/profiles/a-chat", []byte(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Equal(t, "revision must be a positive integer", restJSON[adapthttp.ErrorResponse](t, rec).Error)
			assert.Zero(t, store.writes)
		})
	}
	_, svc := profileFixture()
	rec := restDo(t, profileRouter(svc, restAdmin), http.MethodPut, "/profiles/a-chat", []byte(`{"alias":"renamed"}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "alias is the identity key and is not an update field")
	assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
}

func TestProfileHandler_DeleteMissingIs404ForAdmin(t *testing.T) {
	store, svc := profileFixture()
	rec := restDo(t, profileRouter(svc, restAdmin), http.MethodDelete, "/profiles/ghost", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "NOT_FOUND", restErrCode(t, rec))
	assert.Zero(t, store.writes)
}

func TestProfileHandler_ErrorsUseStaticMessages(t *testing.T) {
	store, svc := profileFixture()
	store.getErr = fmt.Errorf("sqlite /srv/SYNTHETIC-PW/arbitron.db: %w", provider.ErrProfileNotFound)
	rec := restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles/a-chat", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "profile not found", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-PW")

	store.getErr = fmt.Errorf("sqlite /srv/SYNTHETIC-PW/arbitron.db: %w", provider.ErrAdvanceConflict)
	rec = restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles/a-chat", nil)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "CONFLICT", restErrCode(t, rec))
	assert.Equal(t, "profile changed concurrently: re-read it (profile_get) and retry", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-PW")

	store.listErr = errors.New("dial https://user:SYNTHETIC-PW@example.invalid/x: refused")
	rec = restDo(t, profileRouter(svc, restUser), http.MethodGet, "/profiles", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "INTERNAL_ERROR", restErrCode(t, rec))
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-PW")
}

func TestProfileHandler_CapabilitiesProjection(t *testing.T) {
	_, svc := profileFixture()
	rec := restDo(t, profileRouter(svc, restUser), http.MethodGet, "/providers/capabilities", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{
		"claude-code":{"backend":"claude-code","contextTiers":["default","1m"],"effortLevels":["default","high"],
			"modelOverrides":{"claude-opus-4-1":{"effortFloor":{"max":"high"}}}},
		"codex":{"backend":"codex","effortLevels":["default","low"]}}`, rec.Body.String())
}

// Authorization lives in the service: with no store at all, a regular caller
// is refused before any persistence is touched.
func TestProfileService_AuthorizationAtService(t *testing.T) {
	svc := provider.NewProfileService(nil, provider.CapabilityRules{}, nil)
	regular := identity.WithIdentity(context.Background(), restUser)
	_, _, err := svc.Create(regular, provider.Profile{Alias: "x", Kind: provider.ProfileKindChat})
	assert.ErrorIs(t, err, identity.ErrForbidden)
	model := "claude-haiku-4-5"
	_, _, err = svc.UpdatePatch(regular, "a-chat", provider.ProfilePatch{Model: &model})
	assert.ErrorIs(t, err, identity.ErrForbidden)
	assert.ErrorIs(t, svc.Delete(regular, "a-chat"), identity.ErrForbidden)
	_, err = svc.List(context.Background())
	assert.ErrorIs(t, err, identity.ErrUnauthenticated)
	_, err = svc.Capabilities(context.Background())
	assert.ErrorIs(t, err, identity.ErrUnauthenticated)
}
