#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# epic-dispatch.sh --cycle: one dispatcher cycle (docs/designs/2026-12-03-
# arb-epic.md, "Dispatcher" and "Merge rule"). The stub gh plays GitHub: `gh
# api [-X M] <path> [-f k=v]` answers from $T/gh/<M>_<key>.json (key: the path
# with / ? & = : as _), prints <key>.err and fails when that exists, and
# otherwise fails with HTTP 404. Every call is logged to $T/gh.log. The stub
# curl plays the engine as in arb-admission.bats; admission itself is real.
setup() {
  arb_setup
  PY3="$(command -v python3)"; SYNC="$(command -v sync)"; B64="$(command -v base64)"
  isolate_path
  ln -sf "$PY3" "$T/bin/python3"; ln -sf "$SYNC" "$T/bin/sync"; ln -sf "$B64" "$T/bin/base64"
  mkdir -p "$T/home" "$T/gh" "$T/srv"
  export HOME="$T/home"
  export ARB_TRUSTED_ROOT="$T/trusted"
  TR="$ARB_TRUSTED_ROOT"
  mkdir -p "$TR"
  printf 'http://127.0.0.1:8080/api/v1\n' > "$TR/api-url"
  SELF=aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa
  WS="$T/server/workspaces/instances/$SELF"; WORK="$WS/work"
  mkdir -p "$WORK"
  EPIC=ep; ER="$TR/epics/$EPIC"; EBR=epic/x
  mkdir -p "$ER/plans"
  TIP=1111111111111111111111111111111111111111
  PCOMMIT=2222222222222222222222222222222222222222
  PMERGE=3333333333333333333333333333333333333333
  cat > "$T/stubs/gh" <<'S'
#!/bin/sh
[ "$1" = api ] || { echo "stub gh: only api" >&2; exit 2; }
shift; m=GET; path=""; extra=""
while [ $# -gt 0 ]; do
  case "$1" in
    -X) m="$2"; shift ;;
    -f) extra="$extra $2"; shift ;;
    *) path="$1" ;;
  esac
  shift
done
k="$(printf '%s' "$path" | tr '/?&=:' '_____')"
printf '%s %s%s\n' "$m" "$path" "$extra" >> "$STUB_T/gh.log"
f="$STUB_T/gh/${m}_$k"
if [ -e "$f.json" ]; then cat "$f.json"; exit 0; fi
if [ -e "$f.err" ]; then cat "$f.err" >&2; exit 1; fi
echo "gh: Not Found (HTTP 404)" >&2; exit 1
S
  chmod +x "$T/stubs/gh"
  cat > "$T/stubs/curl" <<'S'
#!/bin/sh
out=""; url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -w|--max-time|--noproxy|--proto|--connect-timeout|--max-redirs) shift ;;
    http*) url="$1" ;;
  esac
  shift
done
k="$(printf '%s' "${url#http://127.0.0.1:8080/api/v1}" | tr '/?=&' '____')"
printf '%s\n' "$k" >> "$STUB_T/srv.log"
if grep -qx "$k" "$STUB_T/srv/FAIL" 2>/dev/null; then : > "$out"; printf 500; exit 0; fi
if [ -e "$STUB_T/srv/$k.json" ]; then cp "$STUB_T/srv/$k.json" "$out"; printf 200; else : > "$out"; printf 404; fi
S
  chmod +x "$T/stubs/curl"
  export STUB_T="$T"
  : > "$T/srv/FAIL"; : > "$T/gh.log"
  for s in queued running waiting paused; do
    echo '[]' > "$T/srv/_instances_state_${s}_limit_500_includeDismissed_true.json"
  done
  ghj GET "repos/o/r/git/ref/heads/$EBR" "$(jq -nc --arg s "$TIP" '{object: {type: "commit", sha: $s}}')"
  approval
}

# ghj <method> <path> <json>: a GitHub answer.
ghj() { printf '%s' "$3" > "$T/gh/${1}_$(printf '%s' "$2" | tr '/?&=:' '_____').json"; }
ghe() { printf '%s\n' "$3" > "$T/gh/${1}_$(printf '%s' "$2" | tr '/?&=:' '_____').err"; }
ghrm() { rm -f "$T/gh/${1}_$(printf '%s' "$2" | tr '/?&=:' '_____').json"; }

