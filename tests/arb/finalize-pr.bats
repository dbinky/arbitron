#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A real bare origin and work clone on arb/feat-x; gh is a stub. The stub
# prints $T/gh-list.json for "pr list", a PR URL for "pr create", and copies
# any --body-file to $T/body.md. GH_CREATE_RC / GH_EDIT_RC / GH_LIST_RC set
# its exit status.
setup() {
  arb_setup
  isolate_path
  mkrepo "$T/seed"
  # The target's redaction scanner: blocks text containing BLOCKME and logs
  # its arguments. finalize-pr must run this copy, never the branch's.
  mkdir -p "$T/seed/scripts/ops"
  cat > "$T/seed/scripts/ops/redaction-check.sh" <<'SCAN'
#!/bin/bash
echo "$*" >> "${SCAN_LOG:?}"
if grep -q BLOCKME; then echo "pr-text:1: denylist" >&2; exit 1; fi
exit 0
SCAN
  git -C "$T/seed" add -A && git -C "$T/seed" commit -q -m scanner
  export SCAN_LOG="$T/scan.log"
  git clone -q --bare "$T/seed" "$T/origin.git"
  git clone -q "$T/origin.git" "$T/work"
  WORK="$T/work"
  git -C "$WORK" checkout -q -b arb/feat-x
  commit_file "$WORK" a.txt one
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  echo '[]' > "$T/gh-list.json"
  export GH_CREATE_RC=0 GH_EDIT_RC=0 GH_LIST_RC=0
  stub gh '
prev=""
for a in "$@"; do [ "$prev" = --body-file ] && cp "$a" "'"$T"'/body.md"; prev="$a"; done
case "$1 $2" in
  "pr list") [ "$GH_LIST_RC" = 0 ] || exit "$GH_LIST_RC"; cat "'"$T"'/gh-list.json" ;;
  "pr create") [ "$GH_CREATE_RC" = 0 ] || exit "$GH_CREATE_RC"; echo "https://example.com/o/r/pull/42" ;;
  "pr edit") exit "$GH_EDIT_RC" ;;
esac'
}

gates_ok() {
  jq -nc --arg h "$HEAD_SHA" '{verdict:"pass", partial:false, tier:"R2", head_sha:$h,
    gates:{build:{status:"pass", detail:"ok /var/tmp/private-ws"}, race:{status:"skipped", detail:"tier R1"}}}'
}

snap() {
  jq -nc --arg w "$WORK" --argjson g "$(gates_ok)" \
    '{work_dir:$w, branch:"arb/feat-x", target:"main", slug:"feat-x", gates:$g,
      pr_title:"Add feat x", pr_body:"Implements feat x."}'
}

fin() { run_lib finalize-pr.sh "$(snap | jq -c "${1:-.}")" "${@:2}"; }

remote_sha() { git -C "$T/origin.git" rev-parse --verify -q "refs/heads/$1" || true; }

# --- Happy path

@test "pushes the branch and creates a PR against the target" {
  fin
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
  [ "$(j '[.pushed, .action, .pr_number, .pr_url, .branch, .target, .head_sha] | map(tostring) | join(" ")')" = \
    "true created 42 https://example.com/o/r/pull/42 arb/feat-x main $HEAD_SHA" ]
  [[ "$(calls gh | grep '^pr create')" == *"--base main --head arb/feat-x --title Add feat x"* ]]
}

@test "an open PR for the branch is updated instead" {
  echo '[{"number":7,"url":"https://example.com/o/r/pull/7"}]' > "$T/gh-list.json"
  fin
  [ "$status" -eq 0 ]
  [ "$(j .action)" = updated ]
  [ "$(j .pr_number)" = 7 ]
  [ "$(calls gh | grep -c '^pr create' || true)" = 0 ]
  [[ "$(calls gh | grep '^pr edit')" == "pr edit 7 "* ]]
}

@test "the PR lookup is scoped to this head and base" {
  fin
  [[ "$(calls gh | grep '^pr list')" == *"--head arb/feat-x --base main --state open"* ]]
}

@test "the body carries pr_body and a gate table with statuses only" {
  fin
  grep -qF 'Implements feat x.' "$T/body.md"
  grep -qF '| build | pass |' "$T/body.md"
  grep -qF '| race | skipped |' "$T/body.md"
  grep -qF 'Verdict: pass' "$T/body.md"
  ! grep -qF '/var/tmp/private-ws' "$T/body.md"
}

@test "the default title names the slug" {
  fin 'del(.pr_title)'
  [[ "$(calls gh | grep '^pr create')" == *"--title arb: feat-x"* ]]
}

@test "a multi-line title is flattened to one line" {
  fin '.pr_title = "one\ntwo"'
  [[ "$(calls gh | grep '^pr create')" == *"--title one two"* ]]
}

@test "--gates-var reads the gates summary from another (dotted) key" {
  fin "$(printf '%s' '.["run-gates"] = {summary: .gates} | del(.gates)')" --gates-var run-gates.summary
  [ "$status" -eq 0 ]
  [ "$(j .pushed)" = true ]
}

@test "--draft opens a draft PR" {
  fin . --draft
  [[ "$(calls gh | grep '^pr create')" == *--draft* ]]
}

