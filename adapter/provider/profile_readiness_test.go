package provider_test

import (
	"context"
	"errors"
	"testing"

	adapterprovider "github.com/arbitron/arbitron/adapter/provider"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePendingDefinitions struct {
	profiles []provider.Profile
	err      error
}

func (f fakePendingDefinitions) ReadPendingProfileDefinitions(context.Context) ([]provider.Profile, error) {
	return f.profiles, f.err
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
	got, err := newReadinessReader(fakePendingDefinitions{profiles: pending}, store).
		ProfileReadiness(context.Background(), []string{"followed", "modelled", "bundled", "no-evidence", "undefined"})
	require.NoError(t, err)
	assert.Equal(t, map[string]workflow.ProfileReadiness{
		"followed":    {Kind: "chat", UnresolvedFamily: "openai"},
		"modelled":    {Kind: "agent", UnresolvedFamily: "deepseek"},
		"bundled":     {Kind: "chat", UnresolvedFamily: "anthropic"},
		"no-evidence": {Kind: "chat", UnresolvedFamily: "its configured vendor"},
	}, got, "an undefined alias has no entry, even beside a bundled list")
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
