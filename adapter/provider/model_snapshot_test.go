package provider_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	adapterprovider "github.com/arbitron/arbitron/adapter/provider"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSnapshotter(t *testing.T, store *fakeConnectionStore, profiles ...provider.Profile) (*adapterprovider.ProfileCache, *adapterprovider.ModelSnapshotter) {
	t.Helper()
	cache := adapterprovider.NewProfileCacheFromProfiles(profiles...)
	f := newInvFixture()
	var connections provider.ConnectionStore
	if store != nil {
		f.conns.fakeConnectionStore = *store
		connections = store
	}
	return cache, adapterprovider.NewModelSnapshotter(cache, connections, modelidentity.NewVersionResolver(), f.build(t), nil)
}

func TestSnapshotD8RouteValidation(t *testing.T) {
	for _, route := range []string{"azure-openai", "azure-foundry", "azure", "bedrock", "amazon-bedrock"} {
		for _, mode := range []provider.SelectionMode{provider.SelectionPinned, provider.SelectionFollowing} {
			t.Run(route+"/"+string(mode), func(t *testing.T) {
				f := newInvFixture()
				f.addConn(provider.Connection{Name: "native", Provider: route, BaseURL: "https://native.example", Extras: map[string]string{"api-version": "2024-10-21", "region": "us-east-1"}})
				p := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, ConnectionRef: "native", Model: "Configured/Deployment:ID", SelectionMode: mode}
				if mode == provider.SelectionFollowing {
					p.FollowTarget = &provider.FollowTarget{Provider: "openai", Tier: "sol"}
				}
				cache := adapterprovider.NewProfileCacheFromProfiles(p)
				snap := adapterprovider.NewModelSnapshotter(cache, f.conns, modelidentity.NewVersionResolver(), f.build(t), nil)
				wf := &workflow.Workflow{Nodes: []workflow.Node{{ID: "call", Type: workflow.NodeTypeLLMCall, Config: workflow.NodeConfig{ModelProfile: "a"}}}}
				got, err := snap.SnapshotModels(context.Background(), []string{"a"}, wf)
				if mode == provider.SelectionFollowing {
					require.Error(t, err)
					assert.Empty(t, got.Models)
					assert.Empty(t, got.OpaqueRoutes)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"a": p.Model}, got.Models)
				assert.Equal(t, map[string]string{"a": provider.Canonicalize(route)}, got.OpaqueRoutes)
				got.Models["a"], got.OpaqueRoutes["a"] = "mutated", "openai"
				again, err := snap.SnapshotModels(context.Background(), []string{"a"}, wf)
				require.NoError(t, err)
				assert.Equal(t, p.Model, again.Models["a"])
				assert.Equal(t, provider.Canonicalize(route), again.OpaqueRoutes["a"])
			})
		}
	}
}

func TestSnapshotMissingVersionsFails(t *testing.T) {
	f := newInvFixture()
	cache := adapterprovider.NewProfileCacheFromProfiles(provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"})
	snap := adapterprovider.NewModelSnapshotter(cache, nil, nil, f.build(t), nil)
	for _, aliases := range [][]string{nil, {"a"}} {
		got, err := snap.SnapshotModels(context.Background(), aliases, &workflow.Workflow{})
		require.ErrorIs(t, err, provider.ErrSelectionPortsMissing)
		assert.Empty(t, got)
	}
}

func TestSnapshotFollowingCannotUseFixedBedrockSpelling(t *testing.T) {
	f := newInvFixture()
	f.addConn(provider.Connection{Name: "native", Provider: "bedrock", Extras: map[string]string{"region": "us-east-1"}})
	p := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, ConnectionRef: "native", Model: "anthropic.claude-sonnet-4-5-20250929-v1:0", SelectionMode: provider.SelectionFollowing, FollowTarget: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}}
	snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(p), f.conns, modelidentity.NewVersionResolver(), f.build(t), nil)
	got, err := snap.SnapshotModels(context.Background(), []string{"a"}, &workflow.Workflow{})
	require.ErrorIs(t, err, provider.ErrInvalidSelection)
	assert.Empty(t, got)
}