init_obj() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg t "$EBR" \
    '{work_dir:$w, workspace:$ws, base_sha:"4444444444444444444444444444444444444444", target:$t,
      branch:"arb/ep-kickoff", run_id:"run-epic-0001", repo_url:"https://github.com/o/r.git"}'
}
cyc() { run --separate-stderr sh "$LIB/epic-dispatch.sh" --cycle --init-key init --epic "$EPIC" --max-in-flight "${MAXF:-6}" \
          <<< "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')"
        echo "cycle: $status $output"; echo "stderr: $stderr"; }
j() { printf '%s' "$output" | jq -r "$1"; }
sj() { jq -r "$1" "$ER/state.json"; }

# approval: plans/g1.json with S01 and S02 (S02 depends on S01), and a
# state.json whose slices are pending.
approval() {
  printf 'plan one\n' > "$T/p1"; printf 'plan two\n' > "$T/p2"
  H1="$(sha256sum < "$T/p1" | cut -d' ' -f1)"; H2="$(sha256sum < "$T/p2" | cut -d' ' -f1)"
  jq -nc --arg c "$PCOMMIT" --arg e "$EPIC" --arg b "$EBR" --arg h1 "$H1" --arg h2 "$H2" '
    {generation: 1, epic: $e, commit: $c, run_id: "run-epic-0001", base_sha: "4444444444444444444444444444444444444444",
     epic_branch: $b, epic_scope: "adapter/", final_target: "main", judge_family: "gpt", check_record: "x",
     slices: [{id: "S01", file: "docs/slices/ep/S01.md", plan_sha256: $h1, depends_on: [], contract: false,
               attempt_prefix: "ep-s01-a", status: "ready"},
              {id: "S02", file: "docs/slices/ep/S02.md", plan_sha256: $h2, depends_on: ["S01"], contract: false,
               attempt_prefix: "ep-s02-a", status: "ready"}]}' > "$ER/plans/g1.json"
  jq -nc '{epic: "ep", generation: 1, approval: "plans/g1.json",
           slices: {S01: {status: "pending", attempt_prefix: "ep-s01-a", attempt: 0, child: null, pr: null, head: null, outcome: null, changed_at: "2026-12-04T10:00:00Z"},
                    S02: {status: "pending", attempt_prefix: "ep-s02-a", attempt: 0, child: null, pr: null, head: null, outcome: null, changed_at: "2026-12-04T10:00:00Z"}},
           attempts: {}, retired: {}, consumed: []}' > "$ER/state.json"
  ghj GET "repos/o/r/contents/docs/slices/ep/S01.md?ref=$TIP" "$(jq -nc --arg c "$(base64 -w0 < "$T/p1")" '{type: "file", encoding: "base64", content: $c}')"
  ghj GET "repos/o/r/contents/docs/slices/ep/S02.md?ref=$TIP" "$(jq -nc --arg c "$(base64 -w0 < "$T/p2")" '{type: "file", encoding: "base64", content: $c}')"
}

# pr <n> <head sha> <head ref> <open|merged> [merge commit]: the pulls record.
pr() {
  ghj GET "repos/o/r/pulls/$1" "$(jq -nc --argjson n "$1" --arg h "$2" --arg r "$3" --arg st "$4" --arg m "${5:-}" --arg b "$EBR" '
    {number: $n, state: (if $st == "merged" then "closed" else "open" end), head: {sha: $h, ref: $r, repo: {full_name: "o/r"}},
     base: {ref: $b}, merged_at: (if $st == "merged" then "2026-12-04T11:00:00Z" else null end),
     merge_commit_sha: (if $m == "" then null else $m end), mergeable_state: (if $st == "behind" then "behind" else "clean" end)}')"
}
plans_pr() {
  pr 70 "$PCOMMIT" "arb/ep-plans-g1" "${1:-open}" "${2:-}"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" \
    "$(jq -nc --arg h "$PCOMMIT" '[{number: 70, head: {ref: "arb/ep-plans-g1", sha: $h}}]')"
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"files": [{"filename": "docs/slices/ep/S01.md"}, {"filename": "docs/slices/ep/S02.md"}]}'
  ghj GET "repos/o/r/commits/$PCOMMIT/check-runs?per_page=100&filter=latest" '{"check_runs": []}'
}
# anc <sha> [status]: compare <sha>...TIP.
anc() { ghj GET "repos/o/r/compare/$1...$TIP" "$(jq -nc --arg s "${2:-ahead}" '{status: $s}')"; }

