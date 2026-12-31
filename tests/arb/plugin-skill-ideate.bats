#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

# The handoff line is followed by a closed fenced block naming one epic.
# Kept outside the @test block: the wiring gate refuses a "}" word inside it.
assert_handoff_names_one_epic() {
  awk '
    !seen { if ($0 == "Type this as your goal statement:") seen = 1; next }
    fence == "" { if (match($0, /^(```+|~~~+)/)) { fence = substr($0, 1, RLENGTH); named = 0 } next }
    index($0, fence) == 1 { if (named) found = 1; fence = ""; next }
    /one epic/ { named = 1 }
    END { exit(found ? 0 : 1) }
  ' "$1"
}

@test "the ideate skill file loads and names the shared idea doc template and the goal handoff" {
  [ -f plugin/skills/ideate/SKILL.md ]

  local f=plugin/skills/ideate/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "ideate" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "one feature in an existing product"

  assert_links "$f" samples/_lib/idea-doc-skeleton.md
  assert_has "$f" 'arb workflow list'
  assert_has "$f" 'one epic'
  assert_has "$f" '`charter`'
  assert_has "$f" '`goal` skill'
  assert_has "$f" 'no existing product record'
  assert_has "$f" 'more than one shippable increment'
  assert_has "$f" 'taste or product-rule questions'

  assert_handoff_names_one_epic "$f"

  assert_no_mcp_tool "$f"
}