func TestSnapshotSpecificVersionsMustAgree(t *testing.T) {
	for _, different := range []bool{false, true} {
		t.Run(map[bool]string{false: "consistent", true: "conflicting"}[different], func(t *testing.T) {
			f := newInvFixture()
			f.addConn(provider.Connection{Name: "route", Provider: "openrouter"})
			p := provider.Profile{Alias: "a", Kind: provider.ProfileKindAgent, ConnectionRef: "route", Backend: "pi", Model: "deepseek/deepseek-v4-flash"}
			wf := &workflow.Workflow{Nodes: []workflow.Node{{ID: "other", Type: workflow.NodeTypeAgentCall, Config: workflow.NodeConfig{ModelProfile: "a", Backend: "opencode"}}}}
			versions := &snapshotVersions{profile: p, different: different}
			snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(p), f.conns, versions, f.build(t), nil)
			got, err := snap.SnapshotModels(context.Background(), []string{"a"}, wf)
			if different {
				require.Error(t, err)
				assert.Empty(t, got)
			} else {
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"a": "deepseek/deepseek-v4.1-flash"}, got.Models)
				assert.Empty(t, got.OpaqueRoutes)
			}
			assert.ElementsMatch(t, []string{"pi", "opencode"}, versions.backends)
		})
	}
}

// Check every load-bearing route argument; this unit port exercises the version
// contract while the actual inventory supplies the captured workflow routes.
type snapshotVersions struct {
	profile   provider.Profile
	different bool
	backends  []string
}

func (v *snapshotVersions) SpecificVersion(_ context.Context, request provider.VersionRequest) (string, error) {
	if request.Model != v.profile.Model || request.ConnectionRef != v.profile.ConnectionRef || request.RouteProvider != "openrouter" || request.Backend != "pi" && request.Backend != "opencode" {
		return "", errors.New("unexpected captured version request")
	}
	v.backends = append(v.backends, request.Backend)
	if v.different && request.Backend == "pi" {
		return "deepseek/deepseek-v4.2-flash", nil
	}
	return "deepseek/deepseek-v4.1-flash", nil
}

func TestSnapshotCodexCannotInheritD8ConnectionException(t *testing.T) {
	f := newInvFixture()
	f.backend = workflow.BackendCodex
	f.addConn(provider.Connection{Name: "native", Provider: "azure", BaseURL: "https://native.example"})
	for _, model := range []string{"gpt-6.1-sol", "Configured/Deployment:ID"} {
		t.Run(model, func(t *testing.T) {
			p := provider.Profile{Alias: "a", Kind: provider.ProfileKindAgent, ConnectionRef: "native", Model: model}
			snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(p), f.conns, modelidentity.NewVersionResolver(), f.build(t), nil)
			got, err := snap.SnapshotModels(context.Background(), []string{"a"}, &workflow.Workflow{})
			if model == "gpt-6.1-sol" {
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"a": model}, got.Models)
				assert.Empty(t, got.OpaqueRoutes)
			} else {
				require.ErrorIs(t, err, provider.ErrSpecificVersionUnavailable)
				assert.Empty(t, got.Models)
				assert.Empty(t, got.OpaqueRoutes)
			}
		})
	}
}

