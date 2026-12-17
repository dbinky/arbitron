package provider_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
)

// bundledCatalogSource proves every bundled default the way the real catalog
// path would: a newest candidate per follow target, route requests from the
// prospective profile and a complete selection proof.
type bundledCatalogSource struct{}

func bundledProof(model string) provider.EligibleCandidate {
	return provider.EligibleCandidate{
		Model:         model,
		CanonicalID:    "anthropic/" + model,
		PathRevision:   "bundled-default-path",
		ExecutionRevision: provider.ExecutionRevision{
			ID: "bundled-default-path", PolicyRevision: 1,
		},
	}
}

func (bundledCatalogSource) Newest(_ context.Context, p provider.Profile) (provider.EligibleCandidate, error) {
	model := "claude-sonnet-5-5"
	if p.FollowTarget != nil {
		switch p.FollowTarget.Tier {
		case "opus":
			model = "claude-opus-5-5"
		case "haiku":
			model = "claude-haiku-4-5"
		}
	}
	return bundledProof(model), nil
}

func (bundledCatalogSource) ValidateStart(_ context.Context, p provider.Profile) (provider.EligibleCandidate, error) {
	return bundledProof(p.Model), nil
}

func (bundledCatalogSource) VersionRequests(_ context.Context, p provider.Profile) ([]provider.VersionRequest, error) {
	return []provider.VersionRequest{provider.VersionRequestFor(p, "")}, nil
}

func (bundledCatalogSource) RevalidateStart(context.Context, provider.Profile, provider.EligibleCandidate) error {
	return nil
}

var _ provider.EligibleCandidateSource = bundledCatalogSource{}

// bundledWantRow is one row of the bundled-defaults contract
// (docs/slices/METHOD-S1-default-profiles.md): alias, kind, backend, follow
// target, effort and allowed tools, in the contract's fixed order. An empty
// effort means the profile leaves that axis at its default.
type bundledWantRow struct {
	alias   string
	kind    provider.ProfileKind
	backend string
	target  *provider.FollowTarget
	effort  provider.Effort
	tools   []string
}

var bundledWantRows = []bundledWantRow{
	{alias: "default-chat", kind: provider.ProfileKindChat,
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}},
	{alias: "default-agent", kind: provider.ProfileKindAgent,
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}},
	{alias: "assessor", kind: provider.ProfileKindChat,
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"}},
	{alias: "interviewer", kind: provider.ProfileKindAgent,
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		effort: provider.EffortHigh,
		tools:  []string{"Read", "Write", "Grep", "Glob", "Bash"}},
	{alias: "planner", kind: provider.ProfileKindAgent, backend: "claude-code",
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		effort: provider.EffortHigh,
		tools:  []string{"Read", "Write", "Grep", "Glob", "Bash"}},
	{alias: "reviewer", kind: provider.ProfileKindAgent,
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		tools:  []string{"Read", "Grep", "Glob", "Bash(gh:*)", "Bash(git:*)"}},
	{alias: "coder", kind: provider.ProfileKindAgent, backend: "claude-code",
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		tools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}},
	{alias: "rescue", kind: provider.ProfileKindAgent, backend: "claude-code",
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "opus"},
		effort: provider.EffortMedium,
		tools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}},
	{alias: "toil", kind: provider.ProfileKindAgent, backend: "claude-code",
		target: &provider.FollowTarget{Provider: "anthropic", Tier: "haiku"},
		tools:  []string{"Read", "Edit", "Grep", "Glob", "Bash"}},
}

func TestBundledDefaults_Shape(t *testing.T) {
	defaults := provider.BundledDefaults()
	require.NotEmpty(t, defaults, "the bundled list must not be empty")

	// Aliases are unique.
	seen := make(map[string]bool, len(defaults))
	for _, p := range defaults {
		require.Falsef(t, seen[p.Alias], "duplicate bundled alias %q", p.Alias)
		seen[p.Alias] = true
	}

	// Every entry is a following selection with a non-empty provider and tier,
	// no model and no connection, and passes ValidateSelection.
	ctx := context.Background()
	for _, p := range defaults {
		require.Equal(t, provider.SelectionFollowing, p.SelectionMode, "%s selection mode", p.Alias)
		require.NotNil(t, p.FollowTarget, "%s requires a follow target", p.Alias)
		require.NotEmpty(t, p.FollowTarget.Provider, "%s follow provider", p.Alias)
		require.NotEmpty(t, p.FollowTarget.Tier, "%s follow tier", p.Alias)
		require.Empty(t, p.Model, "%s must not pin a model", p.Alias)
		require.Empty(t, p.ConnectionRef, "%s must not name a connection", p.Alias)
		_, err := provider.ValidateSelection(ctx, p.Clone(), modelidentity.NewVersionResolver(), bundledCatalogSource{}, nil)
		require.NoErrorf(t, err, "bundled default %s does not validate", p.Alias)
	}

	// The aliases are exactly the contract's rows, in their order, with their
	// kinds, backends, tiers, efforts and tools. Every entry's ContextWindow
	// is empty, asserted per alias against that fixed expectation.
	require.Len(t, defaults, len(bundledWantRows))
	for i, want := range bundledWantRows {
		got := defaults[i]
		require.Equal(t, want.alias, got.Alias, "bundled row %d alias", i)
		assert.Equal(t, want.kind, got.Kind, "%s kind", want.alias)
		assert.Equal(t, want.backend, got.Backend, "%s backend", want.alias)
		assert.Equal(t, want.target, got.FollowTarget, "%s follow target", want.alias)
		assert.Equal(t, want.effort, got.Effort, "%s effort", want.alias)
		assert.Equal(t, want.tools, got.AllowedTools, "%s allowed tools", want.alias)
		assert.Empty(t, got.ContextWindow, "%s context window", want.alias)
	}

	// A fresh slice each call: callers may modify the result without
	// affecting later calls.
	mutated := provider.BundledDefaults()
	mutated[0] = provider.Profile{Alias: "mutated"}
	mutated = append(mutated, provider.Profile{Alias: "extra"})
	again := provider.BundledDefaults()
	require.Equal(t, bundledWantRows[0].alias, again[0].Alias, "first bundled alias changed after another caller mutated its slice")
	require.Len(t, again, len(bundledWantRows), "the bundled list grew after another caller appended to its slice")
}
