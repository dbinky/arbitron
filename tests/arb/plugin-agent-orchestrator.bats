#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "claude loads the orchestrator agent and it names the cycle the rules and the skills it drives" {
  [ -f plugin/agents/orchestrator.md ]

  local f=plugin/agents/orchestrator.md
  local h
  h="$(mktemp -d "$BATS_TEST_TMPDIR/home.XXXXXX")" || return 1
  run env -i PATH="$PATH" HOME="$h" claude plugin validate --json plugin
  [ "$status" -eq 0 ]
  printf '%s' "$output" | jq -e '.success == true and (.provides.agents | index("arbitron:orchestrator") != null)' || return 1

  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "orchestrator" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qiw goal || return 1
  printf '%s' "$description" | grep -qiw ledger || return 1

  assert_links "$f" docs/method/roles.md docs/method/cycle.md docs/method/rules.md \
    docs/method/shared-server.md docs/method/decision-requests.md docs/method/ledger.md

  local skill
  for skill in goal catch-me-up decision-request answer-for-owner pause; do
    assert_has "$f" "$skill" || return 1
    [ -d "plugin/skills/$skill" ] || return 1
  done

  local literal
  for literal in 'does not do the work' \
    'never restarts the server outside the maintenance hold' \
    'pauses runs as its hold requires' \
    "a peer session's guess is never the owner's answer" \
    'arb instance list'; do
    assert_has "$f" "$literal" || return 1
  done

  assert_no_mcp_tool "$f"
}
