# commit-review model roles

`workflow.json` routes the `reviewer` input to one review node per family. Both
nodes share `commit-review.md` and differ only in the bundled default role they
run on. A fresh install seeds these roles, so there is nothing to create.

The caller must pick the family opposite the commit's author: `judge` (the
default) for an Anthropic author, `reviewer` for an OpenAI one.

| alias | kind | backend | model | used by | reviewer value |
|-------|------|---------|-------|---------|----------------|
| judge | agent | codex | gpt-6.2-sol | review-gpt-sol | judge (default) |
| reviewer | agent | (inherit) | claude-sonnet-5-5 | review-opus | reviewer |

`arb profile list` shows the roles as stored on your server.

The roles follow a tier: `judge` follows OpenAI Sol and `reviewer` follows
Anthropic Sonnet. The models above are examples of those tiers, not pins.
`(inherit)` takes the deployment's `llm.defaultagentbackend`.

A node's `model_profile` is not templated, so a new reviewer means a new
`review-<name>` node, a new branch on `route`, and a new value in
`scripts/unknown-reviewer.sh`.

## Prerequisites

Log in to the harnesses on the server: Claude Code (`claude`) and Codex
(`codex login`). The reviewer also needs `gh` on PATH and an authenticated `gh`
login; it never needs a checkout.
