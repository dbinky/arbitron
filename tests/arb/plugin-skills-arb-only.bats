#!/usr/bin/env bats
#
# Every Arbitron plugin skill drives the server through arb and names no MCP
# tool or MCP fallback.

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "every plugin skill names real arb commands and no MCP tool" {
  [ -f plugin/skills/workflow-running/SKILL.md ]
  [ -f plugin/skills/workflow-authoring/SKILL.md ]
  [ -f plugin/skills/workflow-scheduling/SKILL.md ]

  [ "$(skill_front_matter plugin/skills/workflow-running/SKILL.md name)" = "workflow-running" ]
  local description
  description="$(skill_front_matter plugin/skills/workflow-running/SKILL.md description)"
  [ -n "$description" ]

  local f
  for f in plugin/skills/*/SKILL.md; do
    assert_no_mcp_tool "$f"
    assert_has "$f" "arb "
    if grep -qF -e 'MCP tool' -e 'MCP server is connected' "$f"; then
      printf '%s: names an MCP tool column or fallback\n' "$f" >&2
      return 1
    fi
  done
}
