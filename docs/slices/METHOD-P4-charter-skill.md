---
slice: METHOD-P4-charter-skill
title: The plugin's charter skill builds a charter tree and a whole-charter goal
root_test: tests/arb/plugin-skill-charter.bats:the charter skill file loads and names the four document kinds the precedence and the goal handoff
entry_point: plugin/skills/charter/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [plugin/skills/charter/, tests/arb/plugin-skill-charter.bats, docs/slices/METHOD-P4-charter-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P4-charter-skill

The idea doc (§4.2) defines `charter`, the front door for a new product or an
initiative of several shippable increments. It builds a charter tree, which
lets the orchestrator answer product questions on the owner's behalf for weeks
without inventing anything:

- the charter: one page with the pitch, why it exists and what success means,
  goals, non-goals and anti-goals, the MVP narrative and checklist, the
  increments table, and open product questions, each with who decides,
  needed-by and a default;
- one doc per increment: outcome, a Done-when list the owner can check, what
  it adds per phase, what is not in it (and where each deferred thing lands),
  and an ordered cut list;
- one doc per phase: the behaviour in plain rules, system detail, Done when, a
  cut line, and open questions with defaults;
- a methodology doc for the project, separate from the product record: it
  defers to the shared method (`docs/method/`) and adds the project's
  extension points (`docs/method/extensions.md`).

Precedence: for product questions the charter beats the increment docs, which
beat the phase docs. The methodology doc governs process. Decision records are
history, and their outcomes are written into the product docs as plain rules.
The skill ends the way `goal` does (METHOD-P1): it prints the line "Type this
as your goal statement:" and, after it, a goal whose unit is the whole
charter: each phase becomes an epic, and the increments land in order. To
check runs while the charter is built out, it names `arb instance list`.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/charter/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist.
This slice runs only after the 0120 gate change is merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-charter.bats:the charter skill file loads and names the four document kinds the precedence and the goal handoff`
  in a new file `tests/arb/plugin-skill-charter.bats`, which `load`s `plugin_skill` and `cd`s to the
  repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the charter skill file loads and names the four document kinds the precedence and the goal handoff" {` runs `[ -f plugin/skills/charter/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/charter/SKILL.md`, and then
  requires `skill_front_matter "$f" name` to print `charter` and the
  description to mention a new product or several shippable increments;
  `assert_has` for each document kind (`charter`, `increment`, `phase`,
  `methodology`), for `anti-goals`, for `who decides`, `needed-by` and
  `default`, for the precedence `charter > increment > phase`, for
  `arb instance list` and for the `goal` skill; calls `assert_links "$f"
  docs/method/extensions.md`; requires the exact line
  `Type this as your goal statement:` to be followed, before the end of the
  file, by a fenced block (the goal template) that names the whole charter;
  and `assert_no_mcp_tool "$f"`.
- [ ] Run `bats tests/arb/plugin-skill-charter.bats` and confirm the root test fails.

## Task 2: Write the skill

- [ ] Write `plugin/skills/charter/SKILL.md`: when to use it (the three
  conditions of §4.2) and when `ideate` fits instead; the interview order
  (charter first, then increments, then phases, then the methodology doc);
  a template for each document kind; the precedence rule, written as
  `charter > increment > phase`; and the handoff, built with the `goal`
  skill: the exact line `Type this as your goal statement:` followed by the
  whole-charter goal in a fenced block, as the last thing the skill prints.
- [ ] Run `bats tests/arb/plugin-skill-charter.bats` and `go test ./samples/ -count=1`; both pass.
