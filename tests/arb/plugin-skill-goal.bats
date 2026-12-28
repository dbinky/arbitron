#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the goal skill file loads and names the five sections and the handoff line" {
  [ -f plugin/skills/goal/SKILL.md ]

  local f=plugin/skills/goal/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "goal" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "goal statements"

  assert_sections_in_order "$f" Goal Rules "Stop conditions" "Done when" "Extension points"
  assert_has "$f" "Type this as your goal statement:"
  assert_links "$f" docs/method/rules.md docs/method/cycle.md
  assert_no_mcp_tool "$f"
}

@test "the plugin skill helper rejects an MCP tool name" {
  local dir="$BATS_TEST_TMPDIR/mcp-tools"
  mkdir -p "$dir"

  printf '%s\n' 'mcp__arbitron__instance_get' > "$dir/prefix.md"
  run assert_no_mcp_tool "$dir/prefix.md"
  [ "$status" -ne 0 ]

  printf '%s\n' 'instance_get' > "$dir/bare.md"
  run assert_no_mcp_tool "$dir/bare.md"
  [ "$status" -ne 0 ]

  printf '%s\n' 'use `arb instance get` to inspect the run' > "$dir/arb.md"
  run assert_no_mcp_tool "$dir/arb.md"
  [ "$status" -eq 0 ]
}
