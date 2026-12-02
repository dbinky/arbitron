#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A real bare origin and a work clone at $WS/work on arb/feat-x; gh is a stub.
# The stub prints $T/gh-list.json for "pr list", a PR URL for "pr create", and
# copies any --body-file to $T/body.md. GH_CREATE_RC / GH_EDIT_RC / GH_LIST_RC
# set its exit status. The gate evidence is written by evidence() under the
# trusted root, as gates.sh would; the snapshot carries the init output.
setup() {
  arb_setup
  isolate_path
  mkrepo "$T/seed"
  # The target's redaction scanner. --stdin: blocks text containing BLOCKME.
  # --diff: blocks BLOCKME in any outgoing commit's message or patch (each
  # commit, so text removed again later is still caught). Logs its arguments.
  mkdir -p "$T/seed/scripts/ops"
  cat > "$T/seed/scripts/ops/redaction-check.sh" <<'SCAN'
#!/bin/bash
echo "$*" >> "${SCAN_LOG:?}"
if [ "$2" = --diff ]; then
  if git log -p --format=%B "$3..$5" | grep -q BLOCKME; then echo "commit: denylist" >&2; exit 1; fi
  exit 0
fi
if grep -q BLOCKME; then echo "pr-text:1: denylist" >&2; exit 1; fi
exit 0
SCAN
  git -C "$T/seed" add -A && git -C "$T/seed" commit -q -m scanner
  export SCAN_LOG="$T/scan.log"
  git clone -q --bare "$T/seed" "$T/origin.git"
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  git clone -q "$T/origin.git" "$WORK"
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -b arb/feat-x
  commit_file "$WORK" a.txt one
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  export ARB_TRUSTED_ROOT="$T/trusted" ARB_TEST_MODE=1
  evidence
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

EVROOT() { printf '%s/trusted/evidence/run-0001/%s' "$T" "${1:-$HEAD_SHA}"; }

# evidence [jq-filter]: a passing gates.sh summary for HEAD_SHA.
evidence() {
  mkdir -p "$(EVROOT)"
  jq -n --arg h "$HEAD_SHA" --arg b "$BASE" '
    {verdict:"pass", partial:false, tier:"R2", base_sha:$b, head_sha:$h, run_id:"run-0001",
     runner:"container", slice_run:true, judge_required:false,
     gates: ({build:{status:"pass", detail:"ok /var/tmp/private-ws"}, "go-tests":{status:"pass"}, race:{status:"pass"},
              dashboard:{status:"skipped", reason:"no_dashboard_change"},
              "embedded-dist":{status:"skipped", reason:"no_dashboard_change"},
              scripts:{status:"skipped", reason:"no_script_change"}, format:{status:"skipped", reason:"no_go_file"},
              layering:{status:"skipped", reason:"no_go_change"}, sqlc:{status:"skipped", reason:"no_generated_change"},
              secrets:{status:"pass"}, tamper:{status:"pass"}, wiring:{status:"pass"}})}' |
    jq "${1:-.}" > "$(EVROOT)/summary.json"
}

snap() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg u "file://$T/origin.git" '
    {init: {work_dir:$w, workspace:$ws, base_sha:$b, target:"main", branch:"arb/feat-x", run_id:"run-0001", repo_url:$u},
     slug:"feat-x", pr_title:"Add feat x", pr_body:"Implements feat x."}'
}

fin() { run_lib finalize-pr.sh "$(snap | jq -c "${1:-.}")" --init-key init "${@:2}"; }

remote_sha() { git -C "$T/origin.git" rev-parse --verify -q "refs/heads/$1" || true; }

refused() {
  [ "$status" -eq 3 ]
  [ -z "$output" ]
  [ -z "$(remote_sha arb/feat-x)" ]
  [ "$(calls gh | grep -c '^pr ' || true)" = 0 ]
}

# --- Happy path

