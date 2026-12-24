package provider_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
)

// bundledDefaultWant is one row of the bundled-list contract: the alias, kind,
// backend, followed tier, effort and tool allowlist it must carry. It is an
// independent, fixed expectation written down here; it is never derived from
// BundledDefaults() itself, so a change to the bundled list fails the test
// rather than silently moving the goalposts.
type bundledDefaultWant struct {
	alias   string
	kind    provider.ProfileKind
	backend string
	vendor  string
	tier    string
	effort  provider.Effort
	tools   []string
}

// bundledDefaultsWant is the contract table in its fixed order. The contract's
// Context column is empty for every alias, so every entry leaves the
// context axis at its default; the per-entry check below asserts that against
// this fixed expectation rather than against another BundledDefaults() call.
var bundledDefaultsWant = []bundledDefaultWant{
	{alias: "default-chat", kind: provider.ProfileKindChat, vendor: "anthropic", tier: "sonnet"},
	{alias: "default-agent", kind: provider.ProfileKindAgent, vendor: "anthropic", tier: "sonnet"},
	{alias: "assessor", kind: provider.ProfileKindChat, vendor: "anthropic", tier: "sonnet"},
	{alias: "interviewer", kind: provider.ProfileKindAgent, vendor: "anthropic", tier: "opus", effort: provider.EffortHigh,
		tools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
	{alias: "planner", kind: provider.ProfileKindAgent, backend: "claude-code", vendor: "anthropic", tier: "opus", effort: provider.EffortHigh,
		tools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
	{alias: "reviewer", kind: provider.ProfileKindAgent, vendor: "anthropic", tier: "sonnet",
		tools: []string{"Read", "Grep", "Glob", "Bash(gh:*)", "Bash(git:*)"}},
	{alias: "coder", kind: provider.ProfileKindAgent, backend: "claude-code", vendor: "anthropic", tier: "sonnet",
		tools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}},
	{alias: "rescue", kind: provider.ProfileKindAgent, backend: "claude-code", vendor: "anthropic", tier: "opus", effort: provider.EffortMedium,
		tools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}},
	{alias: "toil", kind: provider.ProfileKindAgent, backend: "claude-code", vendor: "anthropic", tier: "haiku",
		tools: []string{"Read", "Edit", "Grep", "Glob", "Bash"}},
	{alias: "judge", kind: provider.ProfileKindAgent, backend: "codex", vendor: "openai", tier: "sol", effort: provider.EffortHigh,
		tools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
	{alias: "second-judge", kind: provider.ProfileKindAgent, backend: "codex", vendor: "openai", tier: "sol", effort: provider.EffortMedium,
		tools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
}

// bundledSelectionSource is the minimal candidate source ValidateSelection
// needs: it proves a following profile against one fixed, well-formed catalog
// candidate and rejects an incomplete prospective profile, so a bundled entry
// that forgot its kind, target or backend fails instead of passing vacuously.
type bundledSelectionSource struct{}

func (bundledSelectionSource) check(p provider.Profile) error {
	if p.FollowTarget == nil || p.Kind == "" || p.FollowTarget.Provider == "" || p.FollowTarget.Tier == "" {
		return assert.AnError
	}
	return nil
}

func (s bundledSelectionSource) Newest(_ context.Context, p provider.Profile) (provider.EligibleCandidate, error) {
	if err := s.check(p); err != nil {
		return provider.EligibleCandidate{}, err
	}
	candidate := selectionProof()
	candidate.Model = "claude-sonnet-4-6"
	if p.FollowTarget.Provider == "openai" {
		candidate.Model = "gpt-6.2-sol"
		candidate.CanonicalID = "openai/gpt-6.2-sol"
	}
	return candidate, nil
}

func (s bundledSelectionSource) ValidateStart(_ context.Context, p provider.Profile) (provider.EligibleCandidate, error) {
	if err := s.check(p); err != nil {
		return provider.EligibleCandidate{}, err
	}
	if p.Model == "" || p.ConnectionRef != "" {
		return provider.EligibleCandidate{}, assert.AnError
	}
	candidate := selectionProof()
	candidate.Model, candidate.CanonicalID = p.Model, p.Model
	return candidate, nil
}

func (s bundledSelectionSource) RevalidateStart(_ context.Context, _ provider.Profile, _ provider.EligibleCandidate) error {
	return nil
}

func (s bundledSelectionSource) VersionRequests(_ context.Context, p provider.Profile) ([]provider.VersionRequest, error) {
	if err := s.check(p); err != nil {
		return nil, err
	}
	return []provider.VersionRequest{provider.VersionRequestFor(p, "")}, nil
}

// TestBundledDefaults_Shape pins the bundled list to the slice's contract: the
// eleven aliases in their fixed order, each following its contract family's
// tier with no
// model and no connection, each passable to ValidateSelection, and each leaving
// the context axis at its default.
func TestBundledDefaults_Shape(t *testing.T) {
	got := provider.BundledDefaults()

	seen := make(map[string]bool, len(got))
	for _, p := range got {
		require.False(t, seen[p.Alias], "alias %q appears more than once", p.Alias)
		seen[p.Alias] = true
	}

	require.Len(t, got, len(bundledDefaultsWant), "the bundled list is exactly the contract's rows")
	for i, want := range bundledDefaultsWant {
		p := got[i]
		require.Equal(t, want.alias, p.Alias, "row %d keeps the contract's order", i)
		assert.Equal(t, provider.SelectionFollowing, p.SelectionMode, "%s follows a tier", want.alias)
		require.NotNil(t, p.FollowTarget, "%s has a follow target", want.alias)
		assert.Equal(t, want.vendor, p.FollowTarget.Provider, "%s follows its contract family", want.alias)
		assert.Equal(t, want.tier, p.FollowTarget.Tier, "%s follows its contract tier", want.alias)
		assert.Equal(t, want.kind, p.Kind, "%s keeps its contract kind", want.alias)
		assert.Equal(t, want.backend, p.Backend, "%s pins only the backend its contract names", want.alias)
		assert.Empty(t, p.Model, "%s carries no model; the tier decides it", want.alias)
		assert.Empty(t, p.ConnectionRef, "%s carries no connection", want.alias)
		assert.Equal(t, want.effort, p.Effort, "%s keeps its contract effort", want.alias)
		assert.Equal(t, provider.ContextWindow(""), p.ContextWindow, "%s leaves the context axis at its default", want.alias)
		assert.Equal(t, want.tools, p.AllowedTools, "%s keeps its contract tool allowlist", want.alias)

		prepared, err := provider.ValidateSelection(context.Background(), p, modelidentity.NewVersionResolver(), bundledSelectionSource{}, nil)
		require.NoError(t, err, "%s passes ValidateSelection", want.alias)
		assert.Equal(t, p.Alias, prepared.Profile.Alias, "%s survives preparation under its own alias", want.alias)
	}

	// A caller may modify the list it gets back: a later call returns the
	// contract's values again, nested fields included.
	got[0].Alias = "mutated"
	got[3].FollowTarget.Tier = "mutated"
	got[3].AllowedTools[0] = "mutated"
	fresh := provider.BundledDefaults()
	assert.Equal(t, bundledDefaultsWant[0].alias, fresh[0].Alias, "a later call returns a fresh list")
	assert.Equal(t, bundledDefaultsWant[3].tier, fresh[3].FollowTarget.Tier, "a later call returns a fresh follow target")
	assert.Equal(t, bundledDefaultsWant[3].tools, fresh[3].AllowedTools, "a later call returns a fresh tool list")
}

// The two judges carry equal tool lists and follow targets; editing one must
// not reach the other.
func TestBundledDefaults_JudgesShareNoNestedState(t *testing.T) {
	byAlias := map[string]provider.Profile{}
	for _, p := range provider.BundledDefaults() {
		byAlias[p.Alias] = p
	}
	judge, second := byAlias["judge"], byAlias["second-judge"]
	require.NotNil(t, judge.FollowTarget)
	require.NotNil(t, second.FollowTarget)
	require.NotEmpty(t, judge.AllowedTools)

	judge.FollowTarget.Tier = "mutated"
	judge.AllowedTools[0] = "mutated"
	assert.Equal(t, "sol", second.FollowTarget.Tier)
	assert.Equal(t, "Read", second.AllowedTools[0])
}
