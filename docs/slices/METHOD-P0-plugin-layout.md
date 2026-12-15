---
slice: METHOD-P0-plugin-layout
title: The Arbitron plugin installs in Claude Code
root_test: samples:TestPluginLayout_Root
entry_point: TestPluginLayout_Root
scope_paths: [plugin/, .claude-plugin/marketplace.json, samples/, tests/release/docs_commands.bats, .github/workflows/installers.yml, docs/slices/METHOD-P0-plugin-layout.md]
produces: [TestPluginLayout_Root]
consumes: [scripts/ci/claude-cli-check.sh]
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
section 1) installs the plugin with `/plugin marketplace add dbinky/arbitron`.
That command reads a marketplace catalog at the repository root,
`.claude-plugin/marketplace.json`, so this slice adds one, listing the plugin
with `"source": "./plugin"`.

The plugin has no Go code. Its loader is Claude Code, so the root test runs
Claude Code's own loader, `claude plugin validate --json <dir>`, which reads a
plugin or marketplace the way an install does and reports what it provides
(`.provides.skills`, `.provides.mcpServers`) without starting Arbitron or
needing a login. It runs with an empty temporary `HOME`, so no user
configuration or installed plugin can affect it. The gate's dev tools image
ships the `claude` CLI (`deploy/dev/Dockerfile`, `CLAUDE_CODE_VERSION`), and
CI's `test` job installs the same pinned version (slice METHOD-P0a, which
merges first). The Claude Code subtests therefore never skip: a missing
`claude` on PATH is a failure, in CI and in the gate alike.

The scope names `samples/` because the root test lives in that package; the
only files this slice writes there are `samples/plugin_layout_test.go` and the
skill paths in `samples/arb_repairs_doc_test.go`.

## Task 1: Move the plugin to the loadable layout

- [ ] Add `samples:TestPluginLayout_Root` in `samples/plugin_layout_test.go`, with subtests:
  1. `claude-loads-plugin`: `claude plugin validate --json ../plugin` (empty temporary `HOME`, cwd a temporary directory) exits 0, reports `success` true with no errors, and its `.provides.skills` equals exactly `arbitron:workflow-authoring`, `arbitron:workflow-running` and `arbitron:workflow-scheduling`, and `.provides.mcpServers` is exactly one server named `arbitron`, type `stdio`, target `arbitron`, args `["mcp"]`;
  2. `claude-loads-marketplace`: `claude plugin validate --json ..` (the repository root) exits 0 with `success` true and manifest type `marketplace`; and `.claude-plugin/marketplace.json` lists exactly one plugin, named `arbitron`, with `source` `./plugin`;
  3. `files`: it reads files only, relative to the repo root, and asserts: `plugin/.claude-plugin/plugin.json` parses, has `name` "arbitron", a semver `version`, and `author` as an object with a non-empty `name`; every directory under `plugin/skills/` holds a `SKILL.md` whose front matter has a `name` equal to the directory name and a non-empty `description`; no `*.md` file sits directly in `plugin/skills/`; `workflow-authoring`, `workflow-running` and `workflow-scheduling` are all present; `plugin/.mcp.json` parses and has `mcpServers.arbitron` with `command` "arbitron" and `args` ["mcp"]; `plugin/plugin.json` and `plugin/mcp/` no longer exist.
- [ ] Run `go test ./samples/ -run TestPluginLayout_Root -count=1` and confirm all three subtests fail.
- [ ] `git mv plugin/plugin.json plugin/.claude-plugin/plugin.json` and set `author` to `{"name": "dbinky"}`; keep every other field.
- [ ] `git mv` each `plugin/skills/<name>.md` to `plugin/skills/<name>/SKILL.md`, unchanged.
- [ ] Replace `plugin/mcp/arbitron.json` with `plugin/.mcp.json`: `{"mcpServers": {"arbitron": {"command": "arbitron", "args": ["mcp"]}}}`.
- [ ] Add `.claude-plugin/marketplace.json` at the repository root: `{"name": "arbitron", "owner": {"name": "dbinky"}, "metadata": {"description": "Arbitron workflow orchestration and the Arbitron Method."}, "plugins": [{"name": "arbitron", "source": "./plugin", "description": "Run, author and schedule Arbitron workflows from Claude Code."}]}`.
- [ ] Update the skill paths in `samples/arb_repairs_doc_test.go`, `tests/release/docs_commands.bats` and the `paths` filters of `.github/workflows/installers.yml` (both occurrences of `plugin/skills/workflow-running.md`).
- [ ] Run `go test ./samples/ -count=1` and `bats tests/release/docs_commands.bats`; both pass.
