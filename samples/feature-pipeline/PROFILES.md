# feature-pipeline model profiles

This parent workflow has **no model nodes**. It runs only scripts, transforms,
conditionals and awaited `spawn_workflow` nodes. Every spawn maps all of its
child's inputs explicitly, so no LLM prepares inputs and no spawn needs a
`model_profile`.

Every model call happens inside a child stage. Each child runs on bundled
default roles; its role table and doer/judge pairings are in its own file:

| stage | child workflow | profiles |
|-------|----------------|----------|
| ideate | `ideate` | [`../ideate/PROFILES.md`](../ideate/PROFILES.md) |
| spec | `spec` | [`../spec/PROFILES.md`](../spec/PROFILES.md) |
| design | `design` | [`../design/PROFILES.md`](../design/PROFILES.md) |
| plan | `plan` | [`../plan/PROFILES.md`](../plan/PROFILES.md) |
| implement | `implement` | [`../implement/PROFILES.md`](../implement/PROFILES.md) |
| harden | `harden` | [`../harden/PROFILES.md`](../harden/PROFILES.md) |
| refine | `ralph-loop` | [`../ralph-loop/PROFILES.md`](../ralph-loop/PROFILES.md) |
| review | `pr-review` | [`../pr-review/PROFILES.md`](../pr-review/PROFILES.md) |

A fresh install creates the bundled roles at startup, so no profile has to be
created by hand. Before the first run, log in the harnesses the children use:
Claude Code (`claude`) for the Anthropic roles and Codex (`codex login`) for
the OpenAI judge roles. Each child's file lists its own prerequisites.

- **Following vs pinned** is an admin profile property. A following profile
  tracks its model family's newest release; a pinned one stays on its model id.
- **Each child run pins its models when it is spawned.** A stage started by
  this pipeline keeps the models it resolved at spawn time, so a profile edit
  reaches the next stage the pipeline spawns, not one already running.
