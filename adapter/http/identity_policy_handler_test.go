package http_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/modelidentity"
)

// restPolicyStore is a modelidentity.PolicyStore that honours expected revisions.
type restPolicyStore struct {
	mu        sync.Mutex
	policy    modelidentity.IdentityPolicy
	replaces  int
	snapshots int
}

func (s *restPolicyStore) Snapshot(context.Context) (modelidentity.IdentityPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshots++
	return s.policy, nil
}

func (s *restPolicyStore) Replace(_ context.Context, expected int64, rules []modelidentity.PatternRule) (modelidentity.IdentityPolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if expected != s.policy.Revision {
		return modelidentity.IdentityPolicy{}, modelidentity.ErrConflict
	}
	s.replaces++
	s.policy = modelidentity.IdentityPolicy{Revision: expected + 1, Rules: rules}
	return s.policy, nil
}

func (s *restPolicyStore) revision() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy.Revision
}

type restPolicyGate struct {
	mu    sync.Mutex
	calls int
}

func (g *restPolicyGate) WithMutation(ctx context.Context, fn func(context.Context) error) error {
	g.mu.Lock()
	g.calls++
	g.mu.Unlock()
	return fn(ctx)
}

const restOpusRuleJSON = `{"providers":["anthropic"],"tier":"opus","pattern":"claude-opus-(\\d+)","versionGroups":[1]}`

func policyFixture(withGate bool) (*restPolicyStore, *restPolicyGate, *modelidentity.PolicyService) {
	store := &restPolicyStore{policy: modelidentity.IdentityPolicy{Revision: 1, Rules: []modelidentity.PatternRule{
		{Providers: []string{"anthropic"}, Tier: "opus", Pattern: `claude-opus-(\d+)`, VersionGroups: []int{1}},
	}}}
	gate := &restPolicyGate{}
	svc := modelidentity.NewPolicyService(store)
	if withGate {
		svc.SetMutationGate(gate)
	}
	return store, gate, svc
}

func policyMux(svc *modelidentity.PolicyService) chi.Router {
	h := adapthttp.NewIdentityPolicyHandler(svc)
	r := chi.NewRouter()
	r.Get("/model-identity-policy", h.Get)
	r.Put("/model-identity-policy", h.Update)
	return r
}

func TestIdentityPolicyHandler_GetAdmin(t *testing.T) {
	_, _, svc := policyFixture(true)
	rec := restDo(t, restAs(policyMux(svc), restAdmin), http.MethodGet, "/model-identity-policy", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"revision":1,"rules":[`+restOpusRuleJSON+`]}`, rec.Body.String())
}

func TestIdentityPolicyHandler_RegularUserForbidden(t *testing.T) {
	store, gate, svc := policyFixture(true)
	h := restAs(policyMux(svc), restUser)
	rec := restDo(t, h, http.MethodGet, "/model-identity-policy", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "admin only", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	rec = restDo(t, h, http.MethodPut, "/model-identity-policy", []byte(`{"expectedRevision":1,"rules":[`+restOpusRuleJSON+`]}`))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))
	assert.Equal(t, int64(1), store.revision())
	assert.Zero(t, store.snapshots, "authorization precedes every store read")
	assert.Zero(t, store.replaces)
	assert.Zero(t, gate.calls)
}

func TestIdentityPolicyHandler_UpdateAdvancesRevision(t *testing.T) {
	store, gate, svc := policyFixture(true)
	rec := restDo(t, restAs(policyMux(svc), restAdmin), http.MethodPut, "/model-identity-policy",
		[]byte(`{"expectedRevision":1,"rules":[`+restOpusRuleJSON+`]}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[apidto.IdentityPolicy](t, rec)
	assert.Equal(t, int64(2), got.Revision)
	assert.Equal(t, int64(2), store.revision(), "SINK: the store holds the new revision")
	assert.Equal(t, 1, gate.calls, "the write runs under the mutation gate")
}

func TestIdentityPolicyHandler_UpdateStaleRevisionConflicts(t *testing.T) {
	store, _, svc := policyFixture(true)
	rec := restDo(t, restAs(policyMux(svc), restAdmin), http.MethodPut, "/model-identity-policy",
		[]byte(`{"expectedRevision":7,"rules":[`+restOpusRuleJSON+`]}`))
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "CONFLICT", restErrCode(t, rec))
	assert.Equal(t, "identity policy revision conflict: re-read the policy and retry", restJSON[adapthttp.ErrorResponse](t, rec).Error)
	assert.Equal(t, int64(1), store.revision())
	assert.Zero(t, store.replaces)
}

