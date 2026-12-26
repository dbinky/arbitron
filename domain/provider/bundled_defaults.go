package provider

// BundledDefaults returns the bundled default profiles, in a fixed order. They
// are the profiles a fresh install offers once per alias at startup, and the
// list replaces the generic defaults that once shipped in the config file
// (decisions 0068, 0070, 0071, 0073, 0124).
//
// Every entry follows a tier rather than pinning a model (Anthropic for all but
// the two judges, which follow openai/sol on the Codex backend): SeedBatch
// resolves it to the newest eligible model of that tier, so a fresh install
// starts on a current model without a config edit. An empty Effort or
// ContextWindow leaves that axis at the backend's default. An empty Backend on
// an agent inherits the deployment's llm.defaultagentbackend; only the aliases
// that follow an Anthropic model pin claude-code (and the judges pin codex), so a deployment that chooses
// another backend is never bypassed by an inheriting alias.
//
// The aliases, kinds, tiers, efforts and tools are the slice's contract
// (docs/slices/METHOD-S1-default-profiles.md and
// docs/slices/METHOD-S5-second-family-defaults.md). BundledDefaults returns a fresh
// slice on every call, with fresh nested fields, so a caller may modify what it
// gets back without disturbing a later call.
func BundledDefaults() []Profile {
	return []Profile{
		{Alias: "default-chat", Kind: ProfileKindChat, SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "sonnet"}},
		{Alias: "default-agent", Kind: ProfileKindAgent, SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "sonnet"}},
		{Alias: "assessor", Kind: ProfileKindChat, SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "sonnet"}},
		{Alias: "interviewer", Kind: ProfileKindAgent, SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "opus"},
			Effort:       EffortHigh,
			AllowedTools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
		{Alias: "planner", Kind: ProfileKindAgent, Backend: "claude-code", SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "opus"},
			Effort:       EffortHigh,
			AllowedTools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
		{Alias: "reviewer", Kind: ProfileKindAgent, SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
			AllowedTools: []string{"Read", "Grep", "Glob", "Bash(gh:*)", "Bash(git:*)"}},
		{Alias: "coder", Kind: ProfileKindAgent, Backend: "claude-code", SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
			AllowedTools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}},
		{Alias: "rescue", Kind: ProfileKindAgent, Backend: "claude-code", SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "opus"},
			Effort:       EffortMedium,
			AllowedTools: []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"}},
		{Alias: "toil", Kind: ProfileKindAgent, Backend: "claude-code", SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "anthropic", Tier: "haiku"},
			AllowedTools: []string{"Read", "Edit", "Grep", "Glob", "Bash"}},
		{Alias: "judge", Kind: ProfileKindAgent, Backend: "codex", SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "openai", Tier: "sol"},
			Effort:       EffortHigh,
			AllowedTools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
		{Alias: "second-judge", Kind: ProfileKindAgent, Backend: "codex", SelectionMode: SelectionFollowing,
			FollowTarget: &FollowTarget{Provider: "openai", Tier: "sol"},
			Effort:       EffortMedium,
			AllowedTools: []string{"Read", "Write", "Grep", "Glob", "Bash"}},
	}
}
