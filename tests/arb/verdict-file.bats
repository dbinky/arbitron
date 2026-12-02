#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

setup() {
  arb_setup
  WS="$T/ws"
  mkdir -p "$WS"
  V="$WS/arb/verdicts"
}

vf() { run_lib verdict-file.sh "$(jq -nc --arg w "$WS" '{workspace: $w}')" "$@"; }

put() { mkdir -p "$V"; printf '%s' "$2" > "$V/$1.json"; }

# --- prepare

@test "prepare removes a planted verdict and returns the path" {
  put review '{"verdict":"approve","must_fix":[]}'
  vf prepare --name review
  [ "$status" -eq 0 ]
  [ "$(j .path)" = "$V/review.json" ]
  [ ! -e "$V/review.json" ]
  [ -d "$V" ]
}

@test "prepare replaces a planted directory or symlink at the path" {
  mkdir -p "$V/review.json/inner"
  vf prepare --name review
  [ "$status" -eq 0 ]
  [ ! -e "$V/review.json" ]
  ln -s /etc/passwd "$V/review.json"
  vf prepare --name review
  [ "$status" -eq 0 ]
  [ ! -e "$V/review.json" ] && [ ! -L "$V/review.json" ]
}

@test "prepare refuses when the verdicts directory is a symlink" {
  mkdir -p "$WS/arb" "$T/elsewhere"
  ln -s "$T/elsewhere" "$V"
  vf prepare --name review
  [ "$status" -eq 2 ]
}

# --- read: review

@test "read review: approve with no must-fix" {
  put review '{"verdict":"approve","must_fix":[]}'
  vf read --name review --kind review
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = approve ]
  [ "$(j .must_fix_count)" = 0 ]
}

@test "read review: changes with must-fix items, extra fields dropped" {
  put review '{"verdict":"changes","must_fix":[{"title":"nil deref","file":"a.go","detail":"x","evil":1}],"extra":true}'
  vf read --name review --kind review
  [ "$(j .verdict)" = changes ]
  [ "$(j .must_fix_count)" = 1 ]
  [ "$(j '.must_fix[0].title')" = "nil deref" ]
  [ "$(j '.must_fix[0].evil // "gone"')" = gone ]
  [ "$(j '.extra // "gone"')" = gone ]
}

@test "read review: approve with must-fix items is invalid" {
  put review '{"verdict":"approve","must_fix":[{"title":"x"}]}'
  vf read --name review --kind review
  [ "$(j .verdict)" = invalid ]
}

@test "read review: changes with no must-fix is invalid" {
  put review '{"verdict":"changes","must_fix":[]}'
  vf read --name review --kind review
  [ "$(j .verdict)" = invalid ]
}

@test "read review: a must-fix item without a title is invalid" {
  put review '{"verdict":"changes","must_fix":[{"file":"a.go"}]}'
  vf read --name review --kind review
  [ "$(j .verdict)" = invalid ]
}

# --- read: tamper

@test "read tamper: rulings pass through for gates.sh --record-judge" {
  put tamper '{"rulings":[{"id":"F1","legitimate":true},{"id":"A2","legitimate":false,"why":"x"}]}'
  vf read --name tamper --kind tamper
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ruled ]
  [ "$(j '.rulings | length')" = 2 ]
  [ "$(j '.rulings[1].legitimate')" = false ]
  [ "$(j '.rulings[1].why // "gone"')" = gone ]
}

@test "read tamper: a non-boolean ruling or a missing id is invalid" {
  put tamper '{"rulings":[{"id":"F1","legitimate":"yes"}]}'
  vf read --name tamper --kind tamper
  [ "$(j .verdict)" = invalid ]
  [ "$(j '.rulings | length')" = 0 ]
  put tamper '{"rulings":[{"legitimate":true}]}'
  vf read --name tamper --kind tamper
  [ "$(j .verdict)" = invalid ]
}

# --- fail closed

@test "a missing, empty, non-JSON, non-object or oversized file is invalid, never an approval" {
  vf read --name review --kind review
  [ "$status" -eq 0 ]; [ "$(j .verdict)" = invalid ]
  put review ''
  vf read --name review --kind review; [ "$(j .verdict)" = invalid ]
  put review 'approve'
  vf read --name review --kind review; [ "$(j .verdict)" = invalid ]
  put review '["approve"]'
  vf read --name review --kind review; [ "$(j .verdict)" = invalid ]
  { printf '{"verdict":"approve","must_fix":[],"pad":"'; head -c 2000000 /dev/zero | tr '\0' a; printf '"}'; } > "$V/review.json"
  vf read --name review --kind review; [ "$(j .verdict)" = invalid ]
}

@test "a verdict file that is a symlink is invalid" {
  mkdir -p "$V"; printf '{"verdict":"approve","must_fix":[]}' > "$T/elsewhere.json"
  ln -s "$T/elsewhere.json" "$V/review.json"
  vf read --name review --kind review
  [ "$(j .verdict)" = invalid ]
}

@test "the verdict comes from the file, never from stdin" {
  put review '{"verdict":"changes","must_fix":[{"title":"x"}]}'
  run_lib verdict-file.sh "$(jq -nc --arg w "$WS" '{workspace: $w, verdict: "approve", must_fix_count: 0}')" read --name review --kind review
  [ "$(j .verdict)" = changes ]
}

# --- bad input (exit 2)

@test "bad names, kinds, modes and workspaces exit 2" {
  vf prepare --name ../x;            [ "$status" -eq 2 ]
  vf prepare --name 'a/b';           [ "$status" -eq 2 ]
  vf prepare;                        [ "$status" -eq 2 ]
  vf read --name review --kind nope; [ "$status" -eq 2 ]
  vf read --name review;             [ "$status" -eq 2 ]
  vf sideways --name review;         [ "$status" -eq 2 ]
  run_lib verdict-file.sh '{"workspace":"rel"}' prepare --name review; [ "$status" -eq 2 ]
  run_lib verdict-file.sh '{}' prepare --name review;                  [ "$status" -eq 2 ]
}

# --- PR #32 review round 2

@test "read tamper: duplicate finding ids are invalid (no conflicting rulings)" {
  put tamper '{"rulings":[{"id":"F1","legitimate":false},{"id":"F1","legitimate":true}]}'
  vf read --name tamper --kind tamper
  [ "$(j .verdict)" = invalid ]
  [ "$(j '.rulings | length')" = 0 ]
}

@test "read review: must_fix must be an explicit array" {
  for mf in false null '"none"' 0 '{}'; do
    put review '{"verdict":"approve","must_fix":'"$mf"'}'
    vf read --name review --kind review
    [ "$(j .verdict)" = invalid ]
  done
  put review '{"verdict":"approve"}'
  vf read --name review --kind review
  [ "$(j .verdict)" = invalid ]
}
