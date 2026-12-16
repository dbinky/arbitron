---
slice: METHOD-P1-goal-skill
title: The plugin's goal skill writes a goal statement for any objective
root_test: samples:TestGoalSkill_Root
entry_point: TestGoalSkill_Root
depends_on: [METHOD-P0-plugin-layout]
scope_paths: [plugin/skills/goal/, samples/, docs/slices/METHOD-P1-goal-skill.md]
produces: [TestGoalSkill_Root, pluginSkillDocs]
consumes: [TestPluginLayout_Root]
---

# METHOD-P1-goal-skill

The idea doc (§4.3) defines the `goal` skill: it writes a goal statement for
any objective (goal, rules, stop conditions, done-when, project extension
points). `ideate` and `charter` use it, and so does an owner directly. A skill
cannot start `/goal` (a built-in command), so the skill ends by printing
"Type this as your goal statement:" followed by the statement (§4.2, §5.2).
It names `arb` commands only, never MCP tools (§9 step 6), and the method's
rules come from docs/method/ (rules.md, cycle.md), not restated text.

The scope names `samples/` because the root test lives in that package; the
only files this slice writes there are `samples/plugin_skills_test.go` and
`samples/arb_repairs_doc_test.go`.

## Task 1: Every plugin skill is held to the real arb commands

- [ ] Add `samples:TestGoalSkill_Root` in `samples/plugin_skills_test.go`, asserting: `plugin/skills/goal/SKILL.md` exists with front matter `name: goal` and a description that names goal statements; its body has the sections Goal, Rules, Stop conditions, Done when and Extension points; it contains the exact line `Type this as your goal statement:`; it names no MCP tool (`mcp__` or any name in the MCP tool registry); it links `docs/method/rules.md` and `docs/method/cycle.md`.
- [ ] Replace the three hard-coded skill paths in `repairedAgentDocs` (samples/arb_repairs_doc_test.go) with `pluginSkillDocs()`, which globs `../plugin/skills/*/SKILL.md`, so every skill, present and future, must use real `arb` commands; keep AGENTS.md and README.md in the list.
- [ ] Run `go test ./samples/ -count=1` and confirm `TestGoalSkill_Root` fails and every other test passes.

## Task 2: Write the goal skill

- [ ] Write `plugin/skills/goal/SKILL.md`: when to use it; how to gather the objective, constraints and the owner's merge and prod rules; the statement template with the five sections; how to name run slots, decision requests and the pause protocol by linking the method docs; the `arb` commands an orchestrator uses to check state (`arb instance list`, `arb instance get`); and the closing handoff line.
- [ ] Run `go test ./samples/ -count=1`; every test passes.