func TestModelSnapshotter_PinsSubscriptionAndConnectionProfiles(t *testing.T) {
	conns := newFakeConnectionStore()
	conns.put(provider.Connection{Name: "or", Provider: "openrouter"}, "k")
	_, snap := newSnapshotter(t, conns,
		provider.Profile{Alias: "sub", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"},
		provider.Profile{Alias: "routed", Kind: provider.ProfileKindChat, ConnectionRef: "or", Model: "deepseek/deepseek-v4-flash"},
	)

	got, err := snap.SnapshotModels(context.Background(), []string{"sub", "routed"}, &workflow.Workflow{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"sub": "claude-opus-4-1", "routed": "deepseek/deepseek-v4-flash"}, got.Models)
	assert.Empty(t, got.OpaqueRoutes)
}

func TestModelSnapshotter_EmptyAliasesYieldsEmptyNonNilMap(t *testing.T) {
	_, snap := newSnapshotter(t, nil)
	got, err := snap.SnapshotModels(context.Background(), nil, &workflow.Workflow{})
	require.NoError(t, err)
	require.NotNil(t, got.Models)
	require.NotNil(t, got.OpaqueRoutes)
	assert.Empty(t, got.Models)
	assert.Empty(t, got.OpaqueRoutes)
}

func TestModelSnapshotter_RejectsNilCacheAtConstruction(t *testing.T) {
	f := newInvFixture()
	routes := f.build(t)
	assert.PanicsWithValue(t, "provider: NewModelSnapshotter requires a non-nil profile cache", func() {
		adapterprovider.NewModelSnapshotter(nil, nil, modelidentity.NewVersionResolver(), routes, nil)
	})
}

func TestModelSnapshotter_NilWorkflowFails(t *testing.T) {
	_, snap := newSnapshotter(t, nil, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"})
	for _, aliases := range [][]string{nil, {"a"}} {
		got, err := snap.SnapshotModels(context.Background(), aliases, nil)
		require.ErrorContains(t, err, "workflow is required")
		assert.Empty(t, got)
	}
}

func TestModelSnapshotter_UnknownAliasFails(t *testing.T) {
	_, snap := newSnapshotter(t, nil, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"})
	_, err := snap.SnapshotModels(context.Background(), []string{"a", "ghost"}, &workflow.Workflow{})
	require.ErrorIs(t, err, provider.ErrUnknownProfile)
	assert.Contains(t, err.Error(), "ghost")
}

func TestModelSnapshotter_MutableAliasAsksForFixedVersion(t *testing.T) {
	for _, model := range []string{"sonnet", "", "latest", "production-v2"} {
		t.Run(model, func(t *testing.T) {
			_, snap := newSnapshotter(t, nil, provider.Profile{Alias: "m", Kind: provider.ProfileKindChat, Model: model})
			got, err := snap.SnapshotModels(context.Background(), []string{"m"}, &workflow.Workflow{})
			require.ErrorIs(t, err, provider.ErrSpecificVersionUnavailable)
			assert.Empty(t, got)
			assert.Contains(t, err.Error(), `"m"`)
			assert.Contains(t, err.Error(), "fixed model version")
		})
	}
}

func TestModelSnapshotter_MissingConnectionFails(t *testing.T) {
	_, snap := newSnapshotter(t, newFakeConnectionStore(),
		provider.Profile{Alias: "r", Kind: provider.ProfileKindChat, ConnectionRef: "gone", Model: "gpt-4o-2024-08-06"})
	_, err := snap.SnapshotModels(context.Background(), []string{"r"}, &workflow.Workflow{})
	require.ErrorIs(t, err, provider.ErrConnectionNotFound)
}

func TestModelSnapshotter_NilConnectionStoreForRoutedProfileFails(t *testing.T) {
	_, snap := newSnapshotter(t, nil,
		provider.Profile{Alias: "r", Kind: provider.ProfileKindChat, ConnectionRef: "or", Model: "gpt-4o-2024-08-06"})
	_, err := snap.SnapshotModels(context.Background(), []string{"r"}, &workflow.Workflow{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no connection store")
}

func TestModelSnapshotter_CancelledContextFails(t *testing.T) {
	_, snap := newSnapshotter(t, nil, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := snap.SnapshotModels(ctx, []string{"a"}, &workflow.Workflow{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestModelSnapshotter_ActualRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, model, backend string
		wantErr              bool
	}{
		{"deployment Codex", "gpt-5-sol", workflow.BackendCodex, false},
		{"Claude model on Codex", "claude-opus-4-1", workflow.BackendCodex, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInvFixture()
			f.backend = tc.backend
			// Route-only pin validation must not read policy or rediscover models.
			f.policy.err = errors.New("policy unavailable")
			p := provider.Profile{Alias: "a", Kind: provider.ProfileKindAgent, Model: tc.model}
			cache := adapterprovider.NewProfileCacheFromProfiles(p)
			snap := adapterprovider.NewModelSnapshotter(cache, nil, modelidentity.NewVersionResolver(), f.build(t), nil)
			got, err := snap.SnapshotModels(context.Background(), []string{"a"}, &workflow.Workflow{})
			if tc.wantErr {
				require.ErrorIs(t, err, provider.ErrSpecificVersionUnavailable)
				assert.Empty(t, got)
			} else {
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"a": tc.model}, got.Models)
			}
		})
	}
}

// The live coder-pi-sol-high shape: backend pi, no connection, the vendor named
// in pi's model prefix. Pinning must use the prefixed vendor's grammar.
func TestModelSnapshotter_PiSubscriptionProfile(t *testing.T) {
	for _, tc := range []struct {
		model   string
		wantErr bool
	}{
		{"openai-codex/gpt-6.1-sol", false},
		{"anthropic/claude-sonnet-5-5", true},
		{"openai-codex/gpt-6-latest", true},
		{"google/gemini-3-pro", true},
	} {
		t.Run(tc.model, func(t *testing.T) {
			f := newInvFixture()
			p := provider.Profile{Alias: "coder-pi-sol-high", Kind: provider.ProfileKindAgent, Backend: workflow.BackendPi, Model: tc.model}
			cache := adapterprovider.NewProfileCacheFromProfiles(p)
			snap := adapterprovider.NewModelSnapshotter(cache, nil, modelidentity.NewVersionResolver(), f.build(t), nil)
			wf := &workflow.Workflow{Nodes: []workflow.Node{{ID: "implement", Type: workflow.NodeTypeAgentCall, Config: workflow.NodeConfig{ModelProfile: p.Alias}}}}
			got, err := snap.SnapshotModels(context.Background(), []string{p.Alias}, wf)
			if tc.wantErr {
				require.ErrorIs(t, err, provider.ErrSpecificVersionUnavailable)
				assert.Contains(t, err.Error(), "backend pi")
				assert.Empty(t, got.Models)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, map[string]string{p.Alias: tc.model}, got.Models)
		})
	}
}

func TestModelSnapshotter_UnrelatedReadFaultDoesNotStopSnapshot(t *testing.T) {
	f := newInvFixture()
	boom := errors.New("workflow read fault")
	f.wfs = &invWorkflows{scopeErr: boom}
	cache := adapterprovider.NewProfileCacheFromProfiles(provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"})
	snap := adapterprovider.NewModelSnapshotter(cache, nil, modelidentity.NewVersionResolver(), f.build(t), nil)
	got, err := snap.SnapshotModels(context.Background(), []string{"a"}, &workflow.Workflow{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "claude-opus-4-1"}, got.Models)
}

func TestModelSnapshotter_MissingRouteSourceFails(t *testing.T) {
	cache := adapterprovider.NewProfileCacheFromProfiles(provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"})
	snap := adapterprovider.NewModelSnapshotter(cache, nil, modelidentity.NewVersionResolver(), nil, nil)
	got, err := snap.SnapshotModels(context.Background(), []string{"a"}, &workflow.Workflow{})
	require.ErrorContains(t, err, "route source")
	assert.Empty(t, got)
}

// SnapshotProfiles returns one generation as clones: mutating the result must
// not reach the live cache, and every alias comes from the same generation.
func TestProfileCache_SnapshotProfilesReturnsIndependentClones(t *testing.T) {
	cache := adapterprovider.NewProfileCacheFromProfiles(
		provider.Profile{Alias: "a", Kind: provider.ProfileKindAgent, Model: "claude-opus-4-1", AllowedTools: []string{"Read"}, FollowTarget: &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}},
	)
	snap, err := cache.SnapshotProfiles([]string{"a"})
	require.NoError(t, err)
	snap["a"].AllowedTools[0] = "Bash"
	snap["a"].FollowTarget.Provider = "openai"
	delete(snap, "a")

	again, err := cache.SnapshotProfiles([]string{"a"})
	require.NoError(t, err)
	assert.Equal(t, []string{"Read"}, again["a"].AllowedTools)
	assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}, again["a"].FollowTarget)
}

func TestProfileCache_SnapshotProfilesUnknownAliasIsAllOrNothing(t *testing.T) {
	cache := adapterprovider.NewProfileCacheFromProfiles(provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "m-1"})
	got, err := cache.SnapshotProfiles([]string{"a", "ghost"})
	require.ErrorIs(t, err, provider.ErrUnknownProfile)
	assert.Nil(t, got)
}

// Families are counted over the live profiles that pass their own route checks,
// by the vendor of the model each one resolves to.
func TestSnapshotRunnableModelFamilies(t *testing.T) {
	anthropic := modelidentity.ClassifyFamily("", "claude-opus-4-1")
	deepseek := modelidentity.ClassifyFamily("openrouter", "deepseek/deepseek-v4.1-flash")
	require.NotEqual(t, anthropic, deepseek)
	f := newInvFixture()
	f.addConn(provider.Connection{Name: "or", Provider: "openrouter"})
	f.addConn(provider.Connection{Name: "lr", Provider: "lunaroute"})
	chat := func(alias, conn, model string) provider.Profile {
		return provider.Profile{Alias: alias, Kind: provider.ProfileKindChat, ConnectionRef: conn, Model: model}
	}
	sub := chat("sub", "", "claude-opus-4-1")
	prefixed := chat("prefixed", "or", "anthropic/claude-sonnet-4-5-20250929")
	second := chat("second", "or", "deepseek/deepseek-v4.1-flash")
	missing := chat("missing", "gone", "gpt-6.1-sol")
	unroutable := provider.Profile{Alias: "unroutable", Kind: provider.ProfileKindAgent, ConnectionRef: "or", Backend: "no-such-backend", Model: "deepseek/deepseek-v4.1-flash"}
	lunaAlias := chat("luna", "lr", "claude-sonnet-5-lr1")
	lunaFixed := chat("luna-fixed", "lr", "glm-5.3")
	// Both LunaRoute ids are in the loaded table, so the alias is left out for
	// being a revoked Claude-shaped name, not for want of capability facts.
	caps := provider.NewCapabilityRules(nil).WithLunaRouteModels(map[string]provider.LunaRouteModel{
		lunaAlias.Model: {ID: lunaAlias.Model}, lunaFixed.Model: {ID: lunaFixed.Model},
	})
	zhipu := modelidentity.ClassifyFamily("lunaroute", lunaFixed.Model)

	for _, tc := range []struct {
		name     string
		profiles []provider.Profile
		want     []modelidentity.Family
	}{
		{"none", nil, []modelidentity.Family{}},
		{"two spellings of one vendor", []provider.Profile{sub, prefixed}, []modelidentity.Family{anthropic}},
		{"a second vendor", []provider.Profile{sub, prefixed, second}, []modelidentity.Family{anthropic, deepseek}},
		{"unrunnable bindings", []provider.Profile{sub, missing, unroutable}, []modelidentity.Family{anthropic}},
		{"lunaroute claude alias", []provider.Profile{second, lunaAlias}, []modelidentity.Family{deepseek}},
		{"lunaroute fixed id", []provider.Profile{second, lunaFixed}, []modelidentity.Family{deepseek, zhipu}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(tc.profiles...), f.conns, modelidentity.NewVersionResolver(), f.build(t), caps)
			got, err := snap.RunnableModelFamilies(context.Background())
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.want, got)
		})
	}

	t.Run("cancelled", func(t *testing.T) {
		snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(sub), f.conns, modelidentity.NewVersionResolver(), f.build(t), nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := snap.RunnableModelFamilies(ctx)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("store fault", func(t *testing.T) {
		boom := errors.New("store down")
		snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(second), faultyGet{ConnectionStore: f.conns, err: boom}, modelidentity.NewVersionResolver(), f.build(t), nil)
		_, err := snap.RunnableModelFamilies(context.Background())
		require.ErrorIs(t, err, boom)
	})
}