# green <pr> <head> <head ref> [test conclusion] [redaction message]: every
# required check accepted for that head.
green() {
  local n="$1" h="$2" ref="$3" tc="${4:-success}" msg="${5:-pr=$1 head=$2}"
  ghj GET "repos/o/r/commits/$h/check-runs?per_page=100&filter=latest" "$(jq -nc --arg tc "$tc" '
    {check_runs: [
      {id: 901, name: "test", app: {slug: "github-actions"}, status: "completed", conclusion: $tc, check_suite: {id: 51}},
      {id: 902, name: "font-portability", app: {slug: "github-actions"}, status: "completed", conclusion: "success", check_suite: {id: 51}},
      {id: 903, name: "redaction", app: {slug: "github-actions"}, status: "completed", conclusion: "success", check_suite: {id: 52}}]}')"
  ghj GET "repos/o/r/actions/runs?check_suite_id=51&per_page=10" "$(jq -nc --arg h "$h" --arg r "$ref" '
    {workflow_runs: [{id: 7001, path: ".github/workflows/layout.yml", event: "pull_request", head_sha: $h, head_branch: $r, run_attempt: 1}]}')"
  ghj GET "repos/o/r/actions/runs?check_suite_id=52&per_page=10" '{"workflow_runs": [{"id": 7002, "path": ".github/workflows/books.yml", "event": "pull_request_target", "head_sha": "x", "head_branch": "y", "run_attempt": 1}]}'
  ghj GET "repos/o/r/actions/runs/7001/attempts/1/jobs?per_page=100" '{"jobs": [{"name": "test", "check_run_url": "https://api.github.com/repos/o/r/check-runs/901"}, {"name": "font-portability", "check_run_url": "https://api.github.com/repos/o/r/check-runs/902"}]}'
  ghj GET "repos/o/r/actions/runs/7002/attempts/1/jobs?per_page=100" '{"jobs": [{"name": "redaction", "check_run_url": "https://api.github.com/repos/o/r/check-runs/903"}]}'
  ghj GET "repos/o/r/check-runs/903/annotations?per_page=100" "$(jq -nc --arg m "$msg" '[{title: "arb-redaction", annotation_level: "notice", message: $m}]')"
}
merge_ok() { ghj PUT "repos/o/r/pulls/$1/merge" "$(jq -nc --arg s "$2" '{merged: true, sha: $s}')"; }

# The plans PR merged (with its intent recorded), so slices can start.
plans_merged() {
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  jq --arg m "$PMERGE" '.plans = {number: 70, head: "2222222222222222222222222222222222222222", status: "merged", merge_commit: $m, authorised_at: "2026-12-04T10:00:00Z"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
}

# --- before anything --------------------------------------------------------------

@test "no approval: stuck, nothing written" {
  rm "$ER/state.json"
  cyc
  [ "$status" -eq 0 ]
  [ "$(j .action)" = stuck ]; [ "$(j .reason)" = no_approval ]
}

@test "the maintenance flag: wait, and nothing is read or written" {
  mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = maintenance ]
  cmp "$ER/state.json" "$T/before"
  [ ! -s "$T/gh.log" ]
}

@test "bad arguments exit 2" {
  run --separate-stderr sh "$LIB/epic-dispatch.sh" --cycle --init-key init --epic "$EPIC" --max-in-flight 2 <<< '{}'
  [ "$status" -eq 2 ]
  run --separate-stderr sh "$LIB/epic-dispatch.sh" --cycle --init-key init --epic "$EPIC" --max-in-flight 6 --check-key c <<< '{}'
  [ "$status" -eq 2 ]
}

