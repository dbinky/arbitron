#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers
load plan-cases

# plan-strict.pl, the strict reader epic-plans.sh runs on every plan before
# slice-check.sh, driven directly on one plan at a time. The plans are the tables
# in plan-cases.bash. epic-plans.bats sends the same plans through epic-plans.sh.
#
# Every failing case of a table is reported, not only the first.
setup() {
  arb_setup
  plan_cases_setup
  FAILED=""
}

# parse: run the reader on the case's plan as epic-plans.sh does.
parse() { run --separate-stderr perl "$LIB/plan-strict.pl" < "$T/plan.md"; }

miss() { FAILED+="$1: exit $status, printed ${output:0:400}"$'\n'; }

is_read() {
  parse
  if [ "$status" -ne 0 ] || [ "$(j ". == $2")" != true ]; then miss "$1"; fi
}

is_refused() {
  parse
  if [ "$status" -ne 0 ] || [ "${#lines[@]}" -ne 1 ] || [ "$(j ".ok == false and .rule == \"$2\"")" != true ] ||
     [[ "$(j .detail)" != *"$3"* ]]; then miss "$1"; fi
}

no_case_failed() {
  printf '%s' "$FAILED"
  [ -z "$FAILED" ]
}

@test "a good plan is read whole: every field, exactly" {
  cases_whole
  no_case_failed
}

@test "front matter is read exactly or refused" {
  cases_front_matter
  no_case_failed
}

@test "every field, and the front matter as a whole, is bounded" {
  cases_bounds
  no_case_failed
}

@test "contract is bare true or false, once; anything else breaks the contract rule" {
  cases_contract
  no_case_failed
}

@test "a plan that is not clean UTF-8 is refused, saying which" {
  cases_encoding
  no_case_failed
}

@test "too many task headings, checkboxes or halt lines are refused" {
  cases_counts
  no_case_failed
}

@test "a step or halt line that is too long, or too much step text, is refused" {
  cases_text_length
  no_case_failed
}

@test "a task or step inside a fence is refused, and a fence closes only as Markdown closes it" {
  cases_fences
  no_case_failed
}

@test "a checkbox is exactly [ ], [x] or [n/a]; a bracket that is no link is refused" {
  cases_checkboxes
  no_case_failed
}

@test "a step that Markdown could hide or read otherwise is refused" {
  cases_hidden_steps
  no_case_failed
}

@test "a large plan is read to its last byte" {
  cases_large
  no_case_failed
}
