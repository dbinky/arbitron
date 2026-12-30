#!/usr/bin/env bats

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "the goal skill file loads and names the five sections and the handoff line" {
  [ -f plugin/skills/goal/SKILL.md ]

  local f=plugin/skills/goal/SKILL.md
  local name description
  name="$(skill_front_matter "$f" name)" || return 1
  [ "$name" = "goal" ]
  description="$(skill_front_matter "$f" description)" || return 1
  printf '%s' "$description" | grep -qi "goal statements"

  assert_sections_in_order "$f" Goal Rules "Stop conditions" "Done when" "Extension points"
  assert_has "$f" "Type this as your goal statement:"
  assert_links "$f" docs/method/rules.md docs/method/cycle.md
  assert_no_mcp_tool "$f"
}

@test "the plugin skill helper rejects an MCP tool name" {
  local dir="$BATS_TEST_TMPDIR/mcp-tools"
  mkdir -p "$dir"

  printf '%s\n' 'mcp__arbitron__instance_get' > "$dir/prefix.md"
  run assert_no_mcp_tool "$dir/prefix.md"
  [ "$status" -ne 0 ]

  printf '%s\n' 'instance_get' > "$dir/bare.md"
  run assert_no_mcp_tool "$dir/bare.md"
  [ "$status" -ne 0 ]

  printf '%s\n' 'use `arb instance get` to inspect the run' > "$dir/arb.md"
  run assert_no_mcp_tool "$dir/arb.md"
  [ "$status" -eq 0 ]
}

@test "the plugin skill helper rejects missing and malformed front matter" {
  local dir="$BATS_TEST_TMPDIR/front-matter"
  mkdir -p "$dir"

  run skill_front_matter "$dir/missing.md" name
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/missing.md"

  printf '%s\n' '# No front matter' > "$dir/no-front.md"
  run skill_front_matter "$dir/no-front.md" name
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/no-front.md"

  printf '%s\n' '---' 'name: goal' > "$dir/unterminated.md"
  run skill_front_matter "$dir/unterminated.md" name
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/unterminated.md"

  printf '%s\n' '---' 'name: goal' '---' > "$dir/no-key.md"
  run skill_front_matter "$dir/no-key.md" description
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/no-key.md"

  printf '%s\n' '---' 'description: "unterminated' '---' > "$dir/bad-quote.md"
  run skill_front_matter "$dir/bad-quote.md" description
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/bad-quote.md"

  printf '%s\n' '---' "name: 'unterminated" '---' > "$dir/bad-single.md"
  run skill_front_matter "$dir/bad-single.md" name
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/bad-single.md"

  printf '%s\n' '---' 'name: "goal" unexpected' '---' > "$dir/trailing-double.md"
  run skill_front_matter "$dir/trailing-double.md" name
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/trailing-double.md"

  printf '%s\n' '---' "name: 'goal' unexpected" '---' > "$dir/trailing-single.md"
  run skill_front_matter "$dir/trailing-single.md" name
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "$dir/trailing-single.md"
}

@test "the plugin skill helper reads front matter values and edge cases" {
  local dir="$BATS_TEST_TMPDIR/front-matter-values"
  mkdir -p "$dir"

  cat > "$dir/plain.md" <<'SKILL'
---
name: goal # trailing comment
description: first line
  second line
---
SKILL
  [ "$(skill_front_matter "$dir/plain.md" name)" = "goal" ]
  [ "$(skill_front_matter "$dir/plain.md" description)" = "first line second line" ]

  cat > "$dir/quoted.md" <<'SKILL'
---
name: 'goal''s skill' # trailing comment
description: "say \"hi\"" # trailing comment
literal: "a \\n b"
---
SKILL
  [ "$(skill_front_matter "$dir/quoted.md" name)" = "goal's skill" ]
  [ "$(skill_front_matter "$dir/quoted.md" description)" = 'say "hi"' ]
  [ "$(skill_front_matter "$dir/quoted.md" literal)" = 'a \n b' ]

  cat > "$dir/block.md" <<'SKILL'
---
name: goal
description: |
  line one
  line two
folded: >
  joined
  together
---
SKILL
  [ "$(skill_front_matter "$dir/block.md" description)" = $'line one\nline two' ]
  [ "$(skill_front_matter "$dir/block.md" folded)" = "joined together" ]
}

@test "the plugin skill helper parses multiline quoted values, quoted keys and YAML comments" {
  local dir="$BATS_TEST_TMPDIR/front-matter-valid"
  mkdir -p "$dir"

  cat > "$dir/multiline-quoted.md" <<'SKILL'
---
name: goal
description: "Write goal statements
  for any objective"
single: 'Write goal statements
  for any objective'
---
SKILL
  [ "$(skill_front_matter "$dir/multiline-quoted.md" description)" = "Write goal statements for any objective" ]
  [ "$(skill_front_matter "$dir/multiline-quoted.md" single)" = "Write goal statements for any objective" ]

  cat > "$dir/quoted-keys.md" <<'SKILL'
---
"name": goal
'description': "Write goal statements for any objective"
---
SKILL
  [ "$(skill_front_matter "$dir/quoted-keys.md" name)" = "goal" ]
  [ "$(skill_front_matter "$dir/quoted-keys.md" description)" = "Write goal statements for any objective" ]

  cat > "$dir/indented-comments.md" <<'SKILL'
---
name: goal
description: Write goal statements for any objective
  # this comment must not become part of the value
notes: first line
  # another comment
---
SKILL
  [ "$(skill_front_matter "$dir/indented-comments.md" description)" = "Write goal statements for any objective" ]
  [ "$(skill_front_matter "$dir/indented-comments.md" notes)" = "first line" ]
}

