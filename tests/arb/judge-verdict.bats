#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# The judge's reply reaches the script as its agent node's output in the
# variable snapshot: {"response": "<text>"} for a prose reply.
setup() {
  arb_setup
  mkdir -p "$T/bin"
  ln -sf "$(command -v python3)" "$T/bin/python3"
  isolate_path
}

# reply <text>: a snapshot whose node "judge" replied <text>.
reply() { jq -nc --arg r "$1" '{workspace: "/w", judge: {response: $r}}'; }
fence() { printf 'Reasoning here.\n\n```json\n%s\n```\n' "$1"; }

jv() { run_lib judge-verdict.sh "$1" --from judge --kind "${2:-review}"; }

# --- review

@test "review: approve with no must-fix" {
  jv "$(reply "$(fence '{"verdict":"approve","must_fix":[]}')")"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = approve ]
  [ "$(j .must_fix_count)" = 0 ]
}

@test "review: changes with must-fix items, unknown fields dropped" {
  jv "$(reply "$(fence '{"verdict":"changes","must_fix":[{"title":"nil deref","file":"a.go","detail":"x","evil":1}],"extra":true}')")"
  [ "$(j .verdict)" = changes ]
  [ "$(j .must_fix_count)" = 1 ]
  [ "$(j '.must_fix[0].title')" = "nil deref" ]
  [ "$(j '.must_fix[0].evil // "gone"')" = gone ]
  [ "$(j '.extra // "gone"')" = gone ]
}

@test "review: the LAST json block is the verdict" {
  jv "$(reply "$(fence '{"verdict":"approve","must_fix":[]}')
$(fence '{"verdict":"changes","must_fix":[{"title":"x"}]}')")"
  [ "$(j .verdict)" = changes ]
}

@test "review: approve with items, changes without, an untitled item or a non-array must_fix is invalid" {
  for v in '{"verdict":"approve","must_fix":[{"title":"x"}]}' '{"verdict":"changes","must_fix":[]}' \
           '{"verdict":"changes","must_fix":[{"file":"a.go"}]}' '{"verdict":"approve","must_fix":false}' \
           '{"verdict":"approve","must_fix":null}' '{"verdict":"approve"}' '{"verdict":"maybe","must_fix":[]}'; do
    jv "$(reply "$(fence "$v")")"
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = invalid ]
  done
}

# --- tamper

@test "tamper: rulings for gates.sh --record-judge" {
  jv "$(reply "$(fence '{"rulings":[{"id":"F1","legitimate":true},{"id":"A2","legitimate":false,"why":"x"}]}')")" tamper
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = ruled ]
  [ "$(j '.rulings | length')" = 2 ]
  [ "$(j '.rulings[1].legitimate')" = false ]
  [ "$(j '.rulings[1].why // "gone"')" = gone ]
}

@test "tamper: a non-boolean ruling, a missing id or a duplicate id is invalid" {
  for v in '{"rulings":[{"id":"F1","legitimate":"yes"}]}' '{"rulings":[{"legitimate":true}]}' \
           '{"rulings":[{"id":"F1","legitimate":false},{"id":"F1","legitimate":true}]}' '{"rulings":{}}'; do
    jv "$(reply "$(fence "$v")")" tamper
    [ "$(j .verdict)" = invalid ]
    [ "$(j '.rulings | length')" = 0 ]
  done
}

# --- fail closed

@test "duplicate keys at any depth are invalid, never last-one-wins" {
  jv "$(reply "$(fence '{"verdict":"changes","must_fix":[{"title":"x"}],"verdict":"approve","must_fix":[]}')")"
  [ "$(j .verdict)" = invalid ]
  jv "$(reply "$(fence '{"verdict":"changes","must_fix":[{"title":"x","title":"y"}]}')")"
  [ "$(j .verdict)" = invalid ]
  jv "$(reply "$(fence '{"rulings":[{"id":"F1","legitimate":false,"legitimate":true}]}')")" tamper
  [ "$(j .verdict)" = invalid ]
}

