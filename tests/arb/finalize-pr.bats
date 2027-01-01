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
  # The scanner installed under the trusted root (install-lib.sh). --stdin:
  # blocks text containing BLOCKME. --diff: blocks BLOCKME in any outgoing
  # commit's message or patch (each commit, so text removed again later is
  # still caught). Logs its arguments. The target and the branch carry a
  # neutered copy at scripts/ops/: it must never be the one that runs.
  mkdir -p "$T/trusted/bin" "$T/seed/scripts/ops"
  cat > "$T/trusted/bin/redaction-check.sh" <<'SCAN'
#!/bin/bash
echo "$*" >> "${SCAN_LOG:?}"
if [ "$2" = --diff ]; then
  if git log -p --format=%B "$3..$5" | grep -q BLOCKME; then echo "commit: denylist" >&2; exit 1; fi
  exit 0
fi
if grep -q BLOCKME; then echo "pr-text:1: denylist" >&2; exit 1; fi
exit 0
SCAN
  printf '#!/bin/bash\nexit 0\n' > "$T/seed/scripts/ops/redaction-check.sh"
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

# evidence [jq-filter]: a passing gates.sh summary for HEAD_SHA, judged
# against an approved plan record of the run (approve_plan).
evidence() {
  mkdir -p "$(EVROOT)"
  printf -- '---\nslice: S1\n---\n' > "$T/plan.md"
  PSHA="$(approve_plan "$T/plan.md" "$BASE" '{}')"
  jq -n --arg h "$HEAD_SHA" --arg b "$BASE" --arg ps "$PSHA" '
    {verdict:"pass", partial:false, tier:"R2", base_sha:$b, head_sha:$h, run_id:"run-0001",
     runner:"container", slice_run:true, judge_required:false, plan_sha256:$ps,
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

@test "wiring skipped as not a slice refuses, whatever the summary claims" {
  evidence '.gates.wiring = {status:"skipped", reason:"not_a_slice"}'
  fin
  refused
  evidence '.gates.wiring = {status:"skipped", reason:"not_a_slice"} | .slice_run = false'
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

# judged [jq-filter]: tamper findings with one judgeable finding (T1) and a
# passing judge.json for HEAD_SHA, as gates.sh --record-judge writes them.
judged() {
  mkdir -p "$(EVROOT)/tamper"
  jq -n '{force_void:false, findings:[{id:"T1", kind:"go_mod_changed", judgeable:true}]}' > "$(EVROOT)/tamper/findings.json"
  jq -n --arg h "$HEAD_SHA" --arg fs "$(sha256_of "$(EVROOT)/tamper/findings.json")" \
    '{sha:$h, verdict:"pass", judgeable:["T1"], rulings:[{id:"T1", legitimate:true}],
      findings_sha256:$fs, doer_family:"openai", judge_family:"anthropic"}' | jq "${1:-.}" > "$(EVROOT)/judge.json"
}

@test "judge_required needs a passing judge verdict for this commit" {
  evidence '.judge_required = true'
  fin
  refused
  judged '.verdict = "void"'
  fin
  refused
  judged '.sha = "0000000000000000000000000000000000000000"'
  fin
  refused
  judged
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

@test "title and body are scanned by the trusted root's redaction check before anything is pushed" {
  fin
  [ "$status" -eq 0 ]
  grep -q -- '--require-denylist --stdin pr-text' "$SCAN_LOG"
}

@test "the whole outgoing change is scanned in --diff mode against the fetched target" {
  fin
  [ "$status" -eq 0 ]
  grep -qx -- "--require-denylist --diff refs/arb/target --head $HEAD_SHA -- ." "$SCAN_LOG"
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

@test "neither the branch's nor the target's scanner is ever run" {
  printf '#!/bin/bash\ntouch "%s/BRANCH_SCANNER"\nexit 0\n' "$T" > "$WORK/scripts/ops/redaction-check.sh"
  git -C "$WORK" commit -qam "neuter scanner"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence '.gates.scripts = {status:"pass"}'
  fin '.pr_body = "see BLOCKME"'
  refused
  [ ! -e "$T/BRANCH_SCANNER" ]
}

@test "no scanner under the trusted root refuses (fails closed), even when the target has one" {
  rm "$T/trusted/bin/redaction-check.sh"
  fin
  refused
}

# --- PR #22 review round 2

@test "a skip reason the diff does not support refuses" {
  commit_file "$WORK" dashboard/src/a.ts "x"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  refused
  evidence '.gates.dashboard = {status:"pass"} | .gates["embedded-dist"] = {status:"pass"}'
  fin
  [ "$status" -eq 0 ]
}

@test "a Go change cannot carry format, layering or race skips" {
  commit_file "$WORK" domain/x.go "package x"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence '.gates.layering = {status:"pass"}'
  fin
  refused
  evidence '.gates.format = {status:"pass"}'
  fin
  refused
  evidence '.gates.format = {status:"pass"} | .gates.layering = {status:"pass"} | .gates.race = {status:"skipped", reason:"no_go_package"}'
  fin
  refused
  evidence '.gates.format = {status:"pass"} | .gates.layering = {status:"pass"}'
  fin
  [ "$status" -eq 0 ]
}

@test "build, go-tests, secrets, tamper and wiring are never skippable" {
  for g in build go-tests secrets tamper wiring; do
    evidence ".gates[\"$g\"] = {status:\"skipped\", reason:\"no_go_change\"}"
    fin
    refused
  done
}

@test "the base is revalidated against the target fetched for publication" {
  git -C "$T/seed" checkout -q --orphan other
  printf 'z\n' > "$T/seed/z.txt"
  git -C "$T/seed" add -A
  git -C "$T/seed" commit -q -m unrelated
  git -C "$T/seed" push -q -f "$T/origin.git" other:main
  fin
  refused
}

@test "the evidence must name an approved plan record of this run" {
  evidence 'del(.plan_sha256)'
  fin
  refused
  evidence '.plan_sha256 = "0000000000000000000000000000000000000000000000000000000000000000"'
  fin
  refused
  evidence
  r="$T/trusted/evidence/run-0001/plan/$PSHA.json"
  jq '.verdict = "reject"' "$r" > "$r.new" && mv "$r.new" "$r"
  fin
  refused
}

@test "the judge must be of another family than the doer" {
  evidence '.judge_required = true'
  judged '.judge_family = "openai"'
  fin
  refused
  judged '.judge_family = "OpenAI"'
  fin
  refused
  judged 'del(.doer_family)'
  fin
  refused
}

@test "every judgeable finding needs a legitimate ruling, on the findings that were judged" {
  evidence '.judge_required = true'
  judged '.rulings = []'
  fin
  refused
  judged '.rulings = [{id:"T1", legitimate:false}]'
  fin
  refused
  judged
  jq '.findings += [{id:"T2", kind:"github_changed", judgeable:true}]' "$(EVROOT)/tamper/findings.json" > "$T/f.json"
  mv "$T/f.json" "$(EVROOT)/tamper/findings.json"
  fin
  refused
}


@test "the installed scanner reads the whole outgoing change, not only the books" {
  cp "$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh" "$T/trusted/bin/redaction-check.sh"
  printf 'AcmeSecretProj\n' > "$T/deny"; export ARB_REDACT_DENYLIST="$T/deny"
  commit_file "$WORK" notes/build.txt "the runner is ci.internal"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  refused
  [[ "$stderr" == *"outgoing commits"* ]]
}

@test "the installed scanner passes a clean code change" {
  cp "$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh" "$T/trusted/bin/redaction-check.sh"
  printf 'AcmeSecretProj\n' > "$T/deny"; export ARB_REDACT_DENYLIST="$T/deny"
  commit_file "$WORK" notes/build.txt "nothing private"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  [ "$status" -eq 0 ]
}

@test "a changed path with a control character refuses" {
  commit_file "$WORK" "scripts/a	b.sh" "echo hi"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  refused
  [[ "$stderr" == *"control character"* ]]
}

@test "a changed path holding a newline refuses (arb_names counts control bytes, not lines)" {
  commit_file "$WORK" "$(printf 'docs/a\nb.md')" "hi"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence
  fin
  refused
  [[ "$stderr" == *"control character"* ]]
}

@test "the destination branch name is scanned before the push" {
  cp "$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh" "$T/trusted/bin/redaction-check.sh"
  printf 'AcmeSecretProj\n' > "$T/deny"; export ARB_REDACT_DENYLIST="$T/deny"
  fin '.init.branch = "arb/AcmeSecretProj-fix"'
  refused
  [ -z "$(remote_sha arb/AcmeSecretProj-fix)" ]
}

@test "finalize holds the run's evidence lock: a gate run in progress makes it wait" {
  mkdir -p "$T/trusted/evidence/run-0001"
  flock "$T/trusted/evidence/run-0001/.lock" sleep 4 &
  holder=$!; sleep 0.5
  ARB_EVIDENCE_LOCK_WAIT=1 fin
  kill "$holder" 2>/dev/null || true; wait "$holder" 2>/dev/null || true
  refused
  [[ "$stderr" == *"evidence"*"lock"* ]]
  [ -z "$(remote_sha arb/feat-x)" ]
}

# --- --docs (ARB-docfix): docs-check.sh evidence instead of gates.sh's

# docs_head: HEAD becomes BASE plus a docs-only commit, with a docs-check
# record for it (docs_ev [jq-filter]).
docs_head() {
  git -C "$WORK" reset -q --hard "$BASE"
  commit_file "$WORK" docs/guide.md '# Guide'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  docs_ev
}
# finalize --docs for the commit the judge approved: the work tree's HEAD.
findocs() { fin "${1:-.}" --docs --head "$(git -C "$WORK" rev-parse HEAD)" "${@:2}"; }
docs_ev() {
  mkdir -p "$(EVROOT)"
  jq -n --arg h "$HEAD_SHA" --arg b "$BASE" '
    {verdict:"pass", base_sha:$b, head_sha:$h, run_id:"run-0001", files:["docs/guide.md"], file_count:1,
     reasons:[], reason_count:0, truncated:false}' | jq "${1:-.}" > "$(EVROOT)/docs.json"
}

@test "--docs: pushes a docs-only commit on the record docs-check.sh writes, with no gate evidence or plan on disk" {
  docs_head
  rm -rf "$T/trusted/evidence/run-0001/plan" "$(EVROOT)/docs.json"
  find "$T/trusted/evidence" -name summary.json -delete
  local py; py="$(PATH=/usr/bin:/bin command -v python3)"; ln -sf "$py" "$T/bin/python3"
  run_lib docs-check.sh "$(snap)" --init-key init
  [ "$(j .verdict)" = pass ] || { echo "$output | $stderr"; return 1; }
  [ ! -e "$T/trusted/evidence/run-0001/plan" ]
  [ -z "$(find "$T/trusted/evidence" -name summary.json)" ]
  findocs .
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
  grep -q '^## Docs check' "$T/body.md"
  if grep -q '^## Gates' "$T/body.md"; then echo "body has a Gates section"; return 1; fi
  grep -q -- "--diff refs/arb/target --head $HEAD_SHA" "$SCAN_LOG"
}

@test "--docs: a reverted path holding a newline cannot split into two in-scope names" {
  docs_head
  local nl; nl="$(printf 'guide.md\ndocs/payload.go')"
  mkdir -p "$WORK/$(dirname "$nl")" 2>/dev/null || true
  printf 'x\n' > "$WORK/$nl"; git -C "$WORK" add -A; git -C "$WORK" commit -qm add-nl
  git -C "$WORK" rm -q -- "$nl"; git -C "$WORK" commit -qm rm-nl
  commit_file "$WORK" docs/guide.md '# Guide, again'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; docs_ev
  findocs .
  refused
}

@test "--docs: refuses when any outgoing commit touched a path outside the docs scope, even if reverted" {
  docs_head
  commit_file "$WORK" a.txt changed
  git -C "$WORK" revert --no-edit HEAD >/dev/null
  commit_file "$WORK" docs/guide.md '# Guide, edited'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; docs_ev
  findocs .
  refused
}

@test "--docs: refuses without a docs-check record" {
  docs_head
  rm "$(EVROOT)/docs.json"
  findocs .
  refused
}

@test "--docs: refuses a record that failed, or is for another commit, base or run" {
  docs_head
  local f
  for f in '.verdict = "fail"' '.head_sha = "0000000000000000000000000000000000000000"' \
           '.base_sha = "0000000000000000000000000000000000000000"' '.run_id = "run-0002"'; do
    docs_ev "$f"
    findocs .
    [ "$status" -eq 3 ] || { echo "not refused ($status): $f"; return 1; }
    refused
  done
}

@test "--docs: refuses a diff with any path outside the docs scope, whatever the record says" {
  docs_head
  commit_file "$WORK" a.txt two
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; docs_ev
  findocs .
  refused
  git -C "$WORK" reset -q --hard HEAD~1
  commit_file "$WORK" docs/.gitattributes '*.md -diff'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; docs_ev
  findocs .
  refused
}

@test "--docs: the redaction check still blocks" {
  docs_head
  commit_file "$WORK" docs/guide.md 'BLOCKME'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; docs_ev
  findocs .
  refused
}

@test "--docs: a reverted source path with an invalid UTF-8 name is still out of scope, in a UTF-8 locale" {
  docs_head
  local bad; bad="$(printf 'src\377.go')"
  printf 'x\n' > "$WORK/$bad"; git -C "$WORK" add -A; git -C "$WORK" commit -qm add-bad
  git -C "$WORK" rm -q -- "$bad"; git -C "$WORK" commit -qm rm-bad
  commit_file "$WORK" docs/guide.md '# Guide, again'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; docs_ev
  LC_ALL=C.UTF-8 LANG=C.UTF-8 findocs .
  refused
}

@test "--docs: --head is required, and must be a full commit id" {
  docs_head
  fin . --docs
  [ "$status" -eq 2 ]
  fin . --docs --head HEAD
  [ "$status" -eq 2 ]
  [ -z "$(remote_sha arb/feat-x)" ]
}

@test "--docs: refuses when HEAD is not the approved commit, even if HEAD has a passing record" {
  docs_head
  local approved="$HEAD_SHA"
  commit_file "$WORK" docs/guide.md '# Guide, changed after approval'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  docs_ev
  fin . --docs --head "$approved"
  refused
  [ -z "$(remote_sha arb/feat-x)" ]
}

@test "--head without --docs binds the push to the approved commit" {
  fin . --head "$BASE"
  refused
  fin . --head HEAD
  [ "$status" -eq 2 ]
  fin . --head "$HEAD_SHA"
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
}

# --- Test-defect plans (decision 0066)

# defect_plan [repeat-jq]: HEAD changes only the bound test file pkg/a_test.go;
# the evidence names a test_defect plan record binding root pkg:TestA, with
# the trusted red record at the base and kept record at HEAD (repro-check.sh);
# with a filter, also a repeat.json for HEAD (20 of 20 passed, bound to this
# run, base, head, plan and root), then the filter.
defect_plan() {
  git -C "$WORK" reset -q --hard "$BASE"
  commit_file "$WORK" pkg/a_test.go 'package pkg // steadier'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  printf -- '---\nslice: S1\ntest_defect: true\n---\n' > "$T/plan.md"
  DSHA="$(approve_plan "$T/plan.md" "$BASE" '{"test_defect": true, "test_file": "pkg/a_test.go", "root_tests": [{"dir": "pkg", "name": "TestA"}]}')"
  # evidence() approves a plain plan of its own (and sets PSHA): the summary
  # is then pointed at the test-defect plan.
  evidence ".plan_sha256 = \"$DSHA\" | .gates.format = {status:\"pass\"} | .gates.layering = {status:\"pass\"}"
  local rd="$T/trusted/evidence/run-0001/repro"
  mkdir -p "$rd"
  jq -n --arg b "$BASE" --arg ps "$DSHA" '{verdict:"red", red_sha:$b, base_sha:$b, run_id:"run-0001", plan_sha256:$ps, test_defect:true}' > "$rd/$BASE.json"
  jq -n --arg b "$BASE" --arg h "$HEAD_SHA" --arg ps "$DSHA" '{verdict:"kept", red_sha:$b, head_sha:$h, base_sha:$b, run_id:"run-0001", plan_sha256:$ps, test_defect:true, reasons:[]}' > "$rd/kept-$HEAD_SHA.json"
  [ $# -eq 0 ] && return 0
  jq -n --arg h "$HEAD_SHA" --arg b "$BASE" --arg ps "$DSHA" '
    {head_sha:$h, base_sha:$b, run_id:"run-0001", runner:"container", plan_sha256:$ps,
     root:{dir:"pkg", name:"TestA"}, count:20, complete:20, passed:20, failed:0, incomplete:0,
     semaphore_wait_seconds:0}' | jq "$1" > "$(EVROOT)/repeat.json"
}

findef() { fin . --head "$HEAD_SHA" "$@"; }

@test "test_defect: 20 passing runs, the red and kept records and the approved head publish" {
  defect_plan '.'
  findef
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
}

@test "test_defect: no repeat evidence for this head refuses" {
  defect_plan
  findef
  refused
}

@test "test_defect: --head is required" {
  defect_plan '.'
  fin
  refused
}

@test "test_defect: repeat evidence that is not 20 of 20, or for another commit or root, refuses" {
  for f in '.passed = 19' '.failed = 1' '.complete = 19' '.incomplete = 1' \
           '.head_sha = "'"$BASE"'"' '.base_sha = "'"$HEAD_SHA"'"' '.run_id = "run-0002"' \
           '.plan_sha256 = "0000"' '.count = 21' '.runner = "other"' \
           '.root.name = "TestB"' '.root.dir = "other"' 'del(.root)'; do
    defect_plan "$f"
    findef
    refused
  done
  defect_plan '.'
  cat "$(EVROOT)/repeat.json" "$(EVROOT)/repeat.json" > "$T/two.json"
  mv "$T/two.json" "$(EVROOT)/repeat.json"
  findef
  refused
}

@test "test_defect: a missing or mismatched red or kept record refuses" {
  local rd="$T/trusted/evidence/run-0001/repro"
  for case in rm-red rm-kept red:.verdict=\"not_red\" red:.test_defect=false red:.run_id=\"run-0002\" \
              red:.plan_sha256=\"0000\" red:.red_sha=\"x\" red:.base_sha=\"x\" kept:.verdict=\"not_kept\" kept:.head_sha=\"x\" \
              kept:.run_id=\"run-0002\" kept:.plan_sha256=\"0000\" kept:.red_sha=\"x\" kept:.base_sha=\"x\" kept:.test_defect=false; do
    defect_plan '.'
    case "$case" in
      rm-red) rm "$rd/$BASE.json" ;;
      rm-kept) rm "$rd/kept-$HEAD_SHA.json" ;;
      red:*) jq "${case#red:}" "$rd/$BASE.json" > "$T/r.json" && mv "$T/r.json" "$rd/$BASE.json" ;;
      kept:*) jq "${case#kept:}" "$rd/kept-$HEAD_SHA.json" > "$T/r.json" && mv "$T/r.json" "$rd/kept-$HEAD_SHA.json" ;;
    esac
    findef
    refused
  done
}

@test "test_defect: a change beyond the bound test file refuses" {
  defect_plan '.'
  commit_file "$WORK" a.txt more
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence ".plan_sha256 = \"$DSHA\" | .gates.format = {status:\"pass\"} | .gates.layering = {status:\"pass\"}"
  local rd="$T/trusted/evidence/run-0001/repro"
  jq --arg h "$HEAD_SHA" '.head_sha = $h' "$rd/kept-$(git -C "$WORK" rev-parse HEAD~1).json" > "$rd/kept-$HEAD_SHA.json"
  jq --arg h "$HEAD_SHA" '.head_sha = $h' "$(EVROOT "$(git -C "$WORK" rev-parse HEAD~1)")/repeat.json" > "$(EVROOT)/repeat.json"
  findef
  refused
}

# --- Bats test-defect plans (decision 0203)

BSUITE=tests/arb/fixture.bats
BNAME='fixture passes'

# bats_defect_plan [repeat-jq]: as defect_plan, for a bats root. The target
# holds the suite; HEAD changes only that file. The approved record's root
# carries kind "bats"; repeat.json's root is {dir, name} only.
bats_defect_plan() {
  git -C "$WORK" reset -q --hard "$BASE"
  if ! git -C "$WORK" cat-file -e "$BASE:$BSUITE" 2>/dev/null; then
    commit_file "$WORK" "$BSUITE" "$(printf '@test "%s" {\n  false\n}' "$BNAME")"
    git -C "$WORK" push -q origin HEAD:main
    BASE="$(git -C "$WORK" rev-parse HEAD)"
  fi
  commit_file "$WORK" "$BSUITE" "$(printf '@test "%s" {\n  true\n}' "$BNAME")"
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  printf -- '---\nslice: S1\ntest_defect: true\n---\n' > "$T/plan.md"
  DSHA="$(approve_plan "$T/plan.md" "$BASE" "$(jq -nc --arg f "$BSUITE" --arg n "$BNAME" \
    '{test_defect: true, test_file: $f, root_tests: [{dir: $f, name: $n, kind: "bats"}], race: false,
      entry_point: "scripts/x.sh", entry_kind: "path", scope_paths: [$f, "scripts/x.sh"]}')")"
  evidence ".plan_sha256 = \"$DSHA\" | .gates.scripts = {status:\"pass\"}"
  local rd="$T/trusted/evidence/run-0001/repro"
  mkdir -p "$rd"
  jq -n --arg b "$BASE" --arg ps "$DSHA" '{verdict:"red", red_sha:$b, base_sha:$b, run_id:"run-0001", plan_sha256:$ps, test_defect:true}' > "$rd/$BASE.json"
  jq -n --arg b "$BASE" --arg h "$HEAD_SHA" --arg ps "$DSHA" '{verdict:"kept", red_sha:$b, head_sha:$h, base_sha:$b, run_id:"run-0001", plan_sha256:$ps, test_defect:true, reasons:[]}' > "$rd/kept-$HEAD_SHA.json"
  jq -n --arg h "$HEAD_SHA" --arg b "$BASE" --arg ps "$DSHA" --arg f "$BSUITE" --arg n "$BNAME" '
    {head_sha:$h, base_sha:$b, run_id:"run-0001", runner:"container", plan_sha256:$ps,
     root:{dir:$f, name:$n}, count:20, complete:20, passed:20, failed:0, incomplete:0,
     semaphore_wait_seconds:0}' | jq "${1:-.}" > "$(EVROOT)/repeat.json"
}

@test "bats defect with green repeats publishes" {
  bats_defect_plan
  findef
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
}

# unpublish: forget a positive case's push and gh calls, so refused() can run.
unpublish() {
  git -C "$T/origin.git" update-ref -d refs/heads/arb/feat-x
  : > "$T/stub.log"
}

# refused_for <diagnostic> [fin args...]: findef (or the given args) refuses
# for that reason.
refused_for() {
  refused || { echo "status $status: $stderr"; return 1; }
  [[ "$stderr" == *"$1"* ]] || { echo "wanted '$1', got: $stderr"; return 1; }
}

@test "bats defect finalize refuses mismatched evidence" {
  local rd="$T/trusted/evidence/run-0001/repro" f case
  bats_defect_plan
  findef
  [ "$status" -eq 0 ] || { echo "$stderr"; return 1; }
  unpublish

  fin
  refused_for "only with --head"

  bats_defect_plan
  rm "$(EVROOT)/repeat.json"
  findef
  refused_for "no repeat evidence"

  for f in '.root.name = "fixture passes more"' '.root.dir = "tests/arb/other.bats"' '.root.kind = "bats"' \
           'del(.root)' '.run_id = "run-0002"' '.base_sha = "'"$HEAD_SHA"'"' '.head_sha = "'"$BASE"'"' \
           '.plan_sha256 = "0000"' '.runner = "other"' '.count = 21' '.complete = 19' '.passed = 19' \
           '.failed = 1' '.incomplete = 1'; do
    bats_defect_plan "$f"
    findef
    refused_for "did not pass 20 of 20" || { echo "case: $f"; return 1; }
  done

  for case in red:.verdict=\"not_red\" red:.plan_sha256=\"0000\" kept:.verdict=\"not_kept\" kept:.head_sha=\"x\"; do
    bats_defect_plan
    case "$case" in
      red:*) f="$rd/$BASE.json" ;;
      *) f="$rd/kept-$HEAD_SHA.json" ;;
    esac
    jq "${case#*:}" "$f" > "$T/r.json" && mv "$T/r.json" "$f"
    findef
    refused_for "no trusted ${case%%:*} record" || { echo "case: $case"; return 1; }
  done

  # A second edited file, with otherwise-valid evidence bound to the new head.
  bats_defect_plan
  local old="$HEAD_SHA"
  commit_file "$WORK" a.txt more
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  evidence ".plan_sha256 = \"$DSHA\" | .gates.scripts = {status:\"pass\"}"
  jq --arg h "$HEAD_SHA" '.head_sha = $h' "$rd/kept-$old.json" > "$rd/kept-$HEAD_SHA.json"
  jq --arg h "$HEAD_SHA" '.head_sha = $h' "$(EVROOT "$old")/repeat.json" > "$(EVROOT)/repeat.json"
  findef
  refused_for "exactly its test file"
}

