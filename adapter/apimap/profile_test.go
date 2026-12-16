package apimap_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
)

func TestProfile_EmptySelectionModeReadsPinned(t *testing.T) {
	got := apimap.Profile(provider.Profile{Alias: "a-chat", Kind: provider.ProfileKindChat, Revision: 3})
	assert.Equal(t, "pinned", got.SelectionMode)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"alias":"a-chat","selectionMode":"pinned","revision":3,"kind":"chat"}`, string(b))
}

func TestProfile_AllFieldsAreCamelCase(t *testing.T) {
	got := apimap.Profile(provider.Profile{
		Alias:         "follow",
		SelectionMode: provider.SelectionFollowing,
		FollowTarget:  &provider.FollowTarget{Provider: "openrouter", Tier: "flash"},
		Revision:      7,
		Kind:          provider.ProfileKindAgent,
		ConnectionRef: "conn",
		Model:         "deepseek/deepseek-v4-flash",
		Backend:       "codex",
		AllowedTools:  []string{"Read", "Edit"},
		ContextWindow: provider.Context1M,
		Effort:        provider.EffortHigh,
	})
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"alias":"follow","selectionMode":"following","followTarget":{"provider":"openrouter","tier":"flash"},
		"revision":7,"kind":"agent","connectionRef":"conn","model":"deepseek/deepseek-v4-flash","backend":"codex",
		"allowedTools":["Read","Edit"],"contextWindow":"1m","effort":"high"}`, string(b))
}

func TestProfiles_NilIsEmptyArray(t *testing.T) {
	got := apimap.Profiles(nil)
	require.NotNil(t, got)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, `[]`, string(b))
}

func TestProfileMutation_EchoesStatusProfileAndEffective(t *testing.T) {
	got := apimap.ProfileMutation("created",
		provider.Profile{Alias: "p", Kind: provider.ProfileKindChat, Revision: 1, ContextWindow: provider.Context1M},
		provider.Effective{ContextWindow: provider.Context200K, Effort: provider.EffortDefault})
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"status":"created","profile":{"alias":"p","selectionMode":"pinned","revision":1,"kind":"chat","contextWindow":"1m"},
		"effective":{"contextWindow":"200k","effort":"default"}}`, string(b))
}

func TestCapabilityRules_NilHandlingMatchesMCP(t *testing.T) {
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
		"pi":    {Backend: "pi", ModelOverrides: map[string]provider.ModelCapability{}},
	})
	b, err := json.Marshal(apimap.CapabilityRules(rules))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"claude-code":{"backend":"claude-code","contextTiers":["default","1m"],"effortLevels":["default","high"],
			"modelOverrides":{"claude-opus-4-1":{"effortFloor":{"max":"high"}}}},
		"codex":{"backend":"codex","effortLevels":["default","low"]},
		"pi":{"backend":"pi"}}`, string(b))
}

func TestCapabilityRules_EmptyRulesetIsEmptyObject(t *testing.T) {
	b, err := json.Marshal(apimap.CapabilityRules(provider.CapabilityRules{}))
	require.NoError(t, err)
	assert.Equal(t, `{}`, string(b))
}
