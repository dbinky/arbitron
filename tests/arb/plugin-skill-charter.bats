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
    state == 1 {
      if ($0 ~ /^```/) { match($0, /^`+/); open = RLENGTH; state = 2 } else { state = 0 }
      next
    }
    state == 2 && /^```+[ \t]*$/ && match($0, /^`+/) && RLENGTH >= open {
      if (named) found = 1
      state = 0
      next
    }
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

# handoff_fixture <name> <line>...: write the lines to a file and print its path.
handoff_fixture() {
  local file="$BATS_TEST_TMPDIR/$1.md"
  shift
  printf '%s\n' "$@" > "$file"
  printf '%s\n' "$file"
}

@test "the charter handoff check accepts a closed block that names the whole charter" {
  local line='Type this as your goal statement:'
  run assert_handoff "$(handoff_fixture plain "$line" '' '```markdown' 'Deliver the whole charter.' '```')"
  [ "$status" -eq 0 ]
  run assert_handoff "$(handoff_fixture nested "$line" '````markdown' '```' 'x' '```' 'the whole charter' '````')"
  [ "$status" -eq 0 ]
}

@test "the charter handoff check rejects a missing or malformed handoff" {
  local line='Type this as your goal statement:' f
  local fence='```'
  for f in \
    "$BATS_TEST_TMPDIR/absent.md" \
    "$(handoff_fixture no-line "$fence" 'whole charter' "$fence")" \
    "$(handoff_fixture indented "  $line" "$fence" 'whole charter' "$fence")" \
    "$(handoff_fixture line-last 'whole charter' "$line")" \
    "$(handoff_fixture prose-between "$line" 'whole charter' "$fence" 'whole charter' "$fence")" \
    "$(handoff_fixture unclosed "$line" "$fence" 'whole charter')" \
    "$(handoff_fixture wrong-unit "$line" "$fence" 'one epic' "$fence" 'whole charter')" \
    "$(handoff_fixture short-close "$line" '````' 'whole charter' "$fence")"; do
    run assert_handoff "$f"
    [ "$status" -ne 0 ] || { echo "accepted: $f"; return 1; }
  done
}

# The goal template is the fenced block that follows the handoff line.
handoff_template() {
  awk '
    $0 == "Type this as your goal statement:" { seen = 1; next }
    seen && !open && /^```/ { open = 1; next }
    open && /^```[ \t]*$/ { exit }
    open
  ' "$1"
}

# The skill prints the handoff last: the final non-blank line closes a fence.
assert_ends_with_fence() {
  awk 'NF { last = $0 } END { exit(last ~ /^```+[ \t]*$/ ? 0 : 1) }' "$1"
}

# Every method document the skill links to on main exists in this repository.
assert_method_links_exist() {
  local path count=0
  while IFS= read -r path; do
    count=$((count + 1))
    [ -f "$path" ] || { printf 'linked file does not exist: %s\n' "$path" >&2; return 1; }
  done < <(grep -oE 'blob/main/[^)#]+' "$1" | sed 's|^blob/main/||')
  [ "$count" -gt 0 ]
}

@test "the charter goal template keeps the goal skill's five sections in order" {
  local template="$BATS_TEST_TMPDIR/template.md"
  handoff_template plugin/skills/charter/SKILL.md > "$template"
  local -a sections=(Goal Rules "Stop conditions" "Done when" "Extension points")
  assert_sections_in_order "$template" "${sections[@]}"
  assert_sections_in_order plugin/skills/goal/SKILL.md "${sections[@]}"

  run assert_sections_in_order "$(handoff_fixture swapped '## Goal' '## Stop conditions' '## Rules' '## Done when' '## Extension points')" "${sections[@]}"
  [ "$status" -ne 0 ]
}

@test "the charter skill prints nothing after the goal handoff" {
  assert_ends_with_fence plugin/skills/charter/SKILL.md

  run assert_ends_with_fence "$(handoff_fixture trailing '```' 'x' '```' 'One more thing.')"
  [ "$status" -ne 0 ]
  run assert_ends_with_fence "$(handoff_fixture empty '')"
  [ "$status" -ne 0 ]
}

@test "the charter skill links only method documents that exist" {
  assert_method_links_exist plugin/skills/charter/SKILL.md

  run assert_method_links_exist "$(handoff_fixture dead '[x](https://github.com/dbinky/arbitron/blob/main/docs/method/no-such.md)')"
  [ "$status" -ne 0 ]
  run assert_method_links_exist "$(handoff_fixture none 'no links')"
  [ "$status" -ne 0 ]
}