// Bindings that cannot be shown to run are left out, not reported as faults.
func TestSnapshotRunnableModelFamilies_Edges(t *testing.T) {
	sub := provider.Profile{Alias: "sub", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"}
	routed := provider.Profile{Alias: "routed", Kind: provider.ProfileKindChat, ConnectionRef: "or", Model: "deepseek/deepseek-v4.1-flash"}
	unknown := provider.Profile{Alias: "unknown", Kind: provider.ProfileKindChat, Model: "mystery-model-1"}
	f := newInvFixture()
	anthropic := modelidentity.ClassifyFamily("", sub.Model)

	for _, tc := range []struct {
		name     string
		store    provider.ConnectionStore
		profiles []provider.Profile
		want     []modelidentity.Family
	}{
		{"no connection store", nil, []provider.Profile{sub, routed}, []modelidentity.Family{anthropic}},
		{"unresolved identity", f.conns, []provider.Profile{sub, unknown}, []modelidentity.Family{anthropic}},
		{"nothing runnable", f.conns, []provider.Profile{routed, unknown}, []modelidentity.Family{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := adapterprovider.NewModelSnapshotter(adapterprovider.NewProfileCacheFromProfiles(tc.profiles...), tc.store, modelidentity.NewVersionResolver(), f.build(t), nil)
			got, err := snap.RunnableModelFamilies(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("missing ports", func(t *testing.T) {
		cache := adapterprovider.NewProfileCacheFromProfiles(sub)
		_, err := adapterprovider.NewModelSnapshotter(cache, f.conns, modelidentity.NewVersionResolver(), nil, nil).RunnableModelFamilies(context.Background())
		require.Error(t, err)
		_, err = adapterprovider.NewModelSnapshotter(cache, f.conns, nil, f.build(t), nil).RunnableModelFamilies(context.Background())
		require.ErrorIs(t, err, provider.ErrSelectionPortsMissing)
	})
}

type faultyGet struct {
	provider.ConnectionStore
	err error
}

func (f faultyGet) Get(context.Context, string) (provider.Connection, error) {
	return provider.Connection{}, f.err
}

type fakePendingDefinitions struct {
	profiles []provider.Profile
	bundled  map[string]bool
	err      error
}

func (f fakePendingDefinitions) ReadPendingProfileDefinitions(context.Context) ([]provider.Profile, map[string]bool, error) {
	return f.profiles, f.bundled, f.err
}

func newReadinessReader(pending fakePendingDefinitions, store provider.ConnectionStore, stored ...provider.Profile) *adapterprovider.ProfileReadinessReader {
	bundled := []provider.Profile{{Alias: "bundled", FollowTarget: &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}}}
	return adapterprovider.NewProfileReadinessReader(adapterprovider.NewProfileCacheFromProfiles(stored...),
		pending, bundled, store, provider.NewExecutionGate())
}

// The family named in the finding comes from the best evidence available.
func TestProfileReadinessReader_PendingFamilyEvidence(t *testing.T) {
	store := newFakeConnectionStore()
	store.put(provider.Connection{Name: "or", Provider: "openrouter"}, "")
	pending := []provider.Profile{
		{Alias: "followed", Kind: provider.ProfileKindChat, FollowTarget: &provider.FollowTarget{Provider: "openai", Tier: "sol"}},
		{Alias: "modelled", Kind: provider.ProfileKindAgent, ConnectionRef: "or", Model: "deepseek/deepseek-v4.1-flash"},
		{Alias: "bundled", Kind: provider.ProfileKindChat},
		{Alias: "no-evidence", Kind: provider.ProfileKindChat, FollowTarget: &provider.FollowTarget{}},
	}
	got, err := newReadinessReader(fakePendingDefinitions{profiles: pending, bundled: map[string]bool{"bundled": true}}, store).
		ProfileReadiness(context.Background(), []string{"followed", "modelled", "bundled", "no-evidence", "undefined"})
	require.NoError(t, err)
	assert.Equal(t, map[string]workflow.ProfileReadiness{
		"followed":    {Kind: "chat", UnresolvedFamily: "openai"},
		"modelled":    {Kind: "agent", UnresolvedFamily: "deepseek"},
		"bundled":     {Kind: "chat", UnresolvedFamily: "anthropic"},
		"no-evidence": {Kind: "chat", UnresolvedFamily: "its configured vendor"},
	}, got, "an undefined alias has no entry, even beside a bundled list")
}

// A config-owned candidate for a bundled alias is not the bundled definition,
// so the bundled default's vendor says nothing about it.
func TestProfileReadinessReader_ConfigOverrideGetsNoBundledVendor(t *testing.T) {
	pending := fakePendingDefinitions{profiles: []provider.Profile{{Alias: "bundled", Kind: provider.ProfileKindChat, Model: "my-deployment"}}}
	got, err := newReadinessReader(pending, nil).ProfileReadiness(context.Background(), []string{"bundled"})
	require.NoError(t, err)
	assert.Equal(t, workflow.ProfileReadiness{Kind: "chat", UnresolvedFamily: "its configured vendor"}, got["bundled"])
}

func TestProfileReadinessReader_BundledListAloneDefinesNothing(t *testing.T) {
	got, err := newReadinessReader(fakePendingDefinitions{}, nil).ProfileReadiness(context.Background(), []string{"bundled"})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestProfileReadinessReader_StoredDefinitionWinsOverPending(t *testing.T) {
	pending := fakePendingDefinitions{profiles: []provider.Profile{{Alias: "both", Kind: provider.ProfileKindChat, ConnectionRef: "gone"}}}
	got, err := newReadinessReader(pending, newFakeConnectionStore(), provider.Profile{Alias: "both", Kind: provider.ProfileKindAgent}).
		ProfileReadiness(context.Background(), []string{"both"})
	require.NoError(t, err)
	assert.Equal(t, map[string]workflow.ProfileReadiness{"both": {Kind: "agent"}}, got)
}

func TestProfileReadinessReader_NilStoreMakesNamedConnectionsMissing(t *testing.T) {
	got, err := newReadinessReader(fakePendingDefinitions{}, nil, provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, ConnectionRef: "or"}).
		ProfileReadiness(context.Background(), []string{"a"})
	require.NoError(t, err)
	assert.Equal(t, workflow.ProfileReadiness{Kind: "chat", MissingConnection: "or"}, got["a"])
}

// A failing dependency is an error, never a diagnosis.
func TestProfileReadinessReader_DependencyFaults(t *testing.T) {
	boom := errors.New("down")
	routed := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, ConnectionRef: "or"}

	t.Run("journal", func(t *testing.T) {
		got, err := newReadinessReader(fakePendingDefinitions{err: boom}, nil, routed).ProfileReadiness(context.Background(), []string{"a"})
		require.ErrorIs(t, err, boom)
		assert.Nil(t, got)
	})
	t.Run("connection store", func(t *testing.T) {
		got, err := newReadinessReader(fakePendingDefinitions{}, faultyGet{ConnectionStore: newFakeConnectionStore(), err: boom}, routed).
			ProfileReadiness(context.Background(), []string{"a"})
		require.ErrorIs(t, err, boom)
		assert.Nil(t, got)
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := newReadinessReader(fakePendingDefinitions{}, newFakeConnectionStore(), routed).ProfileReadiness(ctx, []string{"a"})
		require.ErrorIs(t, err, context.Canceled)
	})
}

// A route dependency that cancels the lease or fails with a cancellation or
// inventory error must not make the runnable family set silently smaller.
type fixedRouteSource struct {
	err    error
	cancel context.CancelFunc
}

func (s fixedRouteSource) VersionRequestsForWorkflow(context.Context, provider.Profile, *workflow.Workflow) ([]modelidentity.VersionRequest, error) {
	if s.cancel != nil {
		s.cancel()
	}
	return nil, s.err
}

func TestSnapshotRunnableModelFamilies_RouteSourceFaults(t *testing.T) {
	profile := provider.Profile{Alias: "a", Kind: provider.ProfileKindChat, Model: "claude-opus-4-1"}
	for _, tc := range []struct {
		name    string
		err     error
		wantErr error
	}{
		{"inventory incomplete", fmt.Errorf("%w: boom", modelcatalog.ErrInventoryIncomplete), modelcatalog.ErrInventoryIncomplete},
		{"cancelled route error", context.Canceled, context.Canceled},
		{"deadline route error", context.DeadlineExceeded, context.DeadlineExceeded},
		{"missing connection during inventory", fmt.Errorf("%w: %w", modelcatalog.ErrInventoryIncomplete, provider.ErrConnectionNotFound), nil},
		{"unroutable route", errors.New("no route"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := adapterprovider.NewProfileCacheFromProfiles(profile)
			snap := adapterprovider.NewModelSnapshotter(cache, nil, modelidentity.NewVersionResolver(), fixedRouteSource{err: tc.err}, nil)
			got, err := snap.RunnableModelFamilies(context.Background())
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []modelidentity.Family{}, got)
		})
	}

	t.Run("cancelled during route read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cache := adapterprovider.NewProfileCacheFromProfiles(profile)
		snap := adapterprovider.NewModelSnapshotter(cache, nil, modelidentity.NewVersionResolver(), fixedRouteSource{cancel: cancel, err: errors.New("unused")}, nil)
		got, err := snap.RunnableModelFamilies(ctx)
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, got)
	})
}

