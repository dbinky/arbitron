#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the catch-me-up skill file loads and names the ledger the commands and the five report sections" {
  [ -f plugin/skills/catch-me-up/SKILL.md ]

  local f=plugin/skills/catch-me-up/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "catch-me-up" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "ledger"
  printf '%s' "$description" | grep -qi "open pull requests"

  assert_links "$f" docs/method/ledger.md docs/method/decision-requests.md
  assert_has "$f" "gh pr list"
  assert_has "$f" "arb instance list"
  assert_has "$f" "arb instance get"
  assert_sections_in_order "$f" "Where it stands" "Waiting on the owner" "In flight" Blocked "Next actions"
  assert_has "$f" "starts, retries and cancels nothing"
  assert_has "$f" "writes nothing to the ledger"
  assert_no_mcp_tool "$f"
}
