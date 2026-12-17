---
slice: METHOD-P3-ideate-skill
title: The plugin's ideate skill turns a brainstorm into an idea doc and a one-epic goal
root_test: tests/arb/plugin-skill-ideate.bats:the ideate skill file loads and names the shared idea doc template and the goal handoff
entry_point: plugin/skills/ideate/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [plugin/skills/ideate/, tests/arb/plugin-skill-ideate.bats, docs/slices/METHOD-P3-ideate-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P3-ideate-skill

The idea doc (§4.2) defines `ideate`, the front door for one feature in an
existing product. It brainstorms with the owner in the REPL. On "make it
happen" it writes the idea doc in the one format the bundled ideate
workflow also uses (§5.3): the shared skeleton
`samples/_lib/idea-doc-skeleton.md`, whose sections are Why this exists,
What exists today (grounding, with `file:line`), The idea, Proposal, Design
tensions and gotchas, Decisions locked, Non-goals (for now), Open questions
(the skeleton asks who or what could settle each one), Suggested sequencing
and the related appendix. The skill links the skeleton rather than copying
it, so the two never drift. On top of the shared format it adds one
requirement from the idea doc's §4.2: each open question also carries a
default.

It then hands the goal over the way the `goal` skill does (METHOD-P1): it
prints the line "Type this as your goal statement:" and, after it, a goal
whose unit is one epic. A skill cannot start `/goal` itself, a built-in
command, so the owner types or pastes it, ideally in a fresh orchestrator
session. To brainstorm through the bundled ideate workflow instead, it names
`arb workflow list` to find it; that workflow is interactive too (its `jam`
step is an `interactive_agent` that writes the idea only when the owner asks
and waits for the owner to end the session), and it writes the same
skeleton.

It checks as it goes whether the work has outgrown `ideate`, using §4.2's
line. Use `charter` instead when there is no existing product record to answer
questions from, when the work needs more than one shippable increment, or when
the orchestrator would face taste or product-rule questions over weeks. When
any of these holds, it offers to switch to `charter`.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/ideate/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist.
This slice runs only after the 0120 gate change is merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-ideate.bats:the ideate skill file loads and names the shared idea doc template and the goal handoff`
  in a new file `tests/arb/plugin-skill-ideate.bats`, which `load`s `plugin_skill` and `cd`s to the
  repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the ideate skill file loads and names the shared idea doc template and the goal handoff" {` runs `[ -f plugin/skills/ideate/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/ideate/SKILL.md`, and then
  requires `skill_front_matter "$f" name` to print `ideate` and the
  description to mention one feature in an existing product; calls
  `assert_links "$f" samples/_lib/idea-doc-skeleton.md`; `assert_has` for
  `arb workflow list`, `one epic`, the skill name `charter` and the `goal`
  skill; `assert_has` for the three switch conditions (`no existing product
  record`, `more than one shippable increment`, `taste or product-rule
  questions`); requires the exact line `Type this as your goal statement:`
  to be followed, before the end of the file, by a fenced block (the goal
  template) that names one epic;
  and `assert_no_mcp_tool "$f"`.
- [ ] Run `bats tests/arb/plugin-skill-ideate.bats` and confirm the root test fails.

## Task 2: Write the skill

- [ ] Write `plugin/skills/ideate/SKILL.md`: when to use it; how to brainstorm
  (grounded in the repository, one question at a time, no plan until the
  owner says "make it happen"); the idea doc, written from the shared
  skeleton `samples/_lib/idea-doc-skeleton.md` (linked, not copied) to
  `docs/ideas/<slug>.md`; the three switch conditions and the offer to switch
  to `charter`; and the handoff, built with the `goal` skill: the exact line
  `Type this as your goal statement:` followed by the one-epic goal in a
  fenced block, as the last thing the skill prints.
- [ ] Run `bats tests/arb/plugin-skill-ideate.bats` and `go test ./samples/ -count=1`; both pass.
