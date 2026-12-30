#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

# The exact handoff line, then (blank lines aside) a closed fenced block
# holding the goal template, which names the whole charter.
# Kept outside the @test block: the wiring gate refuses a bare closing brace in it.
assert_handoff() {
  awk '
    $0 == "Type this as your goal statement:" { state = 1; named = 0; next }
    state == 1 && /^[ \t]*$/ { next }
    state == 1 { if ($0 ~ /^```/) { state = 2 } else { state = 0 }; next }
    state == 2 && /^```[ \t]*$/ { if (named) found = 1; state = 0; next }
    state == 2 && /whole charter/ { named = 1 }
    END { exit(found ? 0 : 1) }
  ' "$1"
}

@test "the charter skill file loads and names the four document kinds the precedence and the goal handoff" {
  [ -f plugin/skills/charter/SKILL.md ]

  local f=plugin/skills/charter/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "charter" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qiE "new product|several shippable increments"

  local literal
  for literal in charter increment phase methodology anti-goals \
    'who decides' needed-by default 'charter > increment > phase' \
    'arb instance list' '`goal` skill'; do
    assert_has "$f" "$literal" || return 1
  done
  assert_links "$f" docs/method/extensions.md

  assert_handoff "$f" || return 1

  assert_no_mcp_tool "$f"
}