func TestIdentityPolicyHandler_UpdatePreservesIntegerRevision(t *testing.T) {
	store, _, svc := policyFixture(true)
	store.policy.Revision = 9007199254740993 // First integer not representable by float64.
	h := restAs(policyMux(svc), restAdmin)
	rec := restDo(t, h, http.MethodPut, "/model-identity-policy",
		[]byte(`{"expectedRevision":9007199254740993,"rules":[`+restOpusRuleJSON+`]}`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, int64(9007199254740994), store.revision())
	assert.Equal(t, store.revision(), restJSON[apidto.IdentityPolicy](t, rec).Revision)

	rec = restDo(t, h, http.MethodPut, "/model-identity-policy",
		[]byte(`{"expectedRevision":9223372036854775807,"rules":[`+restOpusRuleJSON+`]}`))
	assert.Equal(t, http.StatusConflict, rec.Code, "a positive int64 is valid input, but stale")
	assert.Equal(t, int64(9007199254740994), store.revision())
}

func TestIdentityPolicyHandler_UpdateRejectsMalformedBodies(t *testing.T) {
	cases := []struct {
		name string
		body string
		msg  string
	}{
		{"missing revision", `{"rules":[` + restOpusRuleJSON + `]}`, "expectedRevision must be a positive integer"},
		{"zero revision", `{"expectedRevision":0,"rules":[]}`, "expectedRevision must be a positive integer"},
		{"string revision", `{"expectedRevision":"1","rules":[]}`, "expectedRevision must be a positive integer"},
		{"fractional revision", `{"expectedRevision":1.5,"rules":[]}`, "expectedRevision must be a positive integer"},
		{"fraction rounded by float64", `{"expectedRevision":1.00000000000000001,"rules":[` + restOpusRuleJSON + `]}`, "expectedRevision must be a positive integer"},
		{"revision overflow", `{"expectedRevision":9223372036854775808,"rules":[]}`, "expectedRevision must be a positive integer"},
		{"missing rules", `{"expectedRevision":1}`, "rules must be an array"},
		{"rules object", `{"expectedRevision":1,"rules":{}}`, "rules must be an array"},
		{"rule not object", `{"expectedRevision":1,"rules":[1]}`, "rules[0] must be an object"},
		{"providers type", `{"expectedRevision":1,"rules":[{"providers":"anthropic"}]}`, "rules[0].providers must be an array of strings"},
		{"tier type", `{"expectedRevision":1,"rules":[{"tier":1}]}`, "rules[0].tier must be a string"},
		{"pattern type", `{"expectedRevision":1,"rules":[{"pattern":1}]}`, "rules[0].pattern must be a string"},
		{"version groups type", `{"expectedRevision":1,"rules":[{"versionGroups":[1.5]}]}`, "rules[0].versionGroups must be an array of integers"},
		{"snake case key", `{"expectedRevision":1,"rules":[{"version_groups":[1]}]}`, `rules[0] has unknown field "version_groups"`},
		{"unknown top-level", `{"expectedRevision":1,"rules":[],"extra":1}`, "unknown identity policy field"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, gate, svc := policyFixture(true)
			rec := restDo(t, restAs(policyMux(svc), restAdmin), http.MethodPut, "/model-identity-policy", []byte(tc.body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Equal(t, tc.msg, restJSON[adapthttp.ErrorResponse](t, rec).Error)
			assert.Equal(t, int64(1), store.revision())
			assert.Zero(t, gate.calls)
		})
	}
}

func TestIdentityPolicyHandler_InvalidRulesUseDomainValidation(t *testing.T) {
	store, _, svc := policyFixture(true)
	rec := restDo(t, restAs(policyMux(svc), restAdmin), http.MethodPut, "/model-identity-policy", []byte(`{"expectedRevision":1,"rules":[]}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
	assert.Contains(t, restJSON[adapthttp.ErrorResponse](t, rec).Error, "at least one rule is required")
	assert.Equal(t, int64(1), store.revision())
}

func TestIdentityPolicyHandler_NoMutationGateIsUnavailable(t *testing.T) {
	store, _, svc := policyFixture(false)
	rec := restDo(t, restAs(policyMux(svc), restAdmin), http.MethodPut, "/model-identity-policy",
		[]byte(`{"expectedRevision":1,"rules":[`+restOpusRuleJSON+`]}`))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "UNAVAILABLE", restErrCode(t, rec))
	assert.Equal(t, int64(1), store.revision())
}

// Authorization lives in the services: both refuse a regular caller before any
// store, gate or refresh collaborator is touched (here: none is configured).
func TestCatalogAndPolicyServices_AuthorizationAtService(t *testing.T) {
	regular := identity.WithIdentity(context.Background(), restUser)
	catalog := &modelcatalog.AdminService{}
	_, err := catalog.List(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)
	_, err = catalog.RefreshNow(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)
	_, err = catalog.List(context.Background())
	assert.ErrorIs(t, err, identity.ErrUnauthenticated)
	_, err = catalog.RefreshNow(context.Background())
	assert.ErrorIs(t, err, identity.ErrUnauthenticated)

	store, gate, svc := policyFixture(true)
	_, err = svc.Get(regular)
	assert.ErrorIs(t, err, identity.ErrForbidden)
	_, err = svc.Update(regular, 1, store.policy.Rules)
	assert.ErrorIs(t, err, identity.ErrForbidden)
	_, err = svc.Get(context.Background())
	assert.ErrorIs(t, err, identity.ErrUnauthenticated)
	_, err = svc.Update(context.Background(), 1, store.policy.Rules)
	assert.ErrorIs(t, err, identity.ErrUnauthenticated)
	assert.Zero(t, store.snapshots, "service refuses before reading storage")
	assert.Zero(t, store.replaces, "service refuses before replacing storage")
	assert.Zero(t, gate.calls)
}
