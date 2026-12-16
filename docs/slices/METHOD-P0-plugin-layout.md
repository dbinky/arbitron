---
slice: METHOD-P0-plugin-layout
title: The Arbitron plugin installs in Claude Code
root_test: tests/arb/plugin-layout.bats:claude loads the arbitron plugin from its manifest with every skill directory
entry_point: plugin/.claude-plugin/plugin.json
depends_on: [METHOD-P0a-ci-claude-cli]
scope_paths: [plugin/, .claude-plugin/marketplace.json, tests/arb/plugin-layout.bats, samples/, tests/release/docs_commands.bats, .github/workflows/installers.yml, docs/slices/METHOD-P0-plugin-layout.md]
produces: []
consumes: []
---

# METHOD-P0-plugin-layout

Claude Code loads a plugin from `.claude-plugin/plugin.json`, with each skill at
`skills/<name>/SKILL.md` (YAML front matter `name` and `description`) and its
MCP servers in `.mcp.json` under `mcpServers`. The repo's `plugin/` instead has
`plugin/plugin.json` (with `author` as a string), flat `skills/*.md` and
`mcp/arbitron.json`, so it cannot be installed. This slice moves it to the
loadable layout. No skill text changes; the skills that follow (goal,
catch-me-up, ideate, charter, ...) are later slices that build on this layout.

The phase spec (docs/superpowers/specs/mcp-server-skills-design-phase-3.md,
section 1) registers this repository as a plugin marketplace with
`/plugin marketplace add dbinky/arbitron`, after which the plugin is
installed from it as a separate step. That command reads a marketplace catalog at the repository root,
`.claude-plugin/marketplace.json`, so this slice adds one, listing the plugin
with `"source": "./plugin"`.

The plugin has no Go code, so the entry point is its manifest,
`plugin/.claude-plugin/plugin.json`, and the root test is a bats test that
names that exact path and loads and parses it (decisions 0116 and 0120). This
slice runs only after the 0120 gate change is merged and live. Its loader is
Claude Code, so the root test runs Claude Code's own loader,
`claude plugin validate --json <dir>`, which validates a plugin's or
marketplace's manifest and reports the component inventory Claude Code finds
in it (`.provides.skills`, `.provides.mcpServers`) without starting Arbitron
or needing a login. That proves the manifest and the layout Claude Code reads,
not a full installation; installing from the marketplace is left to the
release checks. It runs
under `env -i PATH="$PATH" HOME="<new empty temporary directory>"`, as
METHOD-P0a's check does: with no inherited environment (no
`CLAUDE_CONFIG_DIR`, no credentials) and an empty `HOME`, no user
configuration or installed plugin can affect it. The gate's dev tools image ships the `claude` CLI
(`deploy/dev/Dockerfile`, `CLAUDE_CODE_VERSION`), and CI's `test` job installs
the same pinned version (slice METHOD-P0a, which merges first). The tests
therefore never skip: a missing `claude` on PATH is a failure, in CI and in
the gate alike.

Later skill slices add skill directories, so the loader check is not a fixed
list: the skills Claude Code reports must be exactly one `arbitron:<name>` for
each directory under `plugin/skills/`, and the three skills that exist today
must be among them.

The scope names `samples/` only for the skill paths in
`samples/arb_repairs_doc_test.go`.

## Task 1: Move the plugin to the loadable layout

- [ ] Add the root test `tests/arb/plugin-layout.bats:claude loads the arbitron plugin from its manifest with every skill directory`
  in a new file `tests/arb/plugin-layout.bats`. It `cd`s to the repository root
  (`$BATS_TEST_DIRNAME/../..`) and runs every `claude` command as
  `env -i PATH="$PATH" HOME="$h" claude ...`, with `h` a fresh empty
  temporary directory. The root test is
  `@test "claude loads the arbitron plugin from its manifest with every skill directory" {`:
  it parses `plugin/.claude-plugin/plugin.json` with `jq` and requires
  `name` "arbitron", a semver `version`, and `author` as an object with a
  non-empty `name`; then `claude plugin validate --json plugin` exits 0 and
  reports `success` true with no errors; its `.provides.skills`, sorted,
  equals `arbitron:<dir>` for every directory under `plugin/skills/`, sorted,
  and includes `arbitron:workflow-authoring`, `arbitron:workflow-running`
  and `arbitron:workflow-scheduling`; and `.provides.mcpServers` is exactly
  one server named `arbitron`, type `stdio`, target `arbitron`, args
  `["mcp"]`. Two more tests in the same file:
  `@test "claude loads the repository marketplace that lists the plugin" {`
  (`claude plugin validate --json .` exits 0 with `success` true and
  manifest type `marketplace`, and `.claude-plugin/marketplace.json` lists
  exactly one plugin, named `arbitron`, with `source` `./plugin`) and
  `@test "the plugin files use the loadable layout" {` (every directory under
  `plugin/skills/` holds a `SKILL.md` whose front matter `name` equals the
  directory name and whose `description` is non-empty; no `*.md` file sits
  directly in `plugin/skills/`; `plugin/.mcp.json` parses and has
  `mcpServers.arbitron` with `command` "arbitron" and `args` ["mcp"];
  `plugin/plugin.json` and `plugin/mcp/` no longer exist).
- [ ] Run `bats tests/arb/plugin-layout.bats` and confirm all three tests
  fail.
- [ ] `git mv plugin/plugin.json plugin/.claude-plugin/plugin.json` and set `author` to `{"name": "dbinky"}`; keep every other field.
- [ ] `git mv` each `plugin/skills/<name>.md` to `plugin/skills/<name>/SKILL.md`, unchanged.
- [ ] Replace `plugin/mcp/arbitron.json` with `plugin/.mcp.json`: `{"mcpServers": {"arbitron": {"command": "arbitron", "args": ["mcp"]}}}`.
- [ ] Add `.claude-plugin/marketplace.json` at the repository root: `{"name": "arbitron", "owner": {"name": "dbinky"}, "metadata": {"description": "Arbitron workflow orchestration and the Arbitron Method."}, "plugins": [{"name": "arbitron", "source": "./plugin", "description": "Run, author and schedule Arbitron workflows from Claude Code."}]}`.
- [ ] Update the skill paths in `samples/arb_repairs_doc_test.go`, `tests/release/docs_commands.bats` and the `paths` filters of `.github/workflows/installers.yml` (both occurrences of `plugin/skills/workflow-running.md`).
- [ ] Run `bats tests/arb/plugin-layout.bats`, `go test ./samples/ -count=1` and `bats tests/release/docs_commands.bats`; all pass.