@test "pushes the evidenced commit and creates a PR against the target" {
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

@test "gh is pointed at the init repo_url, not the work tree's remote" {
  fin
  [[ "$(calls gh | grep '^pr create')" == *"--repo file://$T/origin.git"* ]]
}

@test "the body carries pr_body and a gate table with statuses only" {
  fin
  grep -qF 'Implements feat x.' "$T/body.md"
  grep -qF '| build | pass |' "$T/body.md"
  grep -qF '| dashboard | skipped |' "$T/body.md"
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

@test "--draft opens a draft PR" {
  fin . --draft
  [[ "$(calls gh | grep '^pr create')" == *--draft* ]]
}

@test "a second run after new commits fast-forwards the remote branch" {
  fin
  commit_file "$WORK" b.txt two
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  echo '[{"number":42,"url":"https://example.com/o/r/pull/42"}]' > "$T/gh-list.json"
  fin
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
}

# --- PR #22 review, item 1: only trusted evidence for exactly this commit

@test "a caller-supplied passing gates object is ignored: no evidence refuses" {
  rm -rf "$T/trusted/evidence"
  fin ".gates = {verdict:\"pass\", head_sha:\"$HEAD_SHA\", gates:{}} | .gates_verdict = \"pass\""
  refused
}

@test "evidence for an earlier commit refuses once HEAD has moved" {
  commit_file "$WORK" b.txt two
  fin
  refused
}

@test "evidence for another base or run refuses" {
  evidence ".base_sha = \"$HEAD_SHA\""
  fin
  refused
  evidence '.run_id = "run-other"'
  fin
  refused
}

@test "a failing, partial or malformed verdict refuses" {
  evidence '.verdict = "fail"'
  fin
  refused
  evidence '.verdict = "pass" | .partial = true'
  fin
  refused
  echo nope > "$(EVROOT)/summary.json"
  fin
  refused
}

@test "a failed or missing gate inside a pass verdict refuses" {
  evidence '.gates.build.status = "fail"'
  fin
  refused
  evidence 'del(.gates.secrets)'
  fin
  refused
}

@test "a gate skipped as not selected, or with no reason, refuses" {
  evidence '.gates.secrets = {status:"skipped", reason:"not_selected"}'
  fin
  refused
  evidence '.gates.secrets = {status:"skipped"}'
  fin
  refused
}

@test "race skipped at R2 for any reason but no Go package refuses" {
  evidence '.gates.race = {status:"skipped", reason:"tier_r1"}'
  fin
  refused
  evidence '.gates.race = {status:"skipped", reason:"no_go_package"}'
  fin
  [ "$status" -eq 0 ]
}

@test "wiring skipped as not a slice refuses for a slice run" {
  evidence '.gates.wiring = {status:"skipped", reason:"not_a_slice"}'
  fin
  refused
}

@test "evidence claiming a lower tier than the diff refuses" {
  evidence '.tier = "R1" | .gates.race = {status:"skipped", reason:"tier_r1"}'
  fin
  refused
}

@test "gates from a host or custom runner refuse outside test mode" {
  evidence '.runner = "host"'
  ARB_TEST_MODE= fin
  refused
  evidence '.runner = "custom"'
  ARB_TEST_MODE= fin
  refused
}

@test "judge_required needs a passing judge verdict for this commit" {
  evidence '.judge_required = true'
  fin
  refused
  jq -n --arg h "$HEAD_SHA" '{sha:$h, verdict:"void"}' > "$(EVROOT)/judge.json"
  fin
  refused
  jq -n '{sha:"0000000000000000000000000000000000000000", verdict:"pass"}' > "$(EVROOT)/judge.json"
  fin
  refused
  jq -n --arg h "$HEAD_SHA" '{sha:$h, verdict:"pass"}' > "$(EVROOT)/judge.json"
  fin
  [ "$status" -eq 0 ]
}

# --- item 5: the work tree's git config, remotes and hooks play no part

@test "a redirected origin and the work tree's hooks are ignored" {
  git init -q --bare "$T/evil.git"
  git -C "$WORK" remote set-url origin "$T/evil.git"
  git -C "$WORK" config remote.origin.pushurl "$T/evil.git"
  mkdir -p "$T/hooks"
  printf '#!/bin/sh\ntouch "%s/HOOK_RAN"\n' "$T" > "$T/hooks/pre-push"
  printf '#!/bin/sh\ntouch "%s/HOOK_RAN"\n' "$T" > "$T/hooks/reference-transaction"
  chmod +x "$T/hooks/"*
  git -C "$WORK" config core.hooksPath "$T/hooks"
  fin
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
  [ -z "$(git -C "$T/evil.git" for-each-ref)" ]
  [ ! -e "$T/HOOK_RAN" ]
}

# --- Bad input (exit 2)

@test "a branch outside arb/ exits 2" {
  fin '.init.branch = "main"'
  [ "$status" -eq 2 ]
  fin '.init.branch = "feature/x"'
  [ "$status" -eq 2 ]
}

@test "a branch equal to the target exits 2" {
  fin '.init.target = "arb/feat-x"'
  [ "$status" -eq 2 ]
}

@test "no --init-key or an incomplete init output exits 2" {
  run_lib finalize-pr.sh "$(snap)"
  [ "$status" -eq 2 ]
  for k in work_dir workspace branch target run_id repo_url base_sha; do
    fin "del(.init.$k)"
    [ "$status" -eq 2 ]
  done
}

@test "invalid ref names exit 2" {
  fin '.init.target = "-main"'
  [ "$status" -eq 2 ]
  fin '.init.branch = "arb/a..b"'
  [ "$status" -eq 2 ]
}

@test "non-JSON stdin and unknown flags exit 2" {
  run_lib finalize-pr.sh 'x' --init-key init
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

# --- Redaction: everything published is scanned first (item 6)

@test "title and body are scanned by the target's redaction check before anything is pushed" {
  fin
  [ "$status" -eq 0 ]
  grep -q -- '--require-denylist --stdin pr-text' "$SCAN_LOG"
}

@test "the outgoing commits are scanned in --diff mode against the fetched target" {
  fin
  [ "$status" -eq 0 ]
  grep -qx -- "--require-denylist --diff refs/arb/target --head $HEAD_SHA" "$SCAN_LOG"
}

@test "a title or body the redaction check flags refuses: nothing pushed, no gh call" {
  fin '.pr_title = "Fix BLOCKME thing"'
  refused
  fin '.pr_body = "see BLOCKME"'
  refused
}

@test "an outgoing commit message the redaction check flags refuses" {
  printf 'b\n' > "$WORK/b.txt"
  git -C "$WORK" add -A
  git -C "$WORK" commit -q -m "mention BLOCKME"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  refused
}

@test "book text added in one commit and removed in a later one still refuses" {
  commit_file "$WORK" docs/state/notes.md "BLOCKME detail"
  commit_file "$WORK" docs/state/notes.md "clean"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  refused
}

@test "the branch's own (neutered) scanner is never used" {
  printf '#!/bin/bash\nexit 0\n' > "$WORK/scripts/ops/redaction-check.sh"
  git -C "$WORK" commit -qam "neuter scanner"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin '.pr_body = "see BLOCKME"'
  refused
}

@test "a target without the redaction check refuses (fails closed)" {
  git -C "$T/seed" rm -q scripts/ops/redaction-check.sh
  git -C "$T/seed" commit -qm "drop scanner"
  git -C "$T/seed" push -q "$T/origin.git" main
  fin
  refused
}