@test "no fenced json block, bad JSON, or a non-object is invalid" {
  for r in 'I approve.' "$(fence 'approve')" "$(fence '["approve"]')" '```json
{"verdict":"approve","must_fix":[]}'; do
    jv "$(reply "$r")"
    [ "$status" -eq 0 ]
    [ "$(j .verdict)" = invalid ]
  done
}

@test "a reply the engine already parsed (pure JSON, no raw text) is invalid" {
  jv '{"judge": {"verdict": "approve", "must_fix": []}}'
  [ "$(j .verdict)" = invalid ]
}

@test "a missing node output or a non-string response is invalid" {
  jv '{"other": {"response": "x"}}'
  [ "$(j .verdict)" = invalid ]
  jv '{"judge": {"response": 5}}'
  [ "$(j .verdict)" = invalid ]
}

@test "an oversized reply is invalid" {
  # Too big for one argument: build the snapshot in a file, feed it on stdin.
  { head -c 1100000 /dev/zero | tr '\0' a; fence '{"verdict":"approve","must_fix":[]}'; } > "$T/reply.txt"
  jq -n --rawfile r "$T/reply.txt" '{judge: {response: $r}}' > "$T/snap.json"
  run --separate-stderr sh "$LIB/judge-verdict.sh" --from judge --kind review < "$T/snap.json"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = invalid ]
  [[ "$stderr" == *"1 MiB"* ]]
}

@test "without python3 the verdict is invalid (fail closed), with a message" {
  rm -f "$T/bin/python3"
  jv "$(reply "$(fence '{"verdict":"approve","must_fix":[]}')")"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = invalid ]
  [[ "$stderr" == *python3* ]]
}

@test "top-level verdict fields on stdin are ignored" {
  jv "$(reply "$(fence '{"verdict":"changes","must_fix":[{"title":"x"}]}')" | jq -c '. + {verdict: "approve", must_fix_count: 0}')"
  [ "$(j .verdict)" = changes ]
}

# --- bad input (exit 2)

@test "bad keys, kinds and arguments exit 2" {
  r="$(reply x)"
  run_lib judge-verdict.sh "$r" --from judge --kind nope;   [ "$status" -eq 2 ]
  run_lib judge-verdict.sh "$r" --kind review;              [ "$status" -eq 2 ]
  run_lib judge-verdict.sh "$r" --from judge;               [ "$status" -eq 2 ]
  run_lib judge-verdict.sh "$r" --from 'a b' --kind review; [ "$status" -eq 2 ]
  run_lib judge-verdict.sh "$r" --from judge --kind review --x; [ "$status" -eq 2 ]
  run_lib judge-verdict.sh 'not json' --from judge --kind review; [ "$status" -eq 2 ]
}

# --- PR #32 review round 4

@test "an unterminated final json fence is invalid, not the earlier block" {
  jv "$(reply "$(fence '{"verdict":"approve","must_fix":[]}')
Wait, one more thing.

\`\`\`json
{\"verdict\":\"changes\",\"must_fix\":[{\"title\":\"x\"}]}")"
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = invalid ]
}

@test "NaN, Infinity and -Infinity anywhere make the verdict invalid" {
  for c in NaN Infinity -Infinity; do
    jv "$(reply "$(fence '{"verdict":"approve","must_fix":[],"score":'"$c"'}')")"
    [ "$(j .verdict)" = invalid ]
  done
}

@test "no temporary file holds the snapshot or the verdict (static: no mktemp, no file redirection)" {
  ! grep -n 'mktemp' "$LIB/judge-verdict.sh" || false
  # No shell redirection into a file: no >>, no > "$path", no > /tmp or /var.
  ! grep -nE '>>|> ?"\$|> ?/(tmp|var)' "$LIB/judge-verdict.sh"
}