func TestProfileCache_SnapshotAllReturnsClones(t *testing.T) {
	cache := adapterprovider.NewProfileCacheFromProfiles(
		provider.Profile{Alias: "a", Kind: provider.ProfileKindAgent, Model: "claude-opus-4-1", AllowedTools: []string{"Read"}, FollowTarget: &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}},
		provider.Profile{Alias: "b", Kind: provider.ProfileKindChat, Model: "deepseek/deepseek-v4.1-flash"},
	)
	got := cache.SnapshotAll()
	require.Len(t, got, 2)
	for i := range got {
		if got[i].Alias != "a" {
			continue
		}
		got[i].AllowedTools[0] = "Bash"
		got[i].FollowTarget.Provider = "openai"
		got[i].Model = "mutated"
	}
	again := cache.SnapshotAll()
	require.Len(t, again, 2)
	for _, p := range again {
		if p.Alias == "a" {
			assert.Equal(t, []string{"Read"}, p.AllowedTools)
			assert.Equal(t, &provider.FollowTarget{Provider: "anthropic", Tier: "opus"}, p.FollowTarget)
			assert.Equal(t, "claude-opus-4-1", p.Model)
		}
	}
	empty := adapterprovider.NewProfileCacheFromProfiles().SnapshotAll()
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

func TestProfileReadinessReader_RejectsNilDependencies(t *testing.T) {
	cache := adapterprovider.NewProfileCacheFromProfiles()
	gate := provider.NewExecutionGate()
	assert.Panics(t, func() {
		adapterprovider.NewProfileReadinessReader(nil, fakePendingDefinitions{}, nil, nil, gate)
	})
	assert.Panics(t, func() {
		adapterprovider.NewProfileReadinessReader(cache, nil, nil, nil, gate)
	})
	assert.Panics(t, func() {
		adapterprovider.NewProfileReadinessReader(cache, fakePendingDefinitions{}, nil, nil, nil)
	})
}

func TestProfileReadinessReader_PendingMissingConnectionBeatsFamilyEvidence(t *testing.T) {
	pending := []provider.Profile{
		{Alias: "p", Kind: provider.ProfileKindAgent, ConnectionRef: "gone", FollowTarget: &provider.FollowTarget{Provider: "openai", Tier: "sol"}},
	}
	got, err := newReadinessReader(fakePendingDefinitions{profiles: pending}, newFakeConnectionStore()).
		ProfileReadiness(context.Background(), []string{"p", "p", ""})
	require.NoError(t, err)
	assert.Equal(t, map[string]workflow.ProfileReadiness{
		"p": {Kind: "agent", MissingConnection: "gone"},
	}, got, "a missing named connection takes precedence over unresolved-family evidence; empty aliases are ignored")
}
