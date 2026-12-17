---
slice: METHOD-P6-answer-for-owner-skill
title: The plugin's answer-for-owner skill answers an interactive step from the record
root_test: tests/arb/plugin-skill-answer-for-owner.bats:the answer-for-owner skill file loads and names the six steps and the interactive commands
entry_point: plugin/skills/answer-for-owner/SKILL.md
depends_on: [METHOD-P1-goal-skill, METHOD-P5-decision-request-skill]
scope_paths: [plugin/skills/answer-for-owner/, tests/arb/plugin-skill-answer-for-owner.bats, docs/slices/METHOD-P6-answer-for-owner-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P6-answer-for-owner-skill

The idea doc (§4.3) defines the `answer-for-owner` skill: the protocol for
answering an interactive workflow step on the owner's behalf. The method docs
already state the rule: the orchestrator answers interactive design steps only
from the product record and cites it; an answer that goes beyond a plain
reading of the record is marked provisional and journaled; what the record
does not settle becomes a decision request (`docs/method/cycle.md`,
"Interactive design steps are answered from the record";
`docs/method/roles.md`). The skill turns that rule into steps and links those
pages rather than restating them. Its escalation uses the `decision-request`
skill (METHOD-P5), so it depends on that slice; METHOD-P5 depends on
METHOD-P1, whose helper and `pluginSkillDocs()` this slice also uses.

An interactive step is read and answered through `arb`: the step's history
with `arb interactive history`, the reply with `arb interactive send`, and the
run with `arb instance get`. Where a session's own rules say the owner drives
an interactive step (for example a brainstorm), the skill stops and hands the
step back instead of answering.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/answer-for-owner/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist.
This slice runs only after the 0120 gate change is merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-answer-for-owner.bats:the answer-for-owner skill file loads and names the six steps and the interactive commands`
  in a new file `tests/arb/plugin-skill-answer-for-owner.bats`, which `load`s `plugin_skill` and `cd`s to the
  repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the answer-for-owner skill file loads and names the six steps and the interactive commands" {` runs `[ -f plugin/skills/answer-for-owner/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/answer-for-owner/SKILL.md`, and then
  requires `skill_front_matter "$f" name` to print `answer-for-owner` and
  the description to mention interactive steps; calls `assert_links "$f"
  docs/method/cycle.md docs/method/roles.md docs/method/decision-requests.md`;
  `assert_has` for `arb interactive history`, `arb interactive send`,
  `arb instance get` and the `decision-request` skill;
  `assert_sections_in_order "$f" "Read the step" "Find the record" Answer "Mark provisional" Escalate Journal`;
  `assert_has` for `cites the record`, `provisional` and `becomes a decision
  request`;
  and `assert_no_mcp_tool "$f"`.
- [ ] Run `bats tests/arb/plugin-skill-answer-for-owner.bats` and confirm the root test fails.

## Task 2: Write the skill

- [ ] Write `plugin/skills/answer-for-owner/SKILL.md`: when it applies (an
  interactive design step waiting on the owner, which the owner has not kept
  for themself; any other interactive step is left to the owner); Read the
  step (`arb instance get`, `arb interactive history`); Find the record (the
  full product record `docs/method/roles.md` names: the charter, spec,
  design, idea docs, plans and answered decisions, with their decision
  records); Answer (`arb interactive send`; every answer cites the
  record it rests on); Mark provisional (the wording to use when the answer
  goes beyond a plain reading); Escalate (what the record does not settle
  becomes a decision request, drafted with the `decision-request` skill, and
  the step is left waiting); Journal (one line per answer, with its citation
  and whether it was provisional).
- [ ] Run `bats tests/arb/plugin-skill-answer-for-owner.bats` and `go test ./samples/ -count=1`; both pass.
