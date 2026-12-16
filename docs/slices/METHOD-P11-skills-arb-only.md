---
slice: METHOD-P11-skills-arb-only
title: Every plugin skill drives Arbitron through arb and names no MCP tool
root_test: tests/arb/plugin-skills-arb-only.bats:every plugin skill names real arb commands and no MCP tool
entry_point: plugin/skills/workflow-running/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [docs/ideas/arbitron-method.md, plugin/skills/workflow-running/, plugin/skills/workflow-authoring/, plugin/skills/workflow-scheduling/, tests/arb/plugin-skills-arb-only.bats, tests/release/docs_commands.bats, docs/slices/METHOD-P11-skills-arb-only.md]
produces: []
consumes: []
---

# METHOD-P11-skills-arb-only

The idea doc's §9 step 6 notes that the three shipped skills already use the
`arb` CLI by default, and its §4.3 still lists the Arbitron MCP server as their
fallback. This slice removes that fallback: it is the change that makes every
plugin skill arb-only. The skills the method adds (METHOD-P1 to METHOD-P8) are
written arb-only and their tests already reject an MCP tool name. The three
skills that predate the method, `workflow-running`, `workflow-authoring` and
`workflow-scheduling`, still carry an "MCP tool" column in every command table
and a paragraph that says to use the MCP tool when `arb` is missing. This
slice removes both, so each table has two columns (task and `arb` command) and
each skill says to install `arb` (the installer ships it) instead of falling
back, and it updates the §4.3 row to match.

The plugin keeps its MCP server registration (`plugin/.mcp.json`, METHOD-P0)
and the README and AGENTS.md keep MCP documented as supported; only the
skills stop naming MCP tools. `tests/release/docs_commands.bats` currently
requires two MCP tool names in `workflow-running`'s skill file ("arb docs keep
MCP documented as supported"); this slice removes exactly those two lines
from that test and keeps its README and AGENTS.md checks.

The skills are plugin files, not Go code, so the entry point is the most used
of them, `plugin/skills/workflow-running/SKILL.md`, and the root test is a bats
test that names that path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`: it parses
front matter only for the entry skill, then applies the same checks to every
skill file, `plugin/skills/*/SKILL.md`, that no MCP tool or fallback is named
and that the file names an `arb` command. That every `arb` command a skill
names exists is checked by the existing Go test
`TestRepairedDocsUseRealArbCommands`, whose source of skill paths is the
`pluginSkillDocs()` glob METHOD-P1 adds in place of the three hard-coded
`repairedAgentDocs` skill paths: with it the Go test covers these three
skills, at the paths METHOD-P0 moves them to, and every skill the plugin
ships. This slice runs only after the 0120 gate change is merged and live.

## Task 1: The arb-only contract, red

- [ ] Add the root test `tests/arb/plugin-skills-arb-only.bats:every plugin skill names real arb commands and no MCP tool`
  in a new file `tests/arb/plugin-skills-arb-only.bats`, which `load`s
  `plugin_skill` and `cd`s to the repository root (`$BATS_TEST_DIRNAME/../..`).
  The root test is
  `@test "every plugin skill names real arb commands and no MCP tool" {`:
  it runs `[ -f plugin/skills/workflow-running/SKILL.md ]` (the literal path
  as a command argument, which is how the wiring gate finds it in the body),
  `[ -f plugin/skills/workflow-authoring/SKILL.md ]` and
  `[ -f plugin/skills/workflow-scheduling/SKILL.md ]`; it parses the entry
  skill's front matter: `skill_front_matter plugin/skills/workflow-running/SKILL.md name`
  prints `workflow-running` and
  `skill_front_matter plugin/skills/workflow-running/SKILL.md description`
  prints a non-empty line; then for every
  `plugin/skills/*/SKILL.md` it calls `assert_no_mcp_tool`, requires
  `assert_has "$f" "arb "`, and requires that the file contains neither
  `MCP tool` nor `MCP server is connected`.
- [ ] Run `bats tests/arb/plugin-skills-arb-only.bats` and confirm the root
  test fails.

## Task 2: Switch the three skills to arb

- [ ] In `plugin/skills/workflow-running/SKILL.md`, delete the "MCP tool"
  column from every command table, and replace the paragraph that begins
  "If `arb` is not available but the Arbitron MCP server is connected" with:
  "If `arb` is not on PATH, install it with Arbitron's installer; every
  command below needs it." In the sentence ending "and the MCP tool it
  corresponds to.", end it at "lists every command." instead. Keep the
  heading `## Using `arb` (recommended)` and every `arb` command line.
- [ ] In `plugin/skills/workflow-authoring/SKILL.md`, delete the "MCP tool"
  column, replace the sentence "If only the Arbitron MCP server is connected,
  use the MCP tool in the same row; it returns the same JSON." with "If `arb`
  is not on PATH, install it with Arbitron's installer.", and delete the
  sentence "The MCP `workflow_read_file` result is a JSON object; the file
  text is its `content` field."
- [ ] In `plugin/skills/workflow-scheduling/SKILL.md`, delete the "MCP tool"
  column and replace the sentence "If only the Arbitron MCP server is
  connected, use the MCP tool in the same row; it returns the same JSON."
  with "If `arb` is not on PATH, install it with Arbitron's installer."
- [ ] In `docs/ideas/arbitron-method.md` §4.3, change the Connection row's
  second cell to "The `arb` CLI (§4.4); the skills name no MCP tool, and the
  Arbitron MCP server stays available to other clients".
- [ ] In `tests/release/docs_commands.bats`, test "arb docs keep MCP
  documented as supported", delete the two `grep -qF` lines that check
  `workflow_list` and `interactive_send_message` in the workflow-running
  skill, and keep its other lines unchanged.
- [ ] Run `bats tests/arb/plugin-skills-arb-only.bats`,
  `bats tests/release/docs_commands.bats`, `bats tests/arb/plugin-layout.bats`
  and `go test ./samples/ -count=1`; all pass.
