#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the answer-for-owner skill file loads and names the six steps and the interactive commands" {
  [ -f plugin/skills/answer-for-owner/SKILL.md ]

  local f=plugin/skills/answer-for-owner/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "answer-for-owner" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "interactive .*step"

  assert_links "$f" docs/method/cycle.md docs/method/roles.md \
    docs/method/decision-requests.md
  assert_has "$f" 'arb interactive history'
  assert_has "$f" 'arb interactive send'
  assert_has "$f" 'arb instance get'
  assert_has "$f" '`decision-request` skill'
  assert_sections_in_order "$f" "Read the step" "Find the record" Answer "Mark provisional" Escalate Journal
  assert_has "$f" 'cites the record'
  assert_has "$f" 'provisional'
  assert_has "$f" 'becomes a decision request'
  assert_no_mcp_tool "$f"
}