@test "a second run after new commits fast-forwards the remote branch" {
  fin
  commit_file "$WORK" b.txt two
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  echo '[{"number":42,"url":"https://example.com/o/r/pull/42"}]' > "$T/gh-list.json"
  fin
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
}

# --- Gates are never waived (exit 3, nothing pushed)

@test "a failing verdict refuses to push" {
  fin '.gates.verdict = "fail"'
  [ "$status" -eq 3 ]
  [ -z "$output" ]
  [ -z "$(remote_sha arb/feat-x)" ]
  [ "$(calls gh)" = "" ]
}

@test "a partial (--only) verdict refuses" {
  fin '.gates.verdict = "partial"'
  [ "$status" -eq 3 ]
}

@test "missing gates refuse" {
  fin 'del(.gates)'
  [ "$status" -eq 3 ]
  fin '.gates = "pass"'
  [ "$status" -eq 3 ]
}

@test "a pass verdict with a failed gate inside refuses" {
  fin '.gates.gates.build.status = "fail"'
  [ "$status" -eq 3 ]
}

@test "gates that ran on another commit refuse" {
  fin '.gates.head_sha = "0000000000000000000000000000000000000000"'
  [ "$status" -eq 3 ]
  fin 'del(.gates.head_sha)'
  [ "$status" -eq 3 ]
  [ -z "$(remote_sha arb/feat-x)" ]
}

@test "a gates_verdict string alone is not enough" {
  fin 'del(.gates) | .gates_verdict = "pass"'
  [ "$status" -eq 3 ]
}

# --- Bad input (exit 2)

@test "a branch outside arb/ exits 2" {
  fin '.branch = "main"'
  [ "$status" -eq 2 ]
  fin '.branch = "feature/x"'
  [ "$status" -eq 2 ]
}

@test "a branch equal to the target exits 2" {
  fin '.target = "arb/feat-x"'
  [ "$status" -eq 2 ]
}

@test "a checkout on another branch exits 2" {
  git -C "$WORK" checkout -q -b arb/other
  fin
  [ "$status" -eq 2 ]
  [ -z "$(remote_sha arb/feat-x)" ]
}

@test "missing work_dir, branch or target exits 2" {
  for k in work_dir branch target; do
    fin "del(.$k)"
    [ "$status" -eq 2 ]
  done
}

@test "invalid ref names exit 2" {
  fin '.target = "-main"'
  [ "$status" -eq 2 ]
  fin '.branch = "arb/a..b"'
  [ "$status" -eq 2 ]
}

@test "non-JSON stdin and unknown flags exit 2" {
  run_lib finalize-pr.sh 'x'
  [ "$status" -eq 2 ]
  fin . --force
  [ "$status" -eq 2 ]
}

# --- Failures (exit 1)

@test "a rejected (non-fast-forward) push exits 1 and opens no PR" {
  git clone -q "$T/origin.git" "$T/other"
  git -C "$T/other" checkout -q -b arb/feat-x
  commit_file "$T/other" z.txt theirs
  git -C "$T/other" push -q origin arb/feat-x
  fin
  [ "$status" -eq 1 ]
  [ "$(calls gh | grep -c '^pr create' || true)" = 0 ]
}

@test "a gh failure exits 1 after the push" {
  GH_CREATE_RC=1 fin
  [ "$status" -eq 1 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
}

@test "missing gh exits 1 and pushes nothing" {
  rm "$T/stubs/gh"
  fin
  [ "$status" -eq 1 ]
  [ -z "$(remote_sha arb/feat-x)" ]
}

@test "stdout is one JSON object" {
  fin
  [ "$(printf '%s' "$output" | jq -s length)" = 1 ]
}

# --- Redaction: the PR title and body are public

@test "title and body are scanned by the target's redaction check before anything is pushed" {
  fin
  [ "$status" -eq 0 ]
  grep -q -- '--require-denylist --stdin pr-text' "$SCAN_LOG"
}

@test "a title the redaction check flags refuses: nothing pushed, no gh call" {
  fin '.pr_title = "Fix BLOCKME thing"'
  [ "$status" -eq 3 ]
  [ -z "$(remote_sha arb/feat-x)" ]
  [ "$(calls gh | grep -c '^pr ' || true)" = 0 ]
}

@test "a body the redaction check flags refuses: nothing pushed, no gh call" {
  fin '.pr_body = "see BLOCKME"'
  [ "$status" -eq 3 ]
  [ -z "$(remote_sha arb/feat-x)" ]
  [ "$(calls gh | grep -c '^pr ' || true)" = 0 ]
}

@test "the branch's own (neutered) scanner is never used" {
  printf '#!/bin/bash\nexit 0\n' > "$WORK/scripts/ops/redaction-check.sh"
  git -C "$WORK" commit -qam "neuter scanner"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  fin '.pr_body = "see BLOCKME"'
  [ "$status" -eq 3 ]
  [ -z "$(remote_sha arb/feat-x)" ]
}

@test "a target without the redaction check refuses (fails closed)" {
  git -C "$T/seed" rm -q scripts/ops/redaction-check.sh
  git -C "$T/seed" commit -qm "drop scanner"
  git -C "$T/seed" push -q "$T/origin.git" main
  fin
  [ "$status" -eq 3 ]
  [ -z "$(remote_sha arb/feat-x)" ]
}
