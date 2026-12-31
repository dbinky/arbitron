#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

setup() {
  arb_setup
  P="$LIB/preamble.md"
}

has() { grep -qF -- "$1" "$P"; }

@test "exists and is not empty" {
  [ -s "$P" ]
}

@test "points at AGENTS.md and the hexagonal layering rule" {
  has 'AGENTS.md'
  has 'domain/'
  has 'adapter/'
  has 'cmd/arbitron'
  grep -qi 'hexagonal' "$P"
}

@test "never invent a contract: GAP and DECISION lines halt" {
  grep -qi 'never invent' "$P"
  has 'GAP:'
  has 'DECISION:'
  grep -qi 'halt' "$P"
}

@test "explains how to record a non-blocking note" {
  has 'NOTE:'
  grep -qi 'non-blocking' "$P"
}

@test "explains - [n/a] for skipped conditional steps" {
  has '- [n/a]'
}

@test "forbids whole-disk searches and machine changes" {
  grep -qi 'whole-disk\|whole disk' "$P"
  grep -qi 'install' "$P"
  grep -qi 'service' "$P"
}

@test "honours the maintenance flag" {
  has '~/.arbitron/maintenance'
}

@test "scope_paths are fixed" {
  has 'scope_paths'
  grep -qi 'fixed' "$P"
}

@test "gates and the tamper rules are stated" {
  has 't.Skip'
  grep -qi 'timeout' "$P"
  grep -qi 'baseline' "$P"
}

@test "contains no template markers" {
  run grep -c '{{\|}}' "$P"
  [ "$output" = 0 ]
}

@test "the preamble itself contains no halting line" {
  # The same pattern slice-check halts on: it is included into every prompt,
  # and an agent echoing it must not halt a slice by accident.
  run grep -cE '^[[:space:]]*([-*][[:space:]]+)?(GAP|DECISION):' "$P"
  [ "$output" = 0 ]
}

@test "states the exact ARB-ALLOW step form for an authorized tamper (PR #22 review)" {
  grep -qF -- '- [ ] ARB-ALLOW <delete-test|skip-test|raise-timeout> <key>' "$P"
  grep -qF '<dir>:<TestName>' "$P"
  grep -qF '<file>:<title>' "$P"
}

@test "states the root test form and that the plan is frozen once approved" {
  grep -qF 'root_test: <package dir>:<TestName>' "$P"
  grep -qF 'entry_point' "$P"
  grep -qi 'approved plan' "$P"
}

@test "says a file key covers only a change outside any test, and edits after approval count for nothing (round 2)" {
  grep -qF 'outside any test' "$P"
  grep -qF 'the copy slice-check recorded' "$P"
  grep -qiF 'comments' "$P"
}

@test "bats defect plans are documented" {
  local f text phrase
  for f in "$P" "$LIB/../README.md"; do
    # Flattened, so that re-wrapping a paragraph does not matter.
    text=$(tr '\n' ' ' <"$f" | tr -s ' ')
    for phrase in \
      'test_defect: true' \
      'one root test: a Go test or `tests/arb/<file>.bats:<exact title>`' \
      'path `entry_point`' \
      'inside `scope_paths`' \
      'only the test file that defines it' \
      'two batches of 20 runs' \
      'in the gate container under the test semaphore' \
      '`race` is for Go only' \
      'Epic plans still name Go root tests only'; do
      grep -qF -- "$phrase" <<<"$text" || { echo "$f lacks: $phrase"; return 1; }
    done
    run grep -ciE 'and `test_defect` plans still name|one Go root test' <<<"$text"
    [ "$output" = 0 ]
  done
}
