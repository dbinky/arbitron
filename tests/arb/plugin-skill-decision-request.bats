#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the decision-request skill file loads and names the draft publish and close steps" {
  [ -f plugin/skills/decision-request/SKILL.md ]

  local f=plugin/skills/decision-request/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "decision-request" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "decision requests"

  assert_links "$f" docs/method/decision-requests.md docs/method/rules.md \
    docs/decision-requests/_template.html
  assert_sections_in_order "$f" Draft Publish Close
  assert_has "$f" 'DR-<nnn>-<project>-<decision-name>.html'
  assert_has "$f" 'Answers to DR-'
  assert_has "$f" 'scripts/ops/redaction-check.sh'
  assert_has "$f" 'arb instance get'
  assert_has "$f" "only the project's writer numbers, publishes and closes"
  assert_has "$f" 'originate with the owner'
  assert_has "$f" 'default after 24 hours'
  assert_has "$f" 'still waits for the owner'
  assert_no_mcp_tool "$f"
}
