---
slice: METHOD-P8-adopt-skill
title: The plugin's adopt skill sets the method up in a new repository
root_test: tests/arb/plugin-skill-adopt.bats:the adopt skill file loads and names the seven setup steps the template and the redaction check
entry_point: plugin/skills/adopt/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [plugin/skills/adopt/, tests/arb/plugin-skill-adopt.bats, docs/slices/METHOD-P8-adopt-skill.md]
produces: []
consumes: [pluginSkillDocs]
---

# METHOD-P8-adopt-skill

The idea doc (§4.3) defines the `adopt` skill: it sets the method up in a
repository, with a methodology doc from a template, the ledger folders, a
project `@lib`, starter workflows from `samples/` and the redaction check; and
(§4.5) it walks through adding connections, since a default profile whose
connection does not exist is defined but not runnable. What a project supplies
is `docs/method/extensions.md`; the ledger's layout is `docs/method/ledger.md`.

The skill ships two files beside its `SKILL.md`. `methodology-template.md` is
the methodology doc a project fills in: one `##` section for each section of
`docs/method/extensions.md`, in the same order and with the same headings,
each a short prompt and a link to that section, so the template cannot drift
from the page that defines it. `redaction-check.sh` is a portable copy of
`scripts/ops/redaction-check.sh` (the redaction-check row of the §10 audit: `adopt` needs a portable
copy), byte for byte the same; the project passes its own ledger paths after
`--` and keeps its denylist outside the repository, as the script's header
says.

The steps, in order: Check the server (`arb version`, `arb workflow list`);
Methodology doc (copy the template, fill it in); Ledger (create the folders
`docs/method/ledger.md` names); Project lib (the project's `@lib` scripts its
extensions need); Starter workflows (copy from the Arbitron repo's `samples/`
the ARB workflows the project will run, then `arb workflow list` to confirm);
Connections and profiles (`arb connection list` and `arb profile list`, add
each missing connection, and report every profile still not runnable);
Redaction check (copy the script, run it once over the ledger). The skill
changes nothing on a server without saying what it will change first.

The skill is a plugin file, not Go code, so its entry point is the file
itself, `plugin/skills/adopt/SKILL.md`, and its root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120),
with the helper METHOD-P1 adds, `tests/arb/plugin_skill.bash`. That helper
also checks that the file names no MCP tool (a rule these plugin slices set: the idea doc's §9 step 6 notes the shipped skills already default to `arb`, and the plugin's skills drop MCP entirely), and METHOD-P1's
`pluginSkillDocs()` makes `TestRepairedDocsUseRealArbCommands` require that
it name at least one real `arb` command and no command that does not exist.
This slice runs only after the 0120 gate change is merged and live.

## Task 1: The skill's contract, red

- [ ] Add the root test `tests/arb/plugin-skill-adopt.bats:the adopt skill file loads and names the seven setup steps the template and the redaction check`
  in a new file `tests/arb/plugin-skill-adopt.bats`, which `load`s
  `plugin_skill` and `cd`s to the repository root (`$BATS_TEST_DIRNAME/../..`):
  `@test "the adopt skill file loads and names the seven setup steps the template and the redaction check" {`
  runs `[ -f plugin/skills/adopt/SKILL.md ]` (the literal path as a command argument, which is how the wiring gate finds it in the body), then sets `f=plugin/skills/adopt/SKILL.md`, and then requires
  `skill_front_matter "$f" name` to print `adopt` and the description to
  mention the Arbitron Method and a repository;
  `assert_links "$f" docs/method/extensions.md docs/method/ledger.md`;
  `assert_sections_in_order "$f" "Check the server" "Methodology doc" Ledger "Project lib" "Starter workflows" "Connections and profiles" "Redaction check"`;
  `assert_has` for `methodology-template.md`, `redaction-check.sh`,
  `arb workflow list`, `arb connection list` and `arb profile list`;
  `assert_no_mcp_tool "$f"`.
- [ ] In the same file, add
  `@test "the adopt template has one section for each section of the extensions page" {`
  (the `## ` headings of `plugin/skills/adopt/methodology-template.md`, in
  order, equal those of `docs/method/extensions.md`, and the template links
  `docs/method/extensions.md`) and
  `@test "the adopt skill ships the redaction check unchanged" {`
  (`cmp plugin/skills/adopt/redaction-check.sh scripts/ops/redaction-check.sh`
  succeeds and the copy is executable).
- [ ] Run `bats tests/arb/plugin-skill-adopt.bats` and confirm all three
  tests fail.

## Task 2: Write the skill and its files

- [ ] Write `plugin/skills/adopt/methodology-template.md`: a title line, a
  sentence saying it defers to the method, then one `##` section per heading
  of `docs/method/extensions.md`, in order, each a short prompt for what the
  project writes there and a link to that section.
- [ ] Copy `scripts/ops/redaction-check.sh` to
  `plugin/skills/adopt/redaction-check.sh` byte for byte and keep it
  executable.
- [ ] Write `plugin/skills/adopt/SKILL.md`: when to use it (a repository
  starting the method); the seven steps as `##` sections in the order above,
  with the commands each step runs; and the rule that it says what it will
  change on a server before changing it.
- [ ] Run `bats tests/arb/plugin-skill-adopt.bats` and
  `go test ./samples/ -count=1`; both pass.
