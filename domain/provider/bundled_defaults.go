package provider

// BundledDefaults returns the bundled default profiles (Arbitron Method §9
// step 3), in a fixed order. Every entry follows an Anthropic tier, so the
// alias resolves to the newest eligible base model of that tier at creation;
// no entry pins a model or names a connection, and an empty Effort or
// ContextWindow leaves that axis at its default. An empty Backend on an agent
// profile inherits the deployment's llm.defaultagentbackend; only the
// entries that follow Anthropic models from a CLI harness pin claude-code.
//
// The bundled list is offered once per alias at startup through the
// pending-seed journal: an alias that already has a profile, or that
// config.yaml defines, wins, and a deleted default stays deleted. The second
// model family's defaults, judge among them, ship in a later release
// (decisions 0068-0072).
//
// The returned slice is fresh on every call: callers may modify or append to
// it without affecting later calls.
func BundledDefaults() []Profile {
	return []Profile{
		{
			Alias:         "default-chat",
			Kind:          ProfileKindChat,
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		},
		{
			Alias:         "default-agent",
			Kind:          ProfileKindAgent,
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		},
		{
			Alias:         "assessor",
			Kind:          ProfileKindChat,
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
		},
		{
			Alias:         "interviewer",
			Kind:          ProfileKindAgent,
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "opus"},
			Effort:        EffortHigh,
			AllowedTools:  []string{"Read", "Write", "Grep", "Glob", "Bash"},
		},
		{
			Alias:         "planner",
			Kind:          ProfileKindAgent,
			Backend:       "claude-code",
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "opus"},
			Effort:        EffortHigh,
			AllowedTools:  []string{"Read", "Write", "Grep", "Glob", "Bash"},
		},
		{
			Alias:         "reviewer",
			Kind:          ProfileKindAgent,
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
			AllowedTools:  []string{"Read", "Grep", "Glob", "Bash(gh:*)", "Bash(git:*)"},
		},
		{
			Alias:         "coder",
			Kind:          ProfileKindAgent,
			Backend:       "claude-code",
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "sonnet"},
			AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
		},
		{
			Alias:         "rescue",
			Kind:          ProfileKindAgent,
			Backend:       "claude-code",
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "opus"},
			Effort:        EffortMedium,
			AllowedTools:  []string{"Read", "Write", "Edit", "Grep", "Glob", "Bash"},
		},
		{
			Alias:         "toil",
			Kind:          ProfileKindAgent,
			Backend:       "claude-code",
			SelectionMode: SelectionFollowing,
			FollowTarget:  &FollowTarget{Provider: "anthropic", Tier: "haiku"},
			AllowedTools:  []string{"Read", "Edit", "Grep", "Glob", "Bash"},
		},
	}
}
