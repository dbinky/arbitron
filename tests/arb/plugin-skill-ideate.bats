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
    index($0, fence) == 1 && /^(`+|~+)[ \t\r]*$/ { if (named) found = 1; fence = ""; next }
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

# Print the fenced goal template that follows the handoff line.
handoff_block() {
  awk '
    !seen { if ($0 == "Type this as your goal statement:") seen = 1; next }
    fence == "" { if (match($0, /^(```+|~~~+)/)) fence = substr($0, 1, RLENGTH); next }
    index($0, fence) == 1 { exit }
    { print }
  ' "$1"
}

@test "the ideate handoff check rejects a missing or broken goal block" {
  local dir="$BATS_TEST_TMPDIR/handoff-bad"
  local line='Type this as your goal statement:'
  mkdir -p "$dir"

  printf '%s\n' '```' 'one epic' '```' > "$dir/no-line.md"
  printf '%s\n' "Please $line" '```' 'one epic' '```' > "$dir/inexact-line.md"
  printf '%s\n' '```' 'one epic' '```' "$line" > "$dir/block-before.md"
  printf '%s\n' "$line" 'Ship it as one epic.' > "$dir/prose-only.md"
  printf '%s\n' "$line" '```' 'Ship it.' '```' 'one epic' > "$dir/epic-outside.md"
  printf '%s\n' "$line" '```' 'one epic' > "$dir/unclosed.md"
  printf '%s\n' "$line" '````' 'one epic' '```' > "$dir/short-close.md"
  printf '%s\n' "$line" '```' 'one epic' '```bash' > "$dir/info-close.md"
  : > "$dir/empty.md"

  local f
  for f in no-line inexact-line block-before prose-only epic-outside unclosed \
    short-close info-close empty missing; do
    run assert_handoff_names_one_epic "$dir/$f.md"
    if [ "$status" -eq 0 ]; then
      printf 'accepted %s\n' "$f" >&2
      return 1
    fi
  done
}

@test "the ideate handoff check accepts tilde, long and padded fences" {
  local dir="$BATS_TEST_TMPDIR/handoff-good"
  local line='Type this as your goal statement:'
  mkdir -p "$dir"

  printf '%s\n' "$line" '~~~markdown' 'one epic' '~~~' > "$dir/tilde.md"
  printf '%s\n' "$line" '````' '```' 'one epic' '````' > "$dir/long.md"
  printf '%s\n' "$line" '```' 'one epic' '```  ' > "$dir/padded.md"

  local f
  for f in tilde long padded; do
    run assert_handoff_names_one_epic "$dir/$f.md"
    [ "$status" -eq 0 ]
  done
}

@test "the ideate skill prints nothing after the goal block" {
  local f=plugin/skills/ideate/SKILL.md
  [ "$(grep -cxF 'Type this as your goal statement:' "$f")" -eq 1 ]
  [ "$(tail -n 1 "$f")" = '```' ]
}

@test "the ideate goal template keeps the five sections and the stop rules" {
  local block="$BATS_TEST_TMPDIR/goal-block.md"
  handoff_block plugin/skills/ideate/SKILL.md > "$block"

  assert_sections_in_order "$block" Goal Rules "Stop conditions" "Done when" "Extension points"
  assert_has "$block" 'as one epic'
  assert_has "$block" 'never invent a contract'
  assert_has "$block" 'outgrows one epic'
}

@test "the ideate skill links the idea doc skeleton without copying it" {
  local f=plugin/skills/ideate/SKILL.md
  local skeleton=samples/_lib/idea-doc-skeleton.md
  [ -s "$skeleton" ]

  local heading count=0
  while IFS= read -r heading; do
    count=$((count + 1))
    if grep -qxF -- "$heading" "$f"; then
      printf 'copied skeleton heading: %s\n' "$heading" >&2
      return 1
    fi
  done < <(grep '^## ' "$skeleton")
  [ "$count" -gt 0 ]
}

@test "the ideate skill asks for a default on open questions and waits to write" {
  local f=plugin/skills/ideate/SKILL.md
  assert_has "$f" 'give each open question a default'
  assert_has "$f" 'docs/ideas/<slug>.md'
  assert_has "$f" 'make it happen'
  assert_has "$f" 'One question at a time'
}

@test "the ideate handoff follows the goal skill's full procedure" {
  local f=plugin/skills/ideate/SKILL.md
  assert_links "$f" ../goal/SKILL.md
  assert_has "$f" 'Follow the whole [`goal` skill]'
  assert_has "$f" 'Gather the objective'
  assert_has "$f" 'constraints'
  assert_has "$f" 'evidence that proves'
  assert_has "$f" 'stop conditions'
  assert_has "$f" 'Once the owner agrees'

  local block="$BATS_TEST_TMPDIR/goal-block.md"
  handoff_block "$f" > "$block"
  assert_has "$block" 'Any other standing constraint the owner names'
  assert_has "$block" 'Any other condition the owner names'
  assert_has "$block" 'rather than accepting a weaker panel'
}