@test "the plugin skill helper rejects missing, out-of-order sections and literals" {
  local dir="$BATS_TEST_TMPDIR/sections"
  mkdir -p "$dir"

  printf '%s\n' '## Goal' '## Rules' '## Stop conditions' '## Extension points' '## Done when' > "$dir/order.md"
  run assert_sections_in_order "$dir/order.md" Goal Rules "Stop conditions" "Done when" "Extension points"
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "## Extension points"

  printf '%s\n' '## Rules extra' > "$dir/partial-heading.md"
  run assert_sections_in_order "$dir/partial-heading.md" Rules
  [ "$status" -ne 0 ]

  run assert_sections_in_order "$dir/missing.md" Goal
  [ "$status" -ne 0 ]

  printf '%s\n' 'fixed .* literal and - dash' > "$dir/literal.md"
  run assert_has "$dir/literal.md" '.*'
  [ "$status" -eq 0 ]
  run assert_has "$dir/literal.md" 'literal and -'
  [ "$status" -eq 0 ]
  run assert_has "$dir/literal.md" '.+'
  [ "$status" -ne 0 ]
  run assert_has "$dir/missing.md" '.*'
  [ "$status" -ne 0 ]
}

@test "the plugin skill helper rejects missing and non-matching links" {
  local dir="$BATS_TEST_TMPDIR/links"
  mkdir -p "$dir"

  printf '%s\n' 'see [rules](docs/method/rules.md "Rules") and [cycle](<../../../docs/method/cycle.md#capacity>)' > "$dir/ok.md"
  run assert_links "$dir/ok.md" docs/method/rules.md docs/method/cycle.md
  [ "$status" -eq 0 ]

  printf '%s\n' 'plain docs/method/rules.md is not a link' > "$dir/plain.md"
  run assert_links "$dir/plain.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' 'see [rules](docs/method/rules.md.old)' > "$dir/wrong.md"
  run assert_links "$dir/wrong.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' 'rules](docs/method/rules.md)' > "$dir/malformed.md"
  run assert_links "$dir/malformed.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' '[rules] text ](docs/method/rules.md)' > "$dir/malformed-split.md"
  run assert_links "$dir/malformed-split.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' '\[rules](docs/method/rules.md) is escaped' > "$dir/escaped.md"
  run assert_links "$dir/escaped.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' '[rules\](docs/method/rules.md)' > "$dir/escaped-close.md"
  run assert_links "$dir/escaped-close.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' '![rules](docs/method/rules.md)' > "$dir/image.md"
  run assert_links "$dir/image.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' 'see [rules](docs/method/rules.md not a title)' > "$dir/bad-title.md"
  run assert_links "$dir/bad-title.md" docs/method/rules.md
  [ "$status" -ne 0 ]

  printf '%s\n' 'see [rules](docs/method/rules.md)' > "$dir/one.md"
  run assert_links "$dir/one.md" docs/method/rules.md docs/method/cycle.md
  [ "$status" -ne 0 ]
  printf '%s' "$output" | grep -qF "docs/method/cycle.md"

  run assert_links "$dir/missing.md" docs/method/rules.md
  [ "$status" -ne 0 ]
}

@test "the plugin skill helper checks MCP tool names as whole words" {
  local dir="$BATS_TEST_TMPDIR/mcp-words"
  mkdir -p "$dir"

  printf '%s\n' 'my_instance_get and instance-get are not MCP tools' > "$dir/safe.md"
  run assert_no_mcp_tool "$dir/safe.md"
  [ "$status" -eq 0 ]

  printf '%s\n' 'call instance_get now' > "$dir/middle.md"
  run assert_no_mcp_tool "$dir/middle.md"
  [ "$status" -ne 0 ]

  printf '%s\n' '`workflow_list_files`.' > "$dir/quoted.md"
  run assert_no_mcp_tool "$dir/quoted.md"
  [ "$status" -ne 0 ]

  local i
  for ((i = 0; i < 10000; i++)); do printf '%s\n' 'instance_get'; done > "$dir/many.md"
  if (set -o pipefail; assert_no_mcp_tool "$dir/many.md" > "$dir/many.out" 2>&1); then
    printf 'assert_no_mcp_tool missed an MCP tool in a large file\n' >&2
    return 1
  fi
  grep -qF "$dir/many.md" "$dir/many.out"

  run assert_no_mcp_tool "$dir/missing.md"
  [ "$status" -ne 0 ]
}

@test "the goal skill names the arb state commands" {
  local f=plugin/skills/goal/SKILL.md
  assert_has "$f" '`arb instance list`'
  assert_has "$f" '`arb instance get <instance-id>`'
}

@test "the goal skill links only existing method docs" {
  local f=plugin/skills/goal/SKILL.md
  local path
  for path in \
    docs/method/rules.md \
    docs/method/cycle.md \
    docs/method/extensions.md \
    docs/method/roles.md \
    docs/method/shared-server.md \
    docs/method/decision-requests.md; do
    [ -f "$path" ]
    run assert_links "$f" "$path"
    [ "$status" -eq 0 ]
  done
}

@test "the goal skill uses authoritative method doc URLs in the skill and template" {
  local f=plugin/skills/goal/SKILL.md
  local base='https://github.com/dbinky/arbitron/blob/main/docs/method'
  local path
  for path in \
    rules.md \
    cycle.md \
    extensions.md \
    roles.md \
    shared-server.md \
    decision-requests.md; do
    run assert_links "$f" "$base/$path"
    [ "$status" -eq 0 ]
  done
  ! grep -qF '../../../docs/method' "$f" || false
  ! grep -qE '(^|[^A-Za-z0-9_/-])docs/method/' "$f" || false
}
