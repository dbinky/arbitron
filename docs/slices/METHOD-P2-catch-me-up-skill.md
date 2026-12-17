---
slice: METHOD-P2-catch-me-up-skill
title: The plugin's catch-me-up skill reports where a project stands from its ledger
root_test: tests/arb/plugin-skill-catch-me-up.bats:the catch-me-up skill file loads and names the ledger the commands and the five report sections
entry_point: plugin/skills/catch-me-up/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [plugin/skills/catch-me-up/, tests/arb/plugin-skill-catch-me-up.bats, docs/slices/METHOD-P2-catch-me-up-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P2-catch-me-up-skill

The idea doc (§4.3) defines the `catch-me-up` skill: it reads the ledger,
memory and open PRs, then reports where a project stands and the next actions.
The ledger's layout is `docs/method/ledger.md` (the orchestrator's STATUS,
in-flight list and journal, the epics list, decision requests and decision
records); the skill reads those paths through the project's methodology doc,
not hard-coded, so a project that names its ledger elsewhere still works
(`docs/method/extensions.md`). It reads open pull requests with `gh pr list`,
and runs with `arb instance list` and `arb instance get`.

The report it writes has fixed sections, so an owner returning after days can
scan it: Where it stands, Waiting on the owner (open decision requests with
their links), In flight (runs and pull requests), Blocked, and Next actions.
It reports and recommends; it starts, retries or cancels nothing, and it
writes nothing to the ledger.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/catch-me-up/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist.
This slice runs only after the 0120 gate change is merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-catch-me-up.bats:the catch-me-up skill file loads and names the ledger the commands and the five report sections`
  in a new file `tests/arb/plugin-skill-catch-me-up.bats`, which `load`s `plugin_skill` and `cd`s to the
  repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the catch-me-up skill file loads and names the ledger the commands and the five report sections" {` runs `[ -f plugin/skills/catch-me-up/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/catch-me-up/SKILL.md`, and then
  requires `skill_front_matter "$f" name` to print `catch-me-up` and the
  description to mention the ledger and open pull requests; calls
  `assert_links "$f" docs/method/ledger.md docs/method/decision-requests.md`;
  `assert_has` for `gh pr list`, `arb instance list` and `arb instance get`;
  `assert_sections_in_order "$f" "Where it stands" "Waiting on the owner" "In flight" Blocked "Next actions"`;
  `assert_has "$f" "starts, retries and cancels nothing"` and
  `assert_has "$f" "writes nothing to the ledger"`;
  and `assert_no_mcp_tool "$f"`.
- [ ] Run `bats tests/arb/plugin-skill-catch-me-up.bats` and confirm the root test fails.

## Task 2: Write the skill

- [ ] Write `plugin/skills/catch-me-up/SKILL.md`: when to use it (returning
  to a project, or before an orchestrator check-in); how to find the ledger
  from the project's methodology doc, falling back to the layout in
  `docs/method/ledger.md`; what to read, in order (STATUS, the in-flight list,
  the newest journal entries, open decision requests, open pull requests with
  `gh pr list`, runs with `arb instance list` and `arb instance get`); the
  report template with the five sections as `##` headings; and the rule, in
  those words, that it starts, retries and cancels nothing and writes nothing
  to the ledger.
- [ ] Run `bats tests/arb/plugin-skill-catch-me-up.bats` and `go test ./samples/ -count=1`; both pass.
