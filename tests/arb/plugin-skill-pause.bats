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

# section <heading>: the text of one "## <heading>" section on a single line,
# so a rule that wraps across lines still matches. Fails on a missing section.
section() {
  awk -v want="## $1" '
    /^## / { on = ($0 == want); if (on) found = 1; next }
    on { print }
    END { exit(found ? 0 : 1) }
  ' plugin/skills/pause/SKILL.md | tr '\n' ' ' | tr -s ' '
}

# section_has <heading> <literal>...: each literal is in that section.
section_has() {
  local heading="$1" text literal
  shift
  text="$(section "$heading")" || { echo "missing section: $heading"; return 1; }
  for literal in "$@"; do
    if ! grep -qF -- "$literal" <<<"$text"; then
      echo "$heading lacks: $literal"
      return 1
    fi
  done
}

@test "the hold refuses an existing flag and creates its own exclusively" {
  section_has Hold 'only when no flag exists' 'If one exists, stop' \
    'never removes a flag another session wrote' \
    'the write fails if the file already exists' \
    'valid JSON through every update'
}

@test "the example flag is valid JSON with an owner a reason a key and no pauses" {
  local json
  json="$(sed -n '/^ *```json$/,/^ *```$/p' plugin/skills/pause/SKILL.md | sed '1d;$d')"
  [ -n "$json" ]
  jq -e '(.who | type == "string") and (.why | type == "string")
    and (.hold | type == "string") and .paused == []' <<<"$json"
}

@test "a failed sweep pauses nothing and still releases what was paused" {
  section_has Pause 'Pause nothing from it' 'do not count it toward the drain' \
    'before Act, abandon the change' 'after Act, the change is already made' \
    'go on to keyed Resume and Release for every run on the record'
}

@test "an unreadable parent stops all further pausing but not the resume" {
  section_has Pause 'If a parent cannot be read' 'pause nothing more' \
    'go on to Resume and Release for what you have paused'
}

@test "a pause is recorded before the call and each outcome settles the entry" {
  section_has Pause 'marked unconfirmed, before the call' \
    'On success, mark the entry confirmed' \
    'fails as not running, remove the entry' \
    'server error or a lost response, keep it unconfirmed'
}

@test "the drain restarts on an active run and gives up on a missed cascade" {
  section_has Drain 'at least ten seconds apart' 'each read in full' \
    'the count starts again' 'on two consecutive sweeps' 'Do not pause it' \
    'abandons the change without acting' 'goes on to Resume and Release'
}

@test "a lost flag or a failed resume is never resumed another way" {
  section_has Resume 'confirmed and unconfirmed' \
    'the flag is gone or carries another key, resume nothing more' \
    'go on to Release' 'never resumes it another way' \
    'name a cause only when that read establishes one' \
    'report the outcome unknown'
  section_has Release 'only if it still carries your key' \
    'every run left untouched'
  section_has Reconcile 'never resumes them' \
    'report your observations as incomplete'
}

@test "every pause and resume command carries the hold key and no other action is named" {
  local commands
  commands="$(tr '\n' ' ' <plugin/skills/pause/SKILL.md | grep -oE '`arb instance [^`]*`')"
  [ -n "$commands" ]
  if grep -E '(pause|resume) <' <<<"$commands" | grep -vF -- '--hold <key>'; then
    echo "unkeyed pause or resume"
    return 1
  fi
  if grep -vE '^`arb instance (list|get|pause|resume)[ `]' <<<"$commands"; then
    echo "action outside list, get, pause and resume"
    return 1
  fi
}

@test "a failed detail read of the run or an ancestor stops pausing" {
  section_has Pause 'for the run itself or an ancestor' \
    'while ordering or just before a pause' 'pause nothing more' \
    'before Act, abandon the change'
}

@test "only a server conflict is a refused resume and it does not prove the key is gone" {
  section_has Resume 'The server answers with a conflict: the run is left untouched' \
    'does not establish that your key is gone' \
    'a transport or server error' 'report the outcome unknown'
}

@test "lost ownership stops flag updates pauses and the change" {
  section_has Hold 'Before each flag update, each pause and Act' \
    'the flag is gone or carries another key' \
    'do not write the flag, pause or make the change' \
    'your own copy of the pause record' 'still pending under your key'
}

@test "a refused unconfirmed resume claims no absent pause without evidence" {
  section_has Resume \
    'For an unconfirmed entry, say it was a pause you could not confirm' \
    'only when that read establishes it' \
    'leave ownership uncertain'
}
