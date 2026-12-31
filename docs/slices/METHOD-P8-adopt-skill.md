---
slice: METHOD-P8-adopt-skill
title: The plugin's adopt skill sets the method up in a new repository
root_test: tests/arb/plugin-skill-adopt.bats:the adopt skill file loads and names the seven setup steps the template and the redaction check
entry_point: plugin/skills/adopt/SKILL.md
depends_on: [METHOD-P1-goal-skill]
scope_paths: [plugin/skills/adopt/, tests/arb/plugin-skill-adopt.bats, scripts/ops/redaction-check.sh, tests/ops/redaction-check.bats, tests/ops/redaction-check-self.bats, docs/slices/METHOD-P8-adopt-skill.md]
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
says. Before copying it, reword the source's two IPv6 example comment lines
and the superuser home-path regex spelling. Publishing a new file scans every
line, and those three lines currently trigger the check itself. The source
must pass a whole-file scan, with identical detection, before it is copied.
The publish-side checker on base must also accept every added line.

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

## Task 1: Test and write the skill and its files

- [x] In a new `tests/ops/redaction-check-self.bats`, add
  `@test "the redaction check accepts its own source" {` which changes to
  the repository root (`$BATS_TEST_DIRNAME/../..`), points
  `ARB_REDACT_DENYLIST` at an empty file in `BATS_TEST_TMPDIR`, runs
  `scripts/ops/redaction-check.sh --files scripts/ops/redaction-check.sh`,
  and asserts exit 0 and the clean verdict. Run this test alone before
  changing the source and confirm it fails with the three findings (two
  `ip`, one `home-path`).
- [x] In the same new ops suite add
  `@test "the reworded redaction check detects exactly what the base did" {`.
  Extract the old script with
  `git show f8c42cb81b1f7cd2391aca3ae2ab0310b565c7e2:scripts/ops/redaction-check.sh`
  into `BATS_TEST_TMPDIR` before running either version; invoke both scripts
  with `bash`. This is the pinned pre-change base of this plan; use that
  commit even after the slice merges.
  Run the test in a git checkout (the ops suite runs via `make test-ops`,
  including CI's `make test-gate`; the ARB scripts gate runs its suites in
  snapshots without git history). If a shallow checkout lacks the pinned
  commit, fetch just that commit from its configured origin with
  `git fetch --no-tags --depth=1 --no-write-fetch-head origin <pinned-commit>`
  before `git show`. Require successful extraction; a missing reference or
  failed fetch fails the test. Do not read the current script as the reference.
  Generate the same fixture corpus for both scripts in `BATS_TEST_TMPDIR`,
  including an explicit denylist file passed with `--denylist`. Assemble
  sensitive-shaped text from pieces at runtime, including denylist words,
  addresses, paths, a webhook URL, a private-key block header without key
  material, a local hostname and an email address. Give each positive its
  own line or file and assert the expected finding for each in the base
  output: `secret`, `webhook`, `ip` (both private IPv4 and IPv6, including a
  link-local prefix and leading-double-colon forms with a digit and with only
  letters), `hostname`, `home-path` (Linux, macOS, Windows with ordinary and
  doubled backslashes, the bare superuser home and a path beneath it),
  `email`, and `denylist` (including case and separator variants). Include
  a separate clean file with negatives: ordinary prose, an allowed IPv4
  documentation address, IPv6 loopback, a three-part version, a namespace
  ending in a double colon, the allowed container and shared home paths,
  a root-named URL segment, the superuser home name followed by a hyphen
  or a dot and a word, a named key placeholder, a documentation-domain
  webhook URL and email, and a denylist word embedded in a longer word.
  Also generate a binary change in a temporary git repo with neutral identity
  and compare both scripts with `--diff <base> --head <head> -- .` against
  the same two commits, asserting the `binary` finding. For each invocation
  capture the base status and full output (stdout and stderr) before running
  the new script with the same paths, arguments, denylist and working
  directory; assert identical status and findings (including locations and
  final verdict). Require exit 1 for
  positives and the binary change, 0 for the clean corpus, and 2 for an
  unreadable file argument, with the same output for both versions. Keep
  fixture values out of diagnostics and committed files; scan the new test
  file with the base script and require exit 0. Run the equivalence test
  before the edit and confirm it passes, establishing the reference corpus.
- [x] Reword only the three offending lines in `scripts/ops/redaction-check.sh`.
  In the two comments near the IPv6 single-hextet check, describe the
  link-local and leading-double-colon examples in words, retaining the
  explanation of the digit and position conditions. In the `home-path`
  regex, spell the slash before the superuser home directory name as
  `[/]` (or `\x2f`) so the source contains no literal superuser home path.
  Keep the same match, boundaries, alternatives, exclusions and categories.
  Leave every other pattern and all script behavior intact.
- [x] Run `bats tests/ops/redaction-check-self.bats` and
  `bats tests/ops/redaction-check.bats`; the new self-scan and equivalence
  tests pass and the existing suite passes with all its tests unchanged.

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
  succeeds and the copy is executable; on a `cmp` failure the diagnostic
  says to re-copy `scripts/ops/redaction-check.sh` into the plugin).
- [ ] Run `bats tests/arb/plugin-skill-adopt.bats` and confirm all three
  tests fail.

- [ ] Write `plugin/skills/adopt/methodology-template.md`: a title line, a
  sentence saying it defers to the method, then one `##` section per heading
  of `docs/method/extensions.md`, in order, each a short prompt for what the
  project writes there and a link to that section.
- [ ] Copy the reworded `scripts/ops/redaction-check.sh` to
  `plugin/skills/adopt/redaction-check.sh` byte for byte and keep it
  executable. The `cmp` test remains the drift guard for the portable copy.
  Run the pinned base checker over the reworded source, the portable copy
  and the new ops test file with the test denylist and require exit 0.
- [ ] Write `plugin/skills/adopt/SKILL.md`: when to use it (a repository
  starting the method); the seven steps as `##` sections in the order above,
  with the commands each step runs; and the rule that it says what it will
  change on a server before changing it.
- [ ] Run `bats tests/arb/plugin-skill-adopt.bats` and
  `go test ./samples/ -count=1`; both pass.