# --- the plans PR --------------------------------------------------------------------

@test "the plans PR not yet published: stuck plans_pr_missing" {
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" '[]'
  cyc
  [ "$(j .action)" = stuck ]; [ "$(j .reason)" = plans_pr_missing ]
}

@test "the plans PR waits for its checks, then is merged at the pinned commit" {
  plans_pr
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = plans_checks ]
  [ "$(sj .plans.number)" = 70 ]
  green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  cyc
  [ "$(j .reason)" = plans_merging ]
  grep -qx "PUT repos/o/r/pulls/70/merge sha=$PCOMMIT merge_method=merge" "$T/gh.log"
  [ "$(sj '.plans | [.status, .merge_commit, .owner_merge] | map(tostring) | join(" ")')" = "merged $PMERGE false" ]
  [ "$(sj '.plans.checks | [.test, ."font-portability", .redaction] | map(tostring) | join(",")')" = "901,902,903" ]
}

@test "a plans PR moved off the approved commit: stuck plans_pr_changed, never merged" {
  pr 70 5555555555555555555555555555555555555555 arb/ep-plans-g1 open
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" '[{"number": 70, "head": {"ref": "arb/ep-plans-g1"}}]'
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log"
}

@test "a failed or unbound check stops the plans PR: stuck plans_ci_failed" {
  plans_pr
  for v in "failure" "success|pr=70 head=9999999999999999999999999999999999999999"; do
    approval; plans_pr
    green 70 "$PCOMMIT" arb/ep-plans-g1 "${v%%|*}" "$( [ "$v" = failure ] && echo "pr=70 head=$PCOMMIT" || echo "${v#*|}")"
    cyc
    [ "$(j .reason)" = plans_ci_failed ]
    ! grep -q '^PUT' "$T/gh.log"
  done
}

@test "the plans PR's skipped test needs the trusted docs-only classification" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
  ! grep -q '^PUT' "$T/gh.log"
}

@test "a behind plans PR: stuck plans_needs_sync" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  ghe PUT "repos/o/r/pulls/70/merge" "gh: Head branch was modified. (HTTP 405)"
  pr 70 "$PCOMMIT" arb/ep-plans-g1 behind
  cyc
  [ "$(j .reason)" = plans_needs_sync ]
}

@test "a plans PR merged by hand at the approved commit is adopted as an owner merge" {
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged true" ]
}

# --- starts ---------------------------------------------------------------------------

@test "a ready slice starts: two reservations, a launch intent, and the start inputs" {
  plans_merged
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.slice)" = S01 ]
  [ "$(j '.start.inputs | [.slug, .arb_launch, .expect_fresh, .expect_ancestors, .plan_path] | join(" ")')" = \
    "ep-s01-a1 slice:ep-s01-a1 true $PMERGE docs/slices/ep/S01.md" ]
  [ "$(j .start.inputs.expect_plan_sha256)" = "$H1" ]
  [ "$(sj '.slices.S01 | [.status, .attempt, .launch.slug, .launch.spawner] | map(tostring) | join(" ")')" = "launching 1 ep-s01-a1 $SELF" ]
  [ "$(jq -r '[.reservations[].token] | join(",")' "$TR/arb-admission.json")" = "slice:ep-s01-a1,slice:ep-s01-a1/review" ]
  [ "$(jq -r '.reservations[0].parent' "$TR/arb-admission.json")" = "$SELF" ]
}

@test "an existing attempt branch moves the attempt on" {
  plans_merged
  ghj GET "repos/o/r/git/ref/heads/arb/ep-s01-a1" '{"object": {"type": "commit", "sha": "x"}}'
  cyc
  [ "$(j .start.inputs.slug)" = ep-s01-a2 ]
  [ "$(sj '.attempts["ep-s01-a"]')" = 2 ]
}

@test "a plan whose bytes changed on the epic branch is blocked, never started" {
  plans_merged
  ghj GET "repos/o/r/contents/docs/slices/ep/S01.md?ref=$TIP" "$(jq -nc --arg c "$(printf 'other\n' | base64 -w0)" '{type: "file", encoding: "base64", content: $c}')"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked plan_changed" ]
  [ "$(j .action)" = stuck ]
}