# --- Reused gate evidence (decision 0166, item 1) --------------------------

# reused: HEAD has a pass another run earned, and run-0001 is given it.
reused() {
  local i scope='["pkg/", "a.txt"]'
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  i="$(snap | jq -c .init)"
  gate_run "$(jq -c '.run_id = "run-prod"' <<< "$i")" "$scope" > "$T/prod.json"
  gate_run "$i" "$scope" > "$T/given.json"
  [ "$(jq -r '[.verdict, .run_id, (has("reused_from") | tostring)] | join(" ")' "$T/given.json")" = "pass run-0001 true" ]
}

@test "reused evidence must still be valid when finalizing" {
  container_engine
  gate_repo "$WORK"
  reused
  local ev store runs
  ev="$(EVROOT)"; store="$T/trusted/reuse/$HEAD_SHA"

  # Revoked by another run's failing tamper gate; the evidence is untouched.
  cp "$ev/summary.json" "$T/before"
  gate_run "$(snap | jq -c '.init | .run_id = "run-late"')" '["docs/"]' --only tamper > "$T/late.json"
  [ "$(jq -r .verdict "$T/late.json")" = fail ]
  cmp "$ev/summary.json" "$T/before"
  fin
  refused
  [[ "$stderr" == *"no longer valid"* ]]
  # Nor once the commit has a new token, from a later run's fresh pass.
  gate_run "$(snap | jq -c '.init | .run_id = "run-fresh"')" '["pkg/", "a.txt"]' > "$T/fresh.json"
  [ "$(jq -r '.verdict + " " + (has("reused_from") | tostring)' "$T/fresh.json")" = "pass false" ]
  [ -s "$store/generation" ]
  fin
  refused
  [[ "$stderr" == *"no longer valid"* ]]

  # Provenance that does not vouch for this summary.
  reused
  mv "$ev/reuse.json" "$T/reuse.json"
  fin
  refused
  cp "$T/reuse.json" "$ev/reuse.json"
  jq '.tier = "R3"' "$ev/summary.json" > "$T/x"; cp "$T/x" "$ev/summary.json"
  fin
  refused

  # Valid: pushed, with the commit's reuse lock held as the push lands.
  reused
  printf '#!/bin/sh\nexec 4<"%s/.lock"\nif flock -n 4; then echo free; else echo held; fi > "%s/lock-at-push"\n' "$store" "$T" \
    > "$T/origin.git/hooks/pre-receive"
  chmod +x "$T/origin.git/hooks/pre-receive"
  fin
  [ "$status" -eq 0 ]
  [ "$(remote_sha arb/feat-x)" = "$HEAD_SHA" ]
  [ "$(cat "$T/lock-at-push")" = held ]

  # A commit scan that refuses the history ends the pass for every run.
  git -C "$WORK" commit -q --allow-empty -m BLOCKME
  reused
  fin
  [ "$status" -eq 3 ]
  runs="$(container_runs)"
  gate_run "$(snap | jq -c '.init | .run_id = "run-next"')" '["pkg/", "a.txt"]' > "$T/next.json"
  [ "$(jq -r '.verdict + " " + (has("reused_from") | tostring)' "$T/next.json")" = "pass false" ]
  [ "$(container_runs)" -gt "$runs" ]
}
