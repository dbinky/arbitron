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

- [x] Add the root test `tests/arb/plugin-skill-adopt.bats:the adopt skill file loads and names the seven setup steps the template and the redaction check`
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
- [x] In the same file, add
  `@test "the adopt template has one section for each section of the extensions page" {`
  (the `## ` headings of `plugin/skills/adopt/methodology-template.md`, in
  order, equal those of `docs/method/extensions.md`, and the template links
  `docs/method/extensions.md`) and
  `@test "the adopt skill ships the redaction check unchanged" {`
  (`cmp plugin/skills/adopt/redaction-check.sh scripts/ops/redaction-check.sh`
  succeeds and the copy is executable; on a `cmp` failure the diagnostic
  says to re-copy `scripts/ops/redaction-check.sh` into the plugin).
- [x] Run `bats tests/arb/plugin-skill-adopt.bats` and confirm all three
  tests fail.

- [x] Write `plugin/skills/adopt/methodology-template.md`: a title line, a
  sentence saying it defers to the method, then one `##` section per heading
  of `docs/method/extensions.md`, in order, each a short prompt for what the
  project writes there and a link to that section.
- [x] Copy the reworded `scripts/ops/redaction-check.sh` to
  `plugin/skills/adopt/redaction-check.sh` byte for byte and keep it
  executable. The `cmp` test remains the drift guard for the portable copy.
  Run the pinned base checker over the reworded source, the portable copy
  and the new ops test file with the test denylist and require exit 0.
- [x] Write `plugin/skills/adopt/SKILL.md`: when to use it (a repository
  starting the method); the seven steps as `##` sections in the order above,
  with the commands each step runs; and the rule that it says what it will
  change on a server before changing it.
- [x] Run `bats tests/arb/plugin-skill-adopt.bats` and
  `go test ./samples/ -count=1`; both pass.

- [ ] Extend `tests/arb/plugin-skill-adopt.bats` with five tests which load
  `plugin/skills/adopt/SKILL.md` and check the contract below. Check the
  setup instructions in the relevant sections (and the single-host scope
  before the first `##` section), using fixed-string assertions and line
  positions for ordered actions. Give each missing or out-of-order action
  a failing assertion:
  - `the adopt skill is single host and verifies the installed private lib`:
    require the opening to name the server, arb CLI, project checkout and
    agent doers on one machine, with arb pointed at that server, and to
    forbid remote or multi-host adoption. Require the installer and the
    private file-read command below, using the same `ARB_SERVER` setting,
    and explicit verification of installed contents in the run owner's
    private library.
  - `the adopt skill keeps the ARB workflow prefix`: require
    `ARB-<project>-<role>` and `ARB-myproj-fix` in Starter workflows; reject
    `<project>-ARB-` and any concrete name with a project prefix before
    `ARB-` anywhere in the skill (a negative match for a name component
    followed by `-ARB-`).
  - `the adopt skill installs the bundled lib before the project lib`:
    require `scripts/arb/install-lib.sh --base-url "$ARB_SERVER"` before
    `arb workflow files write @lib <project>/<path> --scope private --file <local-file>`
    in Project lib; require the `@lib/<project>/` destination there and
    the manifest references to that namespace in Starter workflows. Check
    that the instructions reserve `@lib/arb/` for the bundled files.
  - `the adopt skill applies and validates the customised copy`: require
    removal of the original top-level `id` before creation, the copy's
    `arb workflow create --file <manifest.json>` before
    `arb workflow update <name> --file <manifest.json>`, and the update
    before `arb workflow validate <name>` in Starter workflows.
  - `the adopt skill writes the default denylist and passes it to both scans`:
    require the default denylist path selection below in Redaction check,
    including the environment override and both fallback paths in their
    lookup order, and the instruction to write the list at the selected
    path outside the checkout before scanning. Require both scan commands
    below, each with `--denylist "$denylist"` on the command itself.
- [ ] Run the five new bats tests against the skill from the existing steps
  and confirm each fails before making the refinements below.
