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

@test "the catch-me-up skill reports a missing book or unreadable source instead of guessing" {
  local f=plugin/skills/catch-me-up/SKILL.md
  assert_has "$f" "If a book is missing, say so in the report instead of guessing"
  assert_has "$f" "If a source could not be read, say so"
  assert_has "$f" 'write "Nothing"'
}

@test "the catch-me-up skill falls back to the default ledger only when the methodology doc names none" {
  local f=plugin/skills/catch-me-up/SKILL.md
  assert_has "$f" "Only when the methodology doc names no location"
  assert_links "$f" \
    https://github.com/dbinky/arbitron/blob/main/docs/method/extensions.md \
    https://github.com/dbinky/arbitron/blob/main/docs/method/ledger.md \
    https://github.com/dbinky/arbitron/blob/main/docs/method/decision-requests.md
}

@test "the catch-me-up skill reports disagreeing sources and does not trust memory over the record" {
  local f=plugin/skills/catch-me-up/SKILL.md
  assert_has "$f" "written record wins"
  assert_has "$f" "report both and say which is newer"
}

@test "the catch-me-up skill asks for pull request links and check status" {
  local f=plugin/skills/catch-me-up/SKILL.md
  # Plain gh pr list prints neither a link nor the check status the report needs.
  grep -qE 'gh pr list [^`]*--json [a-zA-Z,]*url' "$f"
  grep -qE 'gh pr list [^`]*--json [a-zA-Z,]*statusCheckRollup' "$f"
}

@test "the catch-me-up skill does not silently drop entries past a list limit" {
  local f=plugin/skills/catch-me-up/SKILL.md
  # gh pr list stops at 30 by default; arb instance list returns one page.
  grep -qE 'gh pr list [^`]*--limit [0-9]+' "$f"
  assert_has "$f" "say that the list may be cut off"
}

@test "the catch-me-up skill scopes runs to the project by its ownership convention" {
  local f=plugin/skills/catch-me-up/SKILL.md
  assert_links "$f" https://github.com/dbinky/arbitron/blob/main/docs/method/shared-server.md
  assert_has "$f" "workflow prefix or launch token"
  assert_has "$f" "Report and recommend actions only for this project's runs"
  assert_has "$f" "If no convention is named, say that run ownership is unconfirmed"
}

@test "the catch-me-up skill detects a truncated instance listing despite dismissed runs" {
  local f=plugin/skills/catch-me-up/SKILL.md
  grep -qE 'arb instance list --include-dismissed --limit 500 --offset' "$f"
  assert_has "$f" "Keep paging until a page holds fewer than 500 runs"
  assert_has "$f" "say that run coverage is incomplete"
}
