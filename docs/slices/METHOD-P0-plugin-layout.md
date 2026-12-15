---
slice: METHOD-P0-plugin-layout
title: The Arbitron plugin installs in Claude Code
root_test: samples:TestPluginLayout_Root
entry_point: TestPluginLayout_Root
scope_paths: [plugin/, samples/, tests/release/docs_commands.bats, .github/workflows/installers.yml, docs/slices/METHOD-P0-plugin-layout.md]
produces: [TestPluginLayout_Root]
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

The plugin has no Go code, so the entry point is the layout check itself: the
loader that consumes these files is Claude Code, outside this repository.

The scope names `samples/` because the root test lives in that package; the
only files this slice writes there are `samples/plugin_layout_test.go` and the
skill paths in `samples/arb_repairs_doc_test.go`.

## Task 1: Move the plugin to the loadable layout

- [ ] Add `samples:TestPluginLayout_Root` in `samples/plugin_layout_test.go`. It reads files only, relative to the repo root, and asserts: `plugin/.claude-plugin/plugin.json` parses, has `name` "arbitron", a semver `version`, and `author` as an object with a non-empty `name`; every directory under `plugin/skills/` holds a `SKILL.md` whose front matter has a `name` equal to the directory name and a non-empty `description`; no `*.md` file sits directly in `plugin/skills/`; `workflow-authoring`, `workflow-running` and `workflow-scheduling` are all present; `plugin/.mcp.json` parses and has `mcpServers.arbitron` with `command` "arbitron" and `args` ["mcp"]; `plugin/plugin.json` and `plugin/mcp/` no longer exist.
- [ ] Run `go test ./samples/ -run TestPluginLayout_Root -count=1` and confirm it fails.
- [ ] `git mv plugin/plugin.json plugin/.claude-plugin/plugin.json` and set `author` to `{"name": "dbinky"}`; keep every other field.
- [ ] `git mv` each `plugin/skills/<name>.md` to `plugin/skills/<name>/SKILL.md`, unchanged.
- [ ] Replace `plugin/mcp/arbitron.json` with `plugin/.mcp.json`: `{"mcpServers": {"arbitron": {"command": "arbitron", "args": ["mcp"]}}}`.
- [ ] Update the skill paths in `samples/arb_repairs_doc_test.go`, `tests/release/docs_commands.bats` and the `paths` filters of `.github/workflows/installers.yml` (both occurrences of `plugin/skills/workflow-running.md`).
- [ ] Run `go test ./samples/ -count=1` and `bats tests/release/docs_commands.bats`; both pass.
