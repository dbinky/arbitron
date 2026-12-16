---
slice: METHOD-P1-goal-skill
title: The plugin's goal skill writes a goal statement for any objective
root_test: tests/arb/plugin-skill-goal.bats:the goal skill file loads and names the five sections and the handoff line
entry_point: plugin/skills/goal/SKILL.md
depends_on: [METHOD-P0-plugin-layout]
scope_paths: [plugin/skills/goal/, tests/arb/plugin-skill-goal.bats, tests/arb/plugin_skill.bash, samples/, docs/slices/METHOD-P1-goal-skill.md]
produces: [pluginSkillDocs]
consumes: []
---

# METHOD-P1-goal-skill

The idea doc (§4.3) defines the `goal` skill: it writes a goal statement for
any objective (goal, rules, stop conditions, done-when, project extension
points). `ideate` and `charter` use it, and so does an owner directly. A skill
cannot start `/goal` (a built-in command), so the skill ends by printing
"Type this as your goal statement:" followed by the statement (§4.2).
It names `arb` commands only, never MCP tools (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and the method's
rules come from docs/method/ (rules.md, cycle.md), not restated text.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/goal/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120). This
slice runs only after the 0120 gate change is merged and live.

This slice also adds the bats helper every later skill slice loads,
`tests/arb/plugin_skill.bash`, so that each skill's root test checks its own
file the same way, the no-MCP rule included. It also points the existing
command test at every skill: `pluginSkillDocs()` in
`samples/arb_repairs_doc_test.go` lists each `plugin/skills/*/SKILL.md`, so
`TestRepairedDocsUseRealArbCommands` holds every skill, present and future,
to real `arb` commands in the notation that test reads (an `arb ...` command
inside backticks): each must name at least one, and each one so named must
exist. Skills therefore write every `arb` command in backticks. That test checks commands only; the MCP check is the helper's. The
scope names `samples/` for that file alone.

## Task 1: The shared check and the goal skill's root test, red

- [ ] Add `tests/arb/plugin_skill.bash`, loaded by `load plugin_skill`,
  with functions that fail with a message naming the file:
  `skill_front_matter <file> <key>` (prints the value of `<key>` from the
  YAML front matter between the first two `---` lines, failing if the
  front matter or the key is missing); `assert_sections_in_order <file>
  <heading>...` (each `## <heading>` line is present, in the order given);
  `assert_has <file> <literal>` (a fixed-string match);
  `assert_links <file> <path>...` (a markdown link whose target ends with
  each path); and `assert_no_mcp_tool <file>` (no `mcp__` and no MCP tool
  name, matched by the pattern
  `(instance|workflow|interactive|profile|connection|schedule|trace|variables|notification|system|token|user|model_catalog|model_identity|provider)_[a-z_]+`
  as a whole word). No function name may reuse a name defined in
  `tests/arb/helpers.bash` (some suites load both files).
- [ ] Add the root test `tests/arb/plugin-skill-goal.bats:the goal skill file loads and names the five sections and the handoff line`
  in a new file `tests/arb/plugin-skill-goal.bats`,
  `@test "the goal skill file loads and names the five sections and the handoff line" {`:
  it runs `[ -f plugin/skills/goal/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets
  `f=plugin/skills/goal/SKILL.md` (relative to the repository root, which the
  test `cd`s to from `$BATS_TEST_DIRNAME/../..`), requires `skill_front_matter "$f" name` to print `goal` and the
  description to mention goal statements, calls `assert_sections_in_order
  "$f" Goal Rules "Stop conditions" "Done when" "Extension points"`,
  `assert_has "$f" "Type this as your goal statement:"`, `assert_links "$f"
  docs/method/rules.md docs/method/cycle.md` and `assert_no_mcp_tool "$f"`.
  In the same file add `@test "the plugin skill helper rejects an MCP tool name" {`,
  which writes a temporary skill naming `mcp__arbitron__instance_get` and
  another naming `instance_get`, and requires `assert_no_mcp_tool` to fail
  on both and pass on a file that names only `arb instance get`.
- [ ] Run `bats tests/arb/plugin-skill-goal.bats` and confirm the root test
  fails and the helper test passes.

## Task 2: Every plugin skill is held to the real arb commands

- [ ] Replace the skill paths in `repairedAgentDocs`
  (`samples/arb_repairs_doc_test.go`) with `pluginSkillDocs()`, which globs
  `../plugin/skills/*/SKILL.md`; keep AGENTS.md and README.md in the list.
- [ ] Run `go test ./samples/ -count=1`; every test passes.

## Task 3: Write the goal skill

- [ ] Write `plugin/skills/goal/SKILL.md`: when to use it; how to gather the
  objective, constraints and the owner's merge and prod rules; the statement
  template with the five sections as `##` headings; how to name run slots,
  decision requests and the pause protocol by linking the method docs; the
  `arb` commands an orchestrator uses to check state (`arb instance list`,
  `arb instance get`); and the closing handoff: the exact line
  `Type this as your goal statement:` followed by the statement.
- [ ] Run `bats tests/arb/plugin-skill-goal.bats` and
  `go test ./samples/ -count=1`; every test passes.
