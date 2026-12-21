---
slice: METHOD-P5-decision-request-skill
title: The plugin's decision-request skill drafts a request and closes an answered one
root_test: tests/arb/plugin-skill-decision-request.bats:the decision-request skill file loads and names the draft publish and close steps
entry_point: plugin/skills/decision-request/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [plugin/skills/decision-request/, tests/arb/plugin-skill-decision-request.bats, docs/slices/METHOD-P5-decision-request-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P5-decision-request-skill

The idea doc (§4.3) defines the `decision-request` skill: it writes a decision
request page in the standard format and closes an answered one (records and
downstream doc updates). The format, the answer line and the three-part close
are `docs/method/decision-requests.md`; the skill follows that page and links
it rather than restating it, so a project that changes its template still
works (`docs/method/extensions.md`). The page template is the project's
`docs/decision-requests/_template.html` (Arbitron's reference copy).

One writer per project numbers and publishes requests
(`docs/method/decision-requests.md`, "One writer numbers and publishes"). So
the skill has two modes. A session that is not the project's writer drafts:
it writes the questions and options as a draft file and sends it to the
writer, and it never picks a number or edits `docs/decision-requests/`. The
writer publishes: it takes the next number, fills the template, names the file
`DR-<nnn>-<project>-<decision-name>.html`, adds it to the index and runs the
redaction check. Closing is the writer's too: one record per question in
`docs/decisions/`, the page marked answered with links to them, and every
downstream document stating the outcome as the rule.

An answer must originate with the owner. Other sessions send answer lines to
the writer, as the decision-requests page allows, and keep their provenance:
the line is relayed with where and when the owner gave it, and the record
says so. A session's own suggestion, or a peer's guess at the answer, is never
an answer (`docs/method/rules.md`). The one exception is time, not a
session: a reversible request with no answer 24 hours after it is published
is answered with its recommended options (decision 0157). The writer closes
it as default after 24 hours, the owner may reverse it, and the page says
from publication when that default takes effect. An irreversible request,
or one about money, prod outside promotion or another person, still waits
for the owner. When a request blocks a run, the skill names it with
`arb instance get`.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/decision-request/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist.
This slice runs only after the 0120 gate change is merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-decision-request.bats:the decision-request skill file loads and names the draft publish and close steps`
  in a new file `tests/arb/plugin-skill-decision-request.bats`, which `load`s `plugin_skill` and `cd`s to the
  repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the decision-request skill file loads and names the draft publish and close steps" {` runs `[ -f plugin/skills/decision-request/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/decision-request/SKILL.md`, and then
  requires `skill_front_matter "$f" name` to print `decision-request` and
  the description to mention decision requests; calls `assert_links "$f"
  docs/method/decision-requests.md docs/method/rules.md
  docs/decision-requests/_template.html`;
  `assert_sections_in_order "$f" Draft Publish Close`; `assert_has` for
  `DR-<nnn>-<project>-<decision-name>.html`, `Answers to DR-`,
  `scripts/ops/redaction-check.sh` and `arb instance get`; `assert_has` for
  `only the project's writer numbers, publishes and closes` and for
  `originate with the owner`; `assert_has` for `default after 24 hours` and
  `still waits for the owner`;
  and `assert_no_mcp_tool "$f"`.
- [ ] Run `bats tests/arb/plugin-skill-decision-request.bats` and confirm the root test fails.

## Task 2: Write the skill

- [ ] Write `plugin/skills/decision-request/SKILL.md`: when a gap needs a
  request (a question the written record does not settle: a product
  decision, an unresolved contract question, a choice the plan or design
  leaves open, widening a fixed scope, or an irreversible step, as
  `docs/method/roles.md` lists them) and when it
  does not; Draft (the questions, options with cost and reversibility, the
  recommendation, whether the request as a whole is reversible and whether
  it is about money, prod outside promotion or another person, the Other
  option, sent to the writer as a draft file); Publish (writer only: next
  number, the template, the file name, the index, the redaction check, the
  page saying when its default takes effect if it can default, that is, it
  is reversible and about none of money, prod outside promotion or another
  person, and otherwise that it waits for the owner, the link given to the
  owner); Close (writer only: an answer line that originates with the owner,
  relayed with where and when it was given, or, for a request that can
  default and is unanswered 24 hours after publishing, its recommended
  options, recorded as default after 24 hours that the owner may reverse
  (decision 0157), while any other request still waits for the owner; one
  record per question citing that provenance; the page marked answered;
  downstream docs updated; other sessions told); each step
  linking `docs/method/decision-requests.md` for the detail, and the blocked
  run named with `arb instance get`.
- [ ] Run `bats tests/arb/plugin-skill-decision-request.bats` and `go test ./samples/ -count=1`; both pass.