@test "the last capacity slot: no start, wait capacity, nothing reserved" {
  plans_merged
  MAXF=3
  for t in a b; do sh "$LIB/arb-admission.sh" --reserve --workflow ARB-fix --token "h-$t" --limit 6 >/dev/null; done
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = capacity ]
  [ "$(sj .slices.S01.status)" = pending ]
  [ "$(jq -r '.reservations | length' "$TR/arb-admission.json")" = 2 ]
}

@test "the maintenance flag appearing between selection and mutation stops the start" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  # The flag appears while admission runs: after the cycle's own checks.
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = maintenance ]
  [ "$(j '.start // "none"')" = none ]
}

@test "a contract slice blocks every start until it is merged" {
  plans_merged
  jq '.slices.S02.status = "contract"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(j .action)" = stuck ]
  [ "$(sj .slices.S01.status)" = pending ]
}

# --- launching and running ---------------------------------------------------------

launching() {
  jq --arg sp "$SELF" '.slices.S01 |= (.status = "launching" | .attempt = 1
     | .launch = {slug: "ep-s01-a1", token: "slice:ep-s01-a1", spawner: $sp, at: "2026-12-04T10:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
}
C=cccccccc-cccc-4ccc-8ccc-cccccccccccc
R=dddddddd-dddd-4ddd-8ddd-dddddddddddd
kids() { local p="$1"; shift; jq -nc --arg p "$p" '$ARGS.positional | map(split(":") | {id: .[0], workflowName: .[1], parentInstanceId: $p})' --args "$@" \
           > "$T/srv/_instances_parent_${p}_limit_500_includeDismissed_true.json"; }
inst() { jq -nc --arg i "$1" --arg w "$2" --arg s "$3" '{id:$i, workflowName:$w, state:$s, updatedAt:"2026-12-04T10:00:00Z"}' > "$T/srv/_instances_$1.json"; }
vars() { printf '%s' "$2" > "$T/srv/_instances_$1_variables.json"; }

@test "a crash after the launch intent: the child is adopted by its slug, never relaunched" {
  plans_merged; launching
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a9", "outcome": "running"}'
  cyc
  [ "$(j .action)" = wait ]
  [ "$(sj .slices.S01.status)" = launching ]
  jq --arg sp "$SELF" '.slices.S01.launch.spawner = $sp' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "running"}'
  inst "$C" ARB-slice running
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "running $C" ]
}

@test "a child that finished while the epic was down is adopted with its outcome" {
  plans_merged; launching
  kids "$SELF" "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "pass_cap"}'
  inst "$C" ARB-slice completed
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "failed pass_cap" ]
}

@test "running children map to their outcomes" {
  plans_merged
  for row in "completed:halted:halted" "cancelled:running:failed" "failed:running:failed" "failed::failed" "paused:running:running"; do
    jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1"})' \
      "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    IFS=: read -r st oc want <<< "$row"
    inst "$C" ARB-slice "$st"
    vars "$C" "$(jq -nc --arg o "$oc" '{slug: "ep-s01-a1"} + (if $o == "" then {} else {outcome: $o} end)')"
    cyc
    [ "$(sj .slices.S01.status)" = "$want" ]
  done
}

# --- approved slices and the merge rule ------------------------------------------

HEADF=6666666666666666666666666666666666666666
SMERGE=7777777777777777777777777777777777777777
approved() {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice completed
  vars "$C" "$(jq -nc --arg r "$R" '{slug: "ep-s01-a1", outcome: "approved", review: {childInstanceId: $r}}')"
  kids "$C" "$R:ARB-review"
  inst "$R" ARB-review completed
  vars "$R" "$(jq -nc --arg h "$HEADF" '{outcome: "approved", init: {run_id: "run-review-0001"},
      finalize: {head_sha: $h, pr_number: 81}, gates: {head_sha: $h}, "plan-keep": {head_sha: $h}}')"
  mkdir -p "$TR/evidence/run-review-0001/$HEADF"
  jq -nc --arg h "$HEADF" '{verdict: "pass", partial: false, head_sha: $h, run_id: "run-review-0001", judge_required: false}' \
    > "$TR/evidence/run-review-0001/$HEADF/summary.json"
  pr 81 "$HEADF" arb/ep-s01-a1 open
  ghj GET "repos/o/r/commits/$HEADF/check-runs?per_page=100&filter=latest" '{"check_runs": []}'
}