- [ ] At the top of `plugin/skills/adopt/SKILL.md`, before the seven setup
  sections, state the single-host scope: the Arbitron server, `arb` CLI,
  project checkout and agent doers are all on the same machine, with `arb`
  pointed at that server. Remote or multi-host adoption is out of scope;
  the skill must stop before making changes if that is the setup. In Check
  the server, confirm the server is in local auth mode and export its root
  URL as `ARB_SERVER` for the whole adoption (numeric loopback HTTP with
  explicit port and no API suffix, as `scripts/arb/lib/trust.sh` requires
  for the ARB scripts).
  Use that setting throughout, without a different server override, and
  the same run-owner identity for the installer and all `arb` operations.
  All installations, checks and denylist work take place on this host;
  do not continue after a failed install or verification.
- [ ] In Project lib, first run the bundled installer from the Arbitron
  source checkout, `scripts/arb/install-lib.sh --base-url "$ARB_SERVER"`,
  so the trusted tools and API address are set up and the bundled library
  is installed into the run owner's private `@lib/arb/`. Verify the
  installed files against their source using
  `arb workflow files read @lib <path> --scope private` with the same
  `ARB_SERVER` and a library-relative path `arb/<file>` for each bundled
  file. Compare the returned `content` to the source, failing on a missing
  or different file. Only after the bundled
  install and verification succeed, write the project's files under
  `@lib/<project>/` with
  `arb workflow files write @lib <project>/<path> --scope private --file <local-file>`
  and verify them the same way. Reserve `@lib/arb/` for the bundled files;
  the project namespace must be distinct from `arb`. Use the run owner's
  private library throughout, never a shared-scope write or an effective
  read that could silently find a shared file.
- [ ] In Starter workflows, name every adopted copy of an `ARB-*` sample
  `ARB-<project>-<role>` (for example `ARB-myproj-fix`), keeping `ARB-` at
  the start so the two-family rule (0086, `domain/provider/arb_family_snapshot.go`)
  and admission accounting (`scripts/arb/lib/arb-admission.sh`) still apply;
  the project counts its own `ARB-<project>-` prefix as in
  `docs/method/shared-server.md`. Copy each selected manifest locally from
  `samples/`, remove its original top-level `id` (leave node ids intact),
  set its name to the adopted name and create it with
  `arb workflow create --file <manifest.json>` so the server assigns the
  new workflow id. Copy its supporting workflow files with
  `arb workflow files write <name> <path> --file <local-file>`. Customise
  the copy for the project's extensions, with references to its own
  library files under `@lib/<project>/` and references between adopted
  workflows using their adopted names. Keep the bundled library references
  under `@lib/arb/` for bundled files. Apply the edited manifest to the
  new workflow with `arb workflow update <name> --file <manifest.json>`
  and then run `arb workflow validate <name>` on that copy. Report and
  resolve validation findings as applicable, including re-validation
  after the Connections and profiles step for profiles still not runnable.
- [ ] In Redaction check, prepare the project denylist on that same host,
  at the default location the checker will read: `$ARB_REDACT_DENYLIST`
  if set, otherwise `/etc/arbitron/redaction-denylist` if readable, otherwise
  `$HOME/.arbitron/redaction-denylist`, following the script's lookup order.
  Write the project's private names there (one per line), keeping any
  existing entries and the list outside the repository. If the selected
  location cannot be written or is inside the checkout, stop and report
  it rather than silently choosing another location. Bind `denylist` to
  that path and run both scans with the same list explicitly supplied:
  `redaction-check.sh --require-denylist --denylist "$denylist" --files <ledger files>`
  over the current ledger files, and
  `redaction-check.sh --require-denylist --denylist "$denylist" --diff <base> --head <head> -- <ledger paths>`
  over the ledger's outgoing commits from the publication base. Use the
  path to the copied checker for both commands, running them from the
  project checkout, and require both scans to pass before publishing.
  The ledger's rule to scan PR text before publication also applies
  (with the same explicit denylist).
- [ ] Run `bats tests/arb/plugin-skill-adopt.bats` (the five new tests and
  all three existing ones, including the unchanged root test name) and
  `go test ./samples/ -count=1`; both pass.
