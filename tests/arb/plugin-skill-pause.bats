#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the pause skill file loads and names the hold the seven steps and resume before release" {
  [ -f plugin/skills/pause/SKILL.md ]

  local f=plugin/skills/pause/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "pause" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "maintenance flag"

  assert_links "$f" docs/method/shared-server.md
  assert_has "$f" '~/.arbitron/maintenance'
  assert_has "$f" 'arb instance list'
  assert_has "$f" 'arb instance pause'
  assert_has "$f" 'arb instance resume'
  assert_has "$f" 'arb instance get'
  assert_sections_in_order "$f" Hold Pause Drain Act Resume Release Reconcile

  local literal
  for literal in '"paused"' '"hold"' '--hold' '--include-dismissed' \
    'parentInstanceId' 'createdAt' '--state' '--offset' \
    'until a page comes back empty' 'parents first' \
    'a courtesy, not a safeguard' 'no paused ancestor' 'not accounted for' \
    'goes back to the queue' 'an observation, not a complete inventory' \
    'a change observed between those two times' \
    'the session that owns promotion' 'queue.holdflagpath' \
    'ran during the change' 'finished during the change' \
    'the sets of paused and queued runs' \
    'while its own flag still stands' 'most recently recorded first' \
    'left untouched' 'never resumes it another way' \
    'refused the keyed resume' 'outcome unknown' 'infers nothing' \
    'unconfirmed' 'ends the maintenance work' 'Resume has not begun' \
    'still pending under its key' \
    'best-effort' 'the cascade missed' 'abandons the change' \
    'could not check' 'terminal' \
    'never removes a flag another session wrote' 'never resumes them'; do
    assert_has "$f" "$literal" || return 1
  done

  if grep -qF -- updatedAt "$f"; then echo "found updatedAt"; return 1; fi
  if grep -qF -- ambiguous "$f"; then echo "found ambiguous"; return 1; fi
  assert_no_mcp_tool "$f"
}