@test "an approved slice is authorised at its final review head, waits for checks, then merges" {
  approved
  cyc
  [ "$(sj '.slices.S01 | [.status, .head, .pr] | map(tostring) | join(" ")')" = "approved $HEADF 81" ]
  [ "$(j .reason)" = in_flight ]
  green 81 "$HEADF" arb/ep-s01-a1
  merge_ok 81 "$SMERGE"
  cyc
  [ "$(j .reason)" = slice_merging ]
  grep -qx "PUT repos/o/r/pulls/81/merge sha=$HEADF merge_method=merge" "$T/gh.log"
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
}

@test "the PR at the slice's first publication, not the final review head: blocked pr_changed" {
  approved
  pr 81 5555555555555555555555555555555555555555 arb/ep-s01-a1 open
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked pr_changed" ]
  ! grep -q '^PUT' "$T/gh.log"
}

@test "review heads that disagree, or failed gate evidence, are no receipt" {
  approved
  vars "$R" "$(jq -nc --arg h "$HEADF" '{outcome: "approved", init: {run_id: "run-review-0001"},
      finalize: {head_sha: $h, pr_number: 81}, gates: {head_sha: "5555555555555555555555555555555555555555"}, "plan-keep": {head_sha: $h}}')"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked no_receipt" ]
}

@test "a crash after the merge: the merging intent is completed from GitHub, not an owner merge" {
  approved
  cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {at: "2026-12-04T10:00:00Z", head: $h}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ]
  ! grep -q '^PUT' "$T/gh.log"
}

@test "a merge of another head is foreign_merge" {
  approved
  cyc
  pr 81 5555555555555555555555555555555555555555 arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked foreign_merge" ]
}

@test "a behind slice branch: needs_sync" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghe PUT "repos/o/r/pulls/81/merge" "gh: Head branch was modified. (HTTP 405)"
  pr 81 "$HEADF" arb/ep-s01-a1 behind
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "needs_sync behind" ]
}

@test "pending checks wait under 90 minutes and fail after" {
  approved
  cyc
  ghj GET "repos/o/r/commits/$HEADF/check-runs?per_page=100&filter=latest" '{"check_runs": []}'
  cyc
  [ "$(sj .slices.S01.status)" = approved ]
  jq '.slices.S01.authorised_at = "2000-01-01T00:00:00Z"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(sj .slices.S01.status)" = ci_failed ]
}

@test "S02 starts only from a tip carrying S01's merge commit" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  cyc
  anc "$SMERGE" behind
  cyc
  [ "$(sj '.slices.S02 | [.status, .blocker] | join(" ")')" = "blocked deps_not_on_branch" ]
  jq '.slices.S02 |= (.status = "pending" | .blocker = null)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  anc "$SMERGE"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"
  cyc
  [ "$(j .start.slice)" = S02 ]
  [ "$(j .start.inputs.expect_ancestors)" = "$PMERGE,$SMERGE" ]
}

# --- requests, errors, the end ----------------------------------------------------------

@test "a retry request applies once when its expect matches; a stale one is recorded" {
  plans_merged
  jq '.slices.S01 |= (.status = "failed" | .attempt = 1 | .blocker = "pass_cap")' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "slice": "S01", "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r1.json"
  echo '{"action": "retry", "slice": "S01", "expect": {"attempt": 7, "status": "failed"}}' > "$ER/requests/r2.json"
  cyc
  [ "$(j .start.inputs.slug)" = ep-s01-a2 ]
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | join(",")')" = "r1=applied,r2=stale" ]
  cyc
  [ "$(sj '.consumed | length')" = 2 ]
}

