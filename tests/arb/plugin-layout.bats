#!/usr/bin/env bats
#
# The Arbitron plugin and the repository marketplace use the layout Claude Code
# loads: plugin/.claude-plugin/plugin.json, skills/<name>/SKILL.md and
# plugin/.mcp.json under mcpServers, plus .claude-plugin/marketplace.json at the
# repository root. The real claude CLI validates the manifests with a fresh
# empty HOME and no inherited environment.

claude_isolated() {
  local h rc=0
  h="$(mktemp -d)"
  env -i PATH="$PATH" HOME="$h" claude "$@" || rc=$?
  rm -rf "$h"
  return "$rc"
}

skill_front_matter() {
  awk '
    NR == 1 && $0 == "---" { on = 1; next }
    on && $0 == "---" { closed = 1; exit }
    on { print }
    END { if (!closed) exit 1 }
  ' "$1"
}

@test "claude loads the arbitron plugin from its manifest with every skill directory" {
  cd "$BATS_TEST_DIRNAME/../.." || return 1

  jq -e '
    .name == "arbitron" and
    (.version | type == "string" and test("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\\.[0-9A-Za-z-]+)*)?(\\+[0-9A-Za-z-]+(\\.[0-9A-Za-z-]+)*)?$")) and
    (.author | type == "object" and (.name | type == "string" and length > 0))
  ' \
    plugin/.claude-plugin/plugin.json

  run claude_isolated plugin validate --json plugin
  [ "$status" -eq 0 ]
  local report="$output"
  printf '%s' "$report" | jq -e '.success == true and (.manifest.errors == [])'

  local expected actual
  expected="$(find plugin/skills -mindepth 1 -maxdepth 1 -type d -printf '%f\n' | LC_ALL=C sort | sed 's/^/arbitron:/')"
  actual="$(printf '%s' "$report" | jq -r '.provides.skills | sort | .[]')"
  [ "$actual" = "$expected" ]
  for skill in arbitron:workflow-authoring arbitron:workflow-running arbitron:workflow-scheduling; do
    printf '%s\n' "$actual" | grep -qxF "$skill"
  done

  printf '%s' "$report" | jq -e '.provides.mcpServers == [
    {"name": "arbitron", "type": "stdio", "target": "arbitron", "args": ["mcp"]}
  ]'
}

@test "claude loads the repository marketplace that lists the plugin" {
  cd "$BATS_TEST_DIRNAME/../.." || return 1

  run claude_isolated plugin validate --json .
  [ "$status" -eq 0 ]
  printf '%s' "$output" | jq -e '.success == true and .manifest.type == "marketplace"'

  jq -e '.plugins | length == 1 and .[0].name == "arbitron" and .[0].source == "./plugin"' \
    .claude-plugin/marketplace.json
}

@test "the plugin files use the loadable layout" {
  cd "$BATS_TEST_DIRNAME/../.." || return 1

  local dirs
  dirs="$(find plugin/skills -mindepth 1 -maxdepth 1 -type d -print)"
  [ -n "$dirs" ]

  [ -z "$(find plugin/skills -mindepth 1 -maxdepth 1 -type f -name '*.md' -print -quit)" ]

  local dir name desc
  while IFS= read -r dir; do
    [ -f "$dir/SKILL.md" ] || return 1
    name="$(skill_front_matter "$dir/SKILL.md" | sed -n 's/^name:[[:space:]]*//p' | head -n 1)"
    desc="$(skill_front_matter "$dir/SKILL.md" | sed -n 's/^description:[[:space:]]*//p' | head -n 1)"
    [ "$name" = "$(basename "$dir")" ] || return 1
    [ -n "$desc" ] || return 1
  done <<< "$dirs"

  jq -e '.mcpServers.arbitron.command == "arbitron" and .mcpServers.arbitron.args == ["mcp"]' \
    plugin/.mcp.json

  [ ! -e plugin/plugin.json ]
  [ ! -e plugin/mcp ]
}
