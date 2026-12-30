#!/usr/bin/env bats
# shellcheck disable=SC2016  # backticks in single quotes are literal markdown
#
# Every Arbitron plugin skill drives the server through arb and names no MCP
# tool or MCP fallback.

load plugin_skill

setup() {
  cd "$BATS_TEST_DIRNAME/../.." || return 1
}

@test "every plugin skill names real arb commands and no MCP tool" {
  [ -f plugin/skills/workflow-running/SKILL.md ]
  [ -f plugin/skills/workflow-authoring/SKILL.md ]
  [ -f plugin/skills/workflow-scheduling/SKILL.md ]

  [ "$(skill_front_matter plugin/skills/workflow-running/SKILL.md name)" = "workflow-running" ]
  local description
  description="$(skill_front_matter plugin/skills/workflow-running/SKILL.md description)"
  [ -n "$description" ]

  local f
  for f in plugin/skills/*/SKILL.md; do
    assert_no_mcp_tool "$f"
    assert_has "$f" "arb "
    if grep -qF -e 'MCP tool' -e 'MCP server is connected' "$f"; then
      printf '%s: names an MCP tool column or fallback\n' "$f" >&2
      return 1
    fi
  done
}

# The skills this slice moved off MCP.
converted_skills=(workflow-running workflow-authoring workflow-scheduling)

# one_line <file>: the file with every run of whitespace folded to one space, so
# a phrase that wraps across lines still matches.
one_line() {
  [ -r "$1" ] || {
    printf '%s: cannot read file\n' "$1" >&2
    return 1
  }
  tr -s '[:space:]' ' ' < "$1"
}

# assert_no_mcp_fallback <file>: no MCP tool column or MCP fallback, in any
# letter case and across line breaks.
assert_no_mcp_fallback() {
  local text
  text="$(one_line "$1")" || return 1
  if grep -qiE -e 'mcp tool' -e 'mcp server is (also )?connected' <<<"$text"; then
    printf '%s: names an MCP tool column or fallback\n' "$1" >&2
    return 1
  fi
}

# assert_install_advice <file>: the skill says to install arb when it is
# missing.
assert_install_advice() {
  local text
  text="$(one_line "$1")" || return 1
  if ! grep -qF -- "If \`arb\` is not on PATH, install it with Arbitron's installer" <<<"$text"; then
    printf '%s: does not say to install arb when it is missing\n' "$1" >&2
    return 1
  fi
}

# assert_command_tables <file>: every table row has as many cells as its header,
# every table with an arb command column has exactly two columns, and there is at
# least one such table.
assert_command_tables() {
  [ -r "$1" ] || {
    printf '%s: cannot read file\n' "$1" >&2
    return 1
  }
  awk -v file="$1" '
    !/^\|/ { columns = 0; next }
    {
      row = $0
      gsub(/\\\|/, "", row)
      cells = gsub(/\|/, "", row) - 1
      if (!columns) {
        columns = cells
        if (index($0, "`arb` command")) {
          commands++
          if (cells != 2) {
            printf "%s:%d: command table has %d columns\n", file, NR, cells
            bad = 1
          }
        }
      } else if (cells != columns) {
        printf "%s:%d: row has %d cells, header has %d\n", file, NR, cells, columns
        bad = 1
      }
    }
    END {
      if (!commands) { printf "%s: no arb command table\n", file; bad = 1 }
      exit bad
    }
  ' "$1" >&2
}

fixture() {
  printf '%b' "$1" > "$BATS_TEST_TMPDIR/SKILL.md"
  printf '%s\n' "$BATS_TEST_TMPDIR/SKILL.md"
}

@test "no plugin skill names an MCP fallback across lines or letter case" {
  local f
  for f in plugin/skills/*/SKILL.md; do
    assert_no_mcp_fallback "$f"
  done
}

@test "each converted skill says to install arb and has two column command tables" {
  local s f
  for s in "${converted_skills[@]}"; do
    f="plugin/skills/$s/SKILL.md"
    assert_install_advice "$f"
    assert_command_tables "$f"
    [ "$(skill_front_matter "$f" name)" = "$s" ]
    [ -n "$(skill_front_matter "$f" description)" ]
  done
}

@test "the fallback check rejects a wrapped or lower case MCP fallback" {
  run assert_no_mcp_fallback "$(fixture 'Use the MCP\ntool in the same row.\n')"
  [ "$status" -eq 1 ]
  run assert_no_mcp_fallback "$(fixture 'if the Arbitron mcp server is\nconnected, use it.\n')"
  [ "$status" -eq 1 ]
  run assert_no_mcp_fallback "$BATS_TEST_TMPDIR/absent.md"
  [ "$status" -eq 1 ]
}

@test "the install advice check rejects a skill without it" {
  run assert_install_advice "$(fixture 'Use arb by default.\n')"
  [ "$status" -eq 1 ]
  run assert_install_advice "$BATS_TEST_TMPDIR/absent.md"
  [ "$status" -eq 1 ]
}

@test "the command table check rejects extra, ragged and missing tables" {
  run assert_command_tables "$(fixture '| Task | `arb` command | Tool |\n| - | - | - |\n')"
  [ "$status" -eq 1 ]
  [[ "$output" == *"command table has 3 columns"* ]]
  run assert_command_tables "$(fixture '| Task | `arb` command |\n| - | - |\n| a | b | c |\n')"
  [ "$status" -eq 1 ]
  [[ "$output" == *"row has 3 cells"* ]]
  run assert_command_tables "$(fixture 'arb workflow list\n')"
  [ "$status" -eq 1 ]
  [[ "$output" == *"no arb command table"* ]]
  run assert_command_tables "$BATS_TEST_TMPDIR/absent.md"
  [ "$status" -eq 1 ]
  run assert_command_tables "$(fixture '| Task | `arb` command |\n| - | - |\n| a \\| b | c |\n')"
  [ "$status" -eq 0 ]
}