@test "six unreachable cycles in a row: stuck unreachable; a clean cycle resets the count" {
  ghe GET "repos/o/r/git/ref/heads/$EBR" "gh: Server Error (HTTP 502)"
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = unreachable ]; [ "$(j .action)" = wait ]; done
  cyc
  [ "$(j .action)" = stuck ]; [ "$(j .reason)" = unreachable ]
  rm "$T/gh/GET_$(printf '%s' "repos/o/r/git/ref/heads/$EBR" | tr '/?&=:' '_____').err"
  ghj GET "repos/o/r/git/ref/heads/$EBR" "$(jq -nc --arg s "$TIP" '{object: {type: "commit", sha: $s}}')"
  plans_merged
  cyc
  [ "$(sj .unreachable)" = 0 ]
}

@test "every slice merged: done" {
  plans_merged
  jq '.slices[] |= (.status = "merged")' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(j .action)" = done ]
}

@test "a start stopped by maintenance after its reservation resumes on the same attempt and reservation" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  [ "$(j .reason)" = maintenance ]
  [ "$(sj .slices.S01.status)" = pending ]
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.slug)" = ep-s01-a1 ]
  [ "$(jq -r '.reservations | length' "$TR/arb-admission.json")" = 2 ]
}

@test "maintenance after the launch intent: the same start is re-emitted by this instance, not a new attempt" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  # The flag appears once the launch intent is durable.
  cat > "$T/stubs/sync" <<S
#!/bin/sh
case "\$1" in "$ER") grep -q launching "$ER/state.json" && : > "$HOME/.arbitron/maintenance" ;; esac
exec $SYNC "\$@"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$(j .reason)" = maintenance ]
  [ "$(sj .slices.S01.status)" = launching ]
  rm "$T/stubs/sync" "$HOME/.arbitron/maintenance"
  kids "$SELF"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.slug)" = ep-s01-a1 ]
  [ "$(sj .slices.S01.attempt)" = 1 ]
}

@test "a launching slice of another spawner with no child stays launching" {
  plans_merged; launching
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee
  cyc
  [ "$(sj .slices.S01.status)" = launching ]
  [ "$(j '.start // "none"')" = none ]
}

@test "a check from another workflow or event is not accepted" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj GET "repos/o/r/actions/runs?check_suite_id=51&per_page=10" "$(jq -nc --arg h "$PCOMMIT" '
    {workflow_runs: [{id: 7001, path: ".github/workflows/other.yml", event: "pull_request", head_sha: $h, head_branch: "arb/ep-plans-g1", run_attempt: 1}]}')"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
  ! grep -q '^PUT' "$T/gh.log"
}

@test "a plans PR whose diff leaves the epic's slice directory is never merged" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"files": [{"filename": "docs/slices/ep/S01.md"}, {"filename": "cmd/x.go"}]}'
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log"
}

@test "a dependent slice waits while its dependency is unmerged" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice running
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "running"}'
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = in_flight ]
  [ "$(sj '.slices.S02 | [.status, (.blocker // "none")] | join(" ")')" = "pending none" ]
}

@test "a child of another slug is never adopted" {
  plans_merged; launching
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s02-a1", "outcome": "running"}'
  inst "$C" ARB-slice running
  cyc
  [ "$(sj '.slices.S01 | [.status, (.child // "none")] | join(" ")')" = "launching none" ]
}

@test "an adopt request moves a failed slice to its retried child" {
  plans_merged
  jq '.slices.S01 |= (.status = "failed" | .attempt = 1 | .launch = {slug: "ep-s01-a1"})' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  jq -nc --arg c "$C" '{action: "adopt", slice: "S01", child: $c, expect: {attempt: 1, status: "failed"}}' > "$ER/requests/a1.json"
  inst "$C" ARB-slice running
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "running"}'
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "running $C" ]
}

@test "a later generation closes the earlier generation's open plans PR" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" '[{"number": 70, "state": "open", "head": {"ref": "arb/ep-plans-g1"}}]'
  ghj PATCH "repos/o/r/pulls/70" '{}'
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g2&state=all&per_page=100" '[]'
  cyc
  grep -qx "PATCH repos/o/r/pulls/70 state=closed" "$T/gh.log"
  [ "$(j .reason)" = plans_pr_missing ]
}
