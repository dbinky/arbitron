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
  # Launch tokens: arb:<uuid>, deterministic here (the Nth launch's uuid).
  cat > "$T/stubs/uuidgen" <<S
#!/bin/sh
n=\$(( \$(cat "$T/uuid.n" 2>/dev/null || echo 0) + 1 )); echo "\$n" > "$T/uuid.n"
printf '00000000-0000-4000-8000-%012d\\n' "\$n"
S
  chmod +x "$T/stubs/uuidgen"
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
[ -x "$STUB_T/ghhook" ] && "$STUB_T/ghhook" "$m" "$k"
f="$STUB_T/gh/${m}_$k"
if [ -e "$f.json" ]; then cat "$f.json"; [ ! -x "$f.after" ] || "$f.after"; exit 0; fi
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
  # The epic instance's own children (the 400-attempt cap reads them).
  echo '[]' > "$T/srv/_instances_parent_${SELF}_limit_500_offset_0_includeDismissed_true.json"
  # A terminal child with no finalize PR: its attempt branch has none unless
  # a test says otherwise (branch_pr).
  for s in s01 s02 s03; do for a in 1 2 3 4 5; do
    ghj GET "repos/o/r/pulls?head=o:arb/ep-$s-a$a&state=all&per_page=100" '[]'
  done; done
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
cyc() { fill_launch "$ER/state.json"; run --separate-stderr sh "$LIB/epic-dispatch.sh" --cycle --init-key init --epic "$EPIC" --max-in-flight "${MAXF:-6}" --merges "${MERGES:-auto}" \
          <<< "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')"
        echo "cycle: $status $output"; echo "stderr: $stderr"; }
j() { printf '%s' "$output" | jq -r "$1"; }
sj() { jq -r "$1" "$ER/state.json"; }

# approval: plans/g1.json with S01 and S02 (S02 depends on S01), and a
# state.json whose slices are pending.
approval() {
  printf -- '---\nslice: S01\n---\n\n# Runner registry\n\nplan one\n' > "$T/p1"
  printf 'plan two, no heading\n' > "$T/p2"
  H1="$(sha256sum < "$T/p1" | cut -d' ' -f1)"; H2="$(sha256sum < "$T/p2" | cut -d' ' -f1)"
  jq -nc --arg c "$PCOMMIT" --arg e "$EPIC" --arg b "$EBR" --arg h1 "$H1" --arg h2 "$H2" '
    {generation: 1, epic: $e, commit: $c, run_id: "run-epic-0001", base_sha: "4444444444444444444444444444444444444444", repo: "https://github.com/o/r.git",
     epic_branch: $b, epic_scope: "adapter/", final_target: "main", judge_family: "gpt", check_record: "x",
     slices: [{id: "S01", file: "docs/slices/ep/S01.md", plan_sha256: $h1, depends_on: [], contract: false,
               attempt_prefix: "ep-s01-a", status: "ready"},
              {id: "S02", file: "docs/slices/ep/S02.md", plan_sha256: $h2, depends_on: ["S01"], contract: false,
               attempt_prefix: "ep-s02-a", status: "ready"}]}' > "$ER/plans/g1.json"
  jq -nc --arg b "$EBR" '{epic: "ep", generation: 1, approval: "plans/g1.json",
           identity: {repo: "https://github.com/o/r.git", epic_branch: $b},
           slices: {S01: {status: "pending", attempt_prefix: "ep-s01-a", attempt: 0, child: null, pr: null, head: null, outcome: null, changed_at: "2026-12-04T10:00:00Z"},
                    S02: {status: "pending", attempt_prefix: "ep-s02-a", attempt: 0, child: null, pr: null, head: null, outcome: null, changed_at: "2026-12-04T10:00:00Z"}},
           attempts: {}, retired: {}, consumed: []}' > "$ER/state.json"
  plan_tree
}

# plan_tree [S01 mode]: the tip's tree docs/slices/ep/{S01,S02}.md through the
# git data API, the blobs holding $T/p1 and $T/p2.
plan_tree() {
  local m1="${1:-100644}"
  ghj GET "repos/o/r/git/commits/$TIP" '{"tree": {"sha": "a000000000000000000000000000000000000000"}}'
  ghj GET "repos/o/r/git/trees/a000000000000000000000000000000000000000" '{"truncated": false, "tree": [{"path": "docs", "type": "tree", "mode": "040000", "sha": "a100000000000000000000000000000000000000"}]}'
  ghj GET "repos/o/r/git/trees/a100000000000000000000000000000000000000" '{"truncated": false, "tree": [{"path": "slices", "type": "tree", "mode": "040000", "sha": "a200000000000000000000000000000000000000"}]}'
  ghj GET "repos/o/r/git/trees/a200000000000000000000000000000000000000" '{"truncated": false, "tree": [{"path": "ep", "type": "tree", "mode": "040000", "sha": "a300000000000000000000000000000000000000"}]}'
  ghj GET "repos/o/r/git/trees/a300000000000000000000000000000000000000" "$(jq -nc --arg m "$m1" '{truncated: false, tree: [
    {path: "S01.md", type: "blob", mode: $m, sha: "b100000000000000000000000000000000000000"},
    {path: "S02.md", type: "blob", mode: "100644", sha: "b200000000000000000000000000000000000000"}]}')"
  ghj GET "repos/o/r/git/blobs/b100000000000000000000000000000000000000" "$(jq -nc --arg c "$(base64 < "$T/p1")" '{encoding: "base64", content: $c}')"
  ghj GET "repos/o/r/git/blobs/b200000000000000000000000000000000000000" "$(jq -nc --arg c "$(base64 < "$T/p2")" '{encoding: "base64", content: $c}')"
}

# pr <n> <head sha> <head ref> <open|merged> [merge commit]: the pulls record.
pr() {
  ghj GET "repos/o/r/pulls/$1" "$(jq -nc --argjson n "$1" --arg h "$2" --arg r "$3" --arg st "$4" --arg m "${5:-}" --arg b "$EBR" '
    {number: $n, title: "ep: Runner registry", body: "Slice body.\r\nLine two.",
     state: (if $st == "merged" then "closed" else "open" end), head: {sha: $h, ref: $r, repo: {full_name: "o/r"}},
     base: {ref: $b, repo: {full_name: "o/r"}}, merged_at: (if $st == "merged" then "2026-12-04T11:00:00Z" else null end),
     merge_commit_sha: (if $m == "" then null else $m end), mergeable_state: (if $st == "behind" then "behind" else "clean" end)}')"
}
plans_pr() {
  pr 70 "$PCOMMIT" "arb/ep-plans-g1" "${1:-open}" "${2:-}"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" \
    "$(jq -nc --arg h "$PCOMMIT" '[{number: 70, head: {ref: "arb/ep-plans-g1", sha: $h}}]')"
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"merge_base_commit": {"sha": "4444444444444444444444444444444444444444"}, "files": [{"filename": "docs/slices/ep/S01.md"}, {"filename": "docs/slices/ep/S02.md"}]}'
  ghj GET "repos/o/r/commits/$PCOMMIT/check-runs?per_page=100&filter=latest" '{"check_runs": []}'
  [ "${1:-open}" != merged ] || scoped "$2" "${3:-}"
}
# scoped <merge> [files json]: the merge commit, first parent the tip, and
# what it changed against it (default: the slice plans).
scoped() {
  ghj GET "repos/o/r/git/commits/$1" "$(jq -nc --arg t "$TIP" '{parents: [{sha: $t}]}')"
  ghj GET "repos/o/r/compare/$TIP...$1" "$(jq -nc --argjson f "${2:-[\"docs/slices/ep/S01.md\",\"docs/slices/ep/S02.md\"]}" '{files: [$f[] | {filename: .}]}')"
}
# anc <sha> [status]: compare <sha>...TIP.
anc() { ghj GET "repos/o/r/compare/$1...$TIP" "$(jq -nc --arg s "${2:-ahead}" '{status: $s}')"; }

# green <pr> <head> <head ref> [test conclusion] [redaction message]: every
# required check accepted for that head.
green() {
  local n="$1" h="$2" ref="$3" tc="${4:-success}"
  local txt th bh
  th="$(jq -j '.title // ""' "$T/gh/GET_repos_o_r_pulls_$1.json" | sha256sum | cut -d' ' -f1)"
  bh="$(jq -j '.body // ""' "$T/gh/GET_repos_o_r_pulls_$1.json" | sha256sum | cut -d' ' -f1)"
  txt="$(printf '%s\n%s\n' "$th" "$bh" | sha256sum | cut -d' ' -f1)"
  local msg="${5:-pr=$1 head=$2 text=$txt}"
  ghj GET "repos/o/r/commits/$h/check-runs?per_page=100&filter=latest" "$(jq -nc --arg tc "$tc" '
    {check_runs: [
      {id: 901, name: "test", app: {slug: "github-actions"}, status: "completed", conclusion: $tc, check_suite: {id: 51}},
      {id: 902, name: "font-portability", app: {slug: "github-actions"}, status: "completed", conclusion: "success", check_suite: {id: 51}},
      {id: 903, name: "redaction", app: {slug: "github-actions"}, status: "completed", conclusion: "success", check_suite: {id: 52}}]}')"
  ghj GET "repos/o/r/actions/runs?check_suite_id=51&per_page=10" "$(jq -nc --arg h "$h" --arg r "$ref" '
    {workflow_runs: [{id: 7001, path: ".github/workflows/layout.yml", event: "pull_request", head_sha: $h, head_branch: $r, run_attempt: 1,
                      pull_requests: [{number: ($n | tonumber), base: {ref: $b}}]}]}' --arg n "$n" --arg b "$EBR")"
  ghj GET "repos/o/r/actions/runs?check_suite_id=52&per_page=10" "$(jq -nc --arg n "$n" --arg b "$EBR" '{workflow_runs: [{id: 7002,
    path: ".github/workflows/books.yml", event: "pull_request_target", head_sha: "x", head_branch: "y", run_attempt: 1,
    pull_requests: [{number: ($n | tonumber), base: {ref: $b}}]}]}')"
  ghj GET "repos/o/r/actions/runs/7001/attempts/1/jobs?per_page=100" '{"jobs": [{"name": "test", "check_run_url": "https://api.github.com/repos/o/r/check-runs/901"}, {"name": "font-portability", "check_run_url": "https://api.github.com/repos/o/r/check-runs/902"}]}'
  ghj GET "repos/o/r/actions/runs/7002/attempts/1/jobs?per_page=100" '{"jobs": [{"name": "redaction", "check_run_url": "https://api.github.com/repos/o/r/check-runs/903"}]}'
  ghj GET "repos/o/r/check-runs/903/annotations?per_page=100" "$(jq -nc --arg m "$msg" '[{title: "arb-redaction", annotation_level: "notice", message: $m}]')"
}
# merge_ok <pr> <merge commit>: GitHub merges the PR (its record shows it
# merged on its base) and the merge commit is on the epic branch.
merge_ok() {
  ghj PUT "repos/o/r/pulls/$1/merge" "$(jq -nc --arg s "$2" '{merged: true, sha: $s}')"
  anc "$2"
  scoped "$2" "${MERGE_FILES:-}"
  cat > "$T/gh/PUT_repos_o_r_pulls_$1_merge.after" <<S
#!/bin/sh
f="$T/gh/GET_repos_o_r_pulls_$1.json"
jq '.state = "closed" | .merged_at = "2026-12-04T11:00:00Z" | .merge_commit_sha = "$2"' "\$f" > "\$f.new" && mv "\$f.new" "\$f"
S
  chmod +x "$T/gh/PUT_repos_o_r_pulls_$1_merge.after"
}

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

@test "--merges is required with --cycle, owner or auto only, and only for --cycle" {
  for m in "" "--merges" "--merges sometimes" "--merges auto --merges auto"; do
    # shellcheck disable=SC2086 # the flags are split on purpose
    run --separate-stderr sh "$LIB/epic-dispatch.sh" --cycle --init-key init --epic "$EPIC" --max-in-flight 6 $m <<< '{}'
    [ "$status" -eq 2 ]
  done
  run --separate-stderr sh "$LIB/epic-dispatch.sh" --critic-pack --init-key init --epic "$EPIC" --check-key c --merges owner <<< '{}'
  [ "$status" -eq 2 ]
}

# --- --merges owner (decision 0009: nothing merges unattended until the token split) ---

@test "owner merges: a green plans PR is reported for the owner and never merged by the dispatcher" {
  MERGES=owner
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = plans_owner_merge ]
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(sj '.plans | [.status, (.merging // "none")] | join(" ")')" = "open none" ]
}

@test "owner merges: a plans PR the owner merged at the approved commit is adopted" {
  MERGES=owner
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged true" ]
}

@test "owner merges: a plans PR whose text changed after the redaction check is never handed to the owner" {
  MERGES=owner
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  f="$T/gh/GET_repos_o_r_pulls_70.json"; jq '.body = "edited"' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a behind plans PR is plans_needs_sync, not handed to the owner" {
  MERGES=owner
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  f="$T/gh/GET_repos_o_r_pulls_70.json"; jq '.mergeable_state = "behind"' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(j .reason)" = plans_needs_sync ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a plans PR green after a CI rerun is handed to the owner and saved open" {
  MERGES=owner
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 failure "pr=70 head=$PCOMMIT"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]; [ "$(sj .plans.status)" = ci_failed ]
  green 70 "$PCOMMIT" arb/ep-plans-g1
  cyc
  [ "$(j .reason)" = plans_owner_merge ]; [ "$(sj .plans.status)" = open ]
}

@test "owner merges: a plans PR green after a rerun but behind is plans_needs_sync and no longer ci_failed" {
  MERGES=owner
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 failure "pr=70 head=$PCOMMIT"
  cyc
  [ "$(sj .plans.status)" = ci_failed ]
  green 70 "$PCOMMIT" arb/ep-plans-g1
  f="$T/gh/GET_repos_o_r_pulls_70.json"; jq '.mergeable_state = "behind"' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(j .reason)" = plans_needs_sync ]; [ "$(sj .plans.status)" = open ]
}

@test "owner merges: a failed check still stops the plans PR" {
  MERGES=owner
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 failure "pr=70 head=$PCOMMIT"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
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
  grep -qx "PUT repos/o/r/pulls/70/merge sha=$PCOMMIT merge_method=merge commit_title=Merge pull request #70 from arb/ep-plans-g1 commit_message=" "$T/gh.log"
  [ "$(sj '.plans | [.status, .merge_commit, .owner_merge] | map(tostring) | join(" ")')" = "merged $PMERGE false" ]
  [ "$(sj '.plans.checks | [.test, ."font-portability", .redaction] | map(tostring) | join(",")')" = "901,902,903" ]
}

@test "a plans PR moved off the approved commit: stuck plans_pr_changed, never merged" {
  pr 70 5555555555555555555555555555555555555555 arb/ep-plans-g1 open
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" '[{"number": 70, "head": {"ref": "arb/ep-plans-g1"}}]'
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a failed or unbound check stops the plans PR: stuck plans_ci_failed" {
  plans_pr
  for v in "failure" "success|pr=70 head=9999999999999999999999999999999999999999"; do
    approval; plans_pr
    green 70 "$PCOMMIT" arb/ep-plans-g1 "${v%%|*}" "$( [ "$v" = failure ] && echo "pr=70 head=$PCOMMIT" || echo "${v#*|}")"
    cyc
    [ "$(j .reason)" = plans_ci_failed ]
    ! grep -q '^PUT' "$T/gh.log" || false
  done
}

@test "a skipped test with no trusted classifier installed is a read error: nothing merged, status unchanged" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '[(.plans.status // "none"), .unreachable] | map(tostring) | join(" ")')" = "none 1" ]
  ! grep -q '^PUT' "$T/gh.log" || false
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

@test "a plans landing is committed at once: a read error later in the cycle never rolls it back" {
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  ghrm GET "repos/o/r/git/trees/a300000000000000000000000000000000000000"
  ghe GET "repos/o/r/git/trees/a300000000000000000000000000000000000000" "gh: Bad Gateway (HTTP 502)"
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.plans | [.status, .merge_commit, .owner_merge] | map(tostring) | join(" ")')" = "merged $PMERGE true" ] || { sj .plans >&3; false; }
}

@test "an owner merge adopted through the merge pass is committed at once: a later slice's read error never rolls it back" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  jq '.slices.S02 += (.slices.S01 | {status, attempt, head, pr: 82, authorised_at, outcome, blocker, owner_merge, child: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
        launch: (.launch | .slug = "ep-s02-a1" | .token = "arb:00000000-0000-4000-8000-0000000000ab"
                | if has("inputs") then .inputs.slug = .slug | .inputs.arb_launch = .token else . end)} | with_entries(select(.value != null)))' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  jq '.number = 82 | .head.ref = "arb/ep-s02-a1" | .merge_commit_sha = null' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/gh/GET_repos_o_r_pulls_82.json"
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .merge_commit, .owner_merge] | map(tostring) | join(" ")')" = "merged $SMERGE true" ] || { sj .slices.S01 >&3; false; }
}

# --- round 9 (Astra round 8) ------------------------------------------------------------

# maint_after_put <pr>: GitHub's merge answer arrives, then the maintenance
# flag appears while the cycle verifies the landing.
maint_after_put() {
  printf 'mkdir -p "%s/.arbitron"; : > "%s/.arbitron/maintenance"\n' "$HOME" "$HOME" >> "$T/gh/PUT_repos_o_r_pulls_$1_merge.after"
}

@test "the dispatcher's own verified merge is committed even when maintenance appears during the verification (slice and plans)" {
  approved
  # An archived intent of an earlier attempt is committed once, never again.
  jq '.merge_history = [{generation: 1, target: "S01", id: "m-00000000-0000-4000-8000-0000000000e1", outcome: "not_merged"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  merge_ok 81 "$SMERGE"; maint_after_put 81
  cyc
  [ -e "$HOME/.arbitron/maintenance" ]
  [ "$(sj '.slices.S01 | [.status, .merge_commit, (.merging | tostring)] | join(" ")')" = "merged $SMERGE null" ] || { sj .slices.S01 >&3; false; }
  [ "$(sj '[.merge_history[] | select(.target == "S01")] | length')" = 1 ] || { sj .merge_history >&3; false; }
  rm -f "$HOME/.arbitron/maintenance"
  rm -rf "$ER/state.json"; approval
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"; maint_after_put 70
  cyc
  [ -e "$HOME/.arbitron/maintenance" ]
  [ "$(sj '.plans | [.status, .merge_commit, (.merging | tostring)] | join(" ")')" = "merged $PMERGE null" ] || { sj .plans >&3; false; }
}

@test "L1: a row written in the cycle's own clock second is never a stranded candidate (a same-second pause and resume)" {
  stranded_setup
  echo '{"walkers": []}' > "$T/srv/_system_hold.json"
  jq --arg i "$C" '{id: $i, workflowName: "ARB-slice", state: "running", updatedAt: "2099-01-01T00:00:00Z"}' -n > "$T/srv/_instances_$C.json"
  cyc
  [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ] || { echo "$output" >&3; false; }
}

@test "a retry moves the outgoing attempt's open PRs into its leftover and clears them on the new attempt" {
  plans_merged
  jq '.slices.S01 |= (.status = "blocked" | .blocker = "child_failed" | .attempt = 1 | .observed_pr = null | .open_prs = [85]
      | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "r1") | .result] | join(",")')" = applied ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '[.leftovers[] | select(.reason == "retried") | .open_prs] | tojson')" = '[[85]]' ] || { sj .leftovers >&3; false; }
  [ "$(sj '.slices.S01 | has("open_prs")')" = false ]
}

@test "a terminal slice child whose output names its first PR still has its branch looked up: a replacement PR is reported open" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .pr = null | .observed_pr = null
      | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice failed
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "failed", "finalize": {"pr_number": 83}}'
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[{"number": 83, "state": "closed", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}, {"number": 85, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '.slices.S01 | [.status, .observed_pr, .open_prs] | map(tojson) | join(" ")')" = '"failed" 83 [85]' ] || { echo "$output $stderr" >&3; sj .slices.S01 >&3; false; }
}

@test "a branch listing with a row it cannot classify (no head) is unreadable: nothing attributed, discovery stays open" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .pr = null | .observed_pr = null
      | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice failed
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "failed"}'
  for ans in '[{"number": 85, "state": "open"}]' \
             '[{"number": 83, "state": "closed", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}, {"number": 85, "state": "open", "head": null}]'; do
    jq --arg c "$C" '.discovery = [{branch: "arb/ep-s01-a1", child: $c, slice: "S01", generation: 1, since: "2020-01-01T00:00:00Z"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" "$ans"
    cyc
    [ "$(sj '[.slices.S01.observed_pr, (.discovery | length)] | map(tostring) | join(" ")')" = "null 1" ] || { echo "[$ans] $output" >&3; sj . >&3; false; }
  done
  # A deleted fork's row (repo null) is classifiable, and never this repository's.
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[{"number": 7, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": null}}, {"number": 83, "state": "closed", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '[.slices.S01.observed_pr, (.discovery | length)] | map(tostring) | join(" ")')" = "83 0" ] || { sj . >&3; false; }
}

@test "an isolated landing commit carries only its own history: another target's tentative resolution stays with its intent and request" {
  unresolved_slice
  M2=9999999999999999999999999999999999999998
  # S02: the same unresolved shape at PR 82, with its own intent id.
  jq '.slices.S02 = (.slices.S01 | .launch.slug = "ep-s02-a1" | .launch.token = "arb:00000000-0000-4000-8000-0000000000bb"
        | (if .launch | has("inputs") then .launch.inputs.slug = "ep-s02-a1" | .launch.inputs.arb_launch = .launch.token else . end)
        | .child = "cccccccc-2222-4ccc-8ccc-cccccccccccc" | .pr = 82
        | .merging.id = "m-00000000-0000-4000-8000-000000000002" | .merging.pr = 82)
      | .slices.S02.attempt_prefix = "ep-s02-a"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst cccccccc-2222-4ccc-8ccc-cccccccccccc ARB-slice completed
  pr 82 "$HEADF" arb/ep-s02-a1 closed
  anc "$M2"
  # PR 82 shows merged from its second read on (the sent-intent pass sees it
  # closed; the resolve request's check sees it merged), and the maintenance
  # flag appears then, so the batch's own save never runs.
  jq --arg m "$M2" '.state = "closed" | .merged_at = "2026-12-04T11:00:00Z" | .merge_commit_sha = $m' "$T/gh/GET_repos_o_r_pulls_82.json" > "$T/merged82"
  cat > "$T/gh/GET_repos_o_r_pulls_82.after" <<S
#!/bin/sh
cp "$T/merged82" "$T/gh/GET_repos_o_r_pulls_82.json"; mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"
S
  chmod +x "$T/gh/GET_repos_o_r_pulls_82.after"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm1.json"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S02\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000002\", \"pr\": 82, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm2.json"
  cyc
  [ "$(sj '.slices.S02 | [.status, .merge_commit] | join(" ")')" = "merged $M2" ] || { echo "$output $stderr" >&3; sj .slices.S02 >&3; false; }
  # S01's resolution was not committed: its intent, its request and its
  # history entry move together, at a later cycle.
  [ "$(sj '[.slices.S01.merging.sent, ([.merge_history[]? | select(.target == "S01")] | length), ([.consumed[] | select(.id == "rm1")] | length)] | map(tostring) | join(" ")')" = "true 0 0" ] || { sj . >&3; false; }
}

@test "a landing that depends on a late child's attachment commits the fence's closure with it: a later read error never leaves the fence open" {
  MERGES=owner
  approved
  TOKA="arb:00000000-0000-4000-8000-0000000000aa"
  jq --arg sp "$SELF" --arg t "$TOKA" '.slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .child = null | .launch.spawner = $sp)
      | .fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
          reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "$(jq -nc --arg r "$R" --arg t "$TOKA" '{slug: "ep-s01-a1", arb_launch: $t, outcome: "approved", review: {childInstanceId: $r}}')"
  # The owner already merged the slice's PR.
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  # A read later in the cycle fails: everything else is rolled back.
  ghrm GET "repos/o/r/git/trees/a300000000000000000000000000000000000000"
  ghe GET "repos/o/r/git/trees/a300000000000000000000000000000000000000" "gh: Bad Gateway (HTTP 502)"
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "merged $C" ] || { echo "$output $stderr" >&3; sj .slices.S01 >&3; false; }
  [ "$(sj '.fences[0] | [.open, .child, .closed_by] | map(tostring) | join(" ")')" = "false $C late_child" ] || { sj .fences >&3; false; }
  # The next cycle never reports the adopted child as leftover work.
  rm -f "$T/gh/GET_repos_o_r_git_trees_a300000000000000000000000000000000000000.err"
  cyc
  [ "$(sj '[.leftovers[]? | select(.child == "'"$C"'")] | length')" = 0 ] || { sj .leftovers >&3; false; }
}

# --- starts ---------------------------------------------------------------------------

@test "a ready slice starts: two reservations, a launch intent, and the start inputs" {
  plans_merged
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.slice)" = S01 ]
  [ "$(j '.start.inputs | [.slug, .arb_launch, .expect_fresh, .expect_ancestors, .plan_path] | join(" ")')" = \
    "ep-s01-a1 arb:00000000-0000-4000-8000-000000000001 true $PMERGE docs/slices/ep/S01.md" ]
  # The start check takes the plan's hash and its path together.
  [ "$(j '.start.inputs | [.expect_plan_path, (.expect_plan_sha256 | length)] | map(tostring) | join(" ")')" = "docs/slices/ep/S01.md 64" ]
  [ "$(j .start.inputs.expect_plan_sha256)" = "$H1" ]
  [ "$(j .start.inputs.pr_title)" = "ep: Runner registry" ]
  [ "$(sj '.slices.S01 | [.status, .attempt, .launch.slug, .launch.spawner, .launch.reserved] | map(tostring) | join(" ")')" = "launching 1 ep-s01-a1 $SELF true" ]
  [ "$(jq -r '[.reservations[].token] | join(",")' "$TR/arb-admission.json")" = "arb:00000000-0000-4000-8000-000000000001,arb:00000000-0000-4000-8000-000000000001/review" ]
  [ "$(jq -r '.reservations[0].parent' "$TR/arb-admission.json")" = "$SELF" ]
}

# self_kids <n>: the epic instance has n ARB-slice children.
self_kids() {
  jq -nc --arg p "$SELF" --argjson n "$1" '[range($n) | {id: ("c\(.)"), workflowName: "ARB-slice", parentInstanceId: $p}]' \
    > "$T/srv/_instances_parent_${SELF}_limit_500_offset_0_includeDismissed_true.json"
}

@test "an epic instance with 400 children starts nothing: stuck spawner_full, nothing reserved (0011)" {
  plans_merged; self_kids 400
  cyc
  [ "$(j .action)" = stuck ]
  [ "$(j .reason)" = spawner_full ]
  [ "$(sj '.slices.S01.status')" = pending ]
  [ ! -e "$TR/arb-admission.json" ] || [ "$(jq '.reservations | length' "$TR/arb-admission.json")" = 0 ]
}

@test "an epic instance with 399 children still starts" {
  plans_merged; self_kids 399
  cyc
  [ "$(j .action)" = start ]
}

@test "the epic instance's children unreadable at a start: a read error, nothing started" {
  plans_merged
  printf '%s\n' "_instances_parent_${SELF}_limit_500_offset_0_includeDismissed_true" >> "$T/srv/FAIL"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01.status')" = pending ]
}

@test "an existing next-attempt branch blocks the slice branch_exists before W1; a retry moves to the next attempt" {
  plans_merged
  ghj GET "repos/o/r/git/ref/heads/arb/ep-s01-a1" '{"object": {"type": "commit", "sha": "x"}}'
  cyc
  [ "$(j .action)" != start ]
  [ "$(sj '.slices.S01 | [.status, .blocker, .attempt, (.launch // "none")] | map(tostring) | join(" ")')" = "blocked branch_exists 1 none" ]
  [ "$(sj '.attempts["ep-s01-a"]')" = 1 ]
  # Admission is untouched.
  [ ! -s "$TR/arb-admission.json" ] || [ "$(jq '.reservations | length' "$TR/arb-admission.json")" = 0 ]
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(j .start.inputs.slug)" = ep-s01-a2 ]
  [ "$(sj '.attempts["ep-s01-a"]')" = 2 ]
}

@test "a plan whose bytes changed on the epic branch is blocked, never started" {
  plans_merged
  printf 'other\n' > "$T/p1"; plan_tree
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

@test "a capacity refusal restores the prefix's high-water mark to what it was, not to zero" {
  plans_merged
  jq '.attempts = {"ep-s01-a": 3}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  MAXF=3
  for t in a b; do sh "$LIB/arb-admission.sh" --reserve --workflow ARB-fix --token "h-$t" --limit 6 >/dev/null; done
  cyc
  [ "$(j .reason)" = capacity ]
  [ "$(sj '[.slices.S01.status, .slices.S01.attempt, .attempts["ep-s01-a"]] | map(tostring) | join(" ")')" = "pending 0 3" ]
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
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
}

# contract_s02 <status>: S02 is a contract slice in the approval.
contract_s02() {
  jq '.slices |= map(if .id == "S02" then .contract = true | .depends_on = [] else . end)' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  jq --arg t "$1" '.slices.S02.status = $t' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
}

@test "an unmerged contract slice, in any status, blocks every start" {
  for t in contract halted blocked; do
    approval; plans_merged; contract_s02 "$t"
    cyc
    [ "$(j .action)" = stuck ]; [ "$(j .reason)" = contract_pending ]
    [ "$(sj .slices.S01.status)" = pending ]
  done
}

@test "a retried contract slice goes back to contract, never to ordinary work" {
  plans_merged; contract_s02 blocked
  jq '.slices.S02.attempt = 0' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S02", "expect": {"attempt": 0, "status": "blocked"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj .slices.S02.status)" = contract ]
  [ "$(j .reason)" = contract_pending ]
}

# --- launching and running ---------------------------------------------------------

# launching: S01 launched (reserved: start was returned) just now by this
# instance; its child may still appear.
TOK1="arb:00000000-0000-4000-8000-000000000001"
launching() {
  jq --arg sp "$SELF" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '.slices.S01 |= (.status = "launching" | .attempt = 1
     | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-000000000001", spawner: $sp, at: $at, reserved: true})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
}
C=cccccccc-cccc-4ccc-8ccc-cccccccccccc
R=dddddddd-dddd-4ddd-8ddd-dddddddddddd
kids() { local p="$1"; shift; jq -nc --arg p "$p" '$ARGS.positional | map(split(":") | {id: .[0], workflowName: .[1], parentInstanceId: $p})' --args "$@" \
           > "$T/srv/_instances_parent_${p}_limit_500_offset_0_includeDismissed_true.json"; }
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
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
  inst "$C" ARB-slice running
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "running $C" ]
}

@test "a child that finished while the epic was down is adopted with its outcome" {
  plans_merged; launching
  kids "$SELF" "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "pass_cap"}'
  inst "$C" ARB-slice completed
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "failed pass_cap" ]
}

@test "running children map to their outcomes" {
  plans_merged
  for row in "completed:halted:halted" "cancelled:running:failed" "failed:running:failed" "failed::failed" "paused:running:running" \
             "paused:halted:running" "waiting:plan_halted:running" "cancelled:halted:failed/cancelled" \
             "cancelled:running:failed/cancelled" "failed:approved:failed/engine_failed" "completed:pass_cap:failed/pass_cap" \
             "failed:halted:halted" "failed:start_mismatch:failed/start_mismatch"; do
    jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
      "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    IFS=: read -r st oc want <<< "$row"
    inst "$C" ARB-slice "$st"
    vars "$C" "$(jq -nc --arg o "$oc" '{slug: "ep-s01-a1"} + (if $o == "" then {} else {outcome: $o} end)')"
    cyc
    [ "$(sj .slices.S01.status)" = "${want%%/*}" ]
    case "$want" in */*) [ "$(sj .slices.S01.blocker)" = "${want#*/}" ] ;; esac
  done
}

# --- approved slices and the merge rule ------------------------------------------

HEADF=6666666666666666666666666666666666666666
SMERGE=7777777777777777777777777777777777777777
approved() {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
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
  grep -qx "PUT repos/o/r/pulls/81/merge sha=$HEADF merge_method=merge commit_title=Merge pull request #81 from arb/ep-s01-a1 commit_message=" "$T/gh.log"
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
}

@test "owner merges: an eligible slice stays approved with blocker owner_merge, never merged by the dispatcher" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  merge_ok 81 "$SMERGE"
  cyc
  [ "$(j .action)" = wait ]
  [ "$(sj '.slices.S01 | [.status, .blocker, (.merging // "none")] | map(tostring) | join(" ")')" = "approved owner_merge none" ]
  [ "$(j '.slices.S01.blocker')" = owner_merge ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a slice whose PR text changed after the redaction check is blocked pr_changed" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  f="$T/gh/GET_repos_o_r_pulls_81.json"; jq '.title = "edited"' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked pr_changed" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a behind slice PR is needs_sync behind, never owner_merge" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  f="$T/gh/GET_repos_o_r_pulls_81.json"; jq '.mergeable_state = "behind"' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "needs_sync behind" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a conflicted PR is never handed to the owner: slice needs_sync conflict, plans stuck" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  f="$T/gh/GET_repos_o_r_pulls_81.json"; jq '.mergeable_state = "dirty" | .mergeable = false' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "needs_sync conflict" ]
  approval; plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  f="$T/gh/GET_repos_o_r_pulls_70.json"; jq '.mergeable_state = "dirty" | .mergeable = false' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(j .reason)" = plans_conflict ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a held slice whose checks go pending again loses its owner_merge blocker" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  f="$T/gh/GET_repos_o_r_commits_${HEADF}_check-runs_per_page_100_filter_latest.json"
  jq '.check_runs[0] |= (.status = "in_progress" | .conclusion = null)' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none")] | join(" ")')" = "approved none" ]
  [ "$(j '.slices.S01.blocker')" = null ]
}

@test "owner then auto: the owner_merge blocker clears before the dispatcher's own send, even when its answer is lost" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  MERGES=auto
  ghe PUT "repos/o/r/pulls/81/merge" "gh: connection reset"
  cyc
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none"), .merging.sent] | map(tostring) | join(" ")')" = "approved none true" ]
}

@test "owner then auto: every owner_merge blocker clears when the dispatcher sends any merge" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  # A second slice held in an earlier owner cycle.
  sset() { jq "$1" "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"; }
  sset '.slices.S02.blocker = "owner_merge"'
  MERGES=auto
  merge_ok 81 "$SMERGE"
  cyc
  [ "$(j .reason)" = slice_merging ]
  [ "$(sj '[.slices.S01.status, (.slices.S02.blocker // "none")] | join(" ")')" = "merged none" ]
  [ "$(j '.slices.S02.blocker')" = null ]
}

@test "owner merges: a read error drops every owner_merge hint, from the result and the saved state" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  # The head moved, and the read that would show it fails.
  pr 81 5555555555555555555555555555555555555555 arb/ep-s01-a1 open
  ghrm GET "repos/o/r/pulls/81"; ghe GET "repos/o/r/pulls/81" "gh: Bad Gateway (HTTP 502)"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(j '.slices.S01.blocker')" = null ]
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none"), .unreachable] | map(tostring) | join(" ")')" = "approved none null" ]
  [ "$(sj .unreachable)" = 1 ]
}

# maint_on_read <path fragment>: the gh stub raises the maintenance flag when
# a call's path contains the fragment (a flag set part way through a cycle).
maint_on_read() {
  mv "$T/stubs/gh" "$T/stubs/gh.real"
  cat > "$T/stubs/gh" <<S
#!/bin/sh
case "\$*" in *"$1"*) mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance" ;; esac
exec "$T/stubs/gh.real" "\$@"
S
  chmod +x "$T/stubs/gh"
}

@test "owner merges: maintenance raised mid-cycle with nothing to save: no readiness shown, state unchanged" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  cp "$ER/state.json" "$T/before"
  maint_on_read repos/o/r/pulls/81
  cyc
  [ "$(j .reason)" = maintenance ]
  [ "$(j '.slices.S01.blocker')" = null ]
  cmp "$T/before" "$ER/state.json"
  rm -f "$HOME/.arbitron/maintenance"; mv "$T/stubs/gh.real" "$T/stubs/gh"
  approval; plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  cyc
  [ "$(j .reason)" = plans_owner_merge ]
  cp "$ER/state.json" "$T/before"
  maint_on_read repos/o/r/pulls/70
  cyc
  [ "$(j .reason)" = maintenance ]
  cmp "$T/before" "$ER/state.json"
}

@test "owner merges: a draft PR is never handed to the owner: slice waits without a hint, plans wait plans_draft" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  f="$T/gh/GET_repos_o_r_pulls_81.json"; jq '.draft = true' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none")] | join(" ")')" = "approved none" ]
  jq '.draft = false' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  approval; plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  f="$T/gh/GET_repos_o_r_pulls_70.json"; jq '.draft = true' "$f" > "$T/x" && mv "$T/x" "$f"
  cyc
  [ "$(j .reason)" = plans_draft ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "owner merges: a maintenance result never shows an owner_merge hint, and writes nothing" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  cp "$ER/state.json" "$T/before"
  # The head moved; maintenance starts before the cycle can save that.
  pr 81 5555555555555555555555555555555555555555 arb/ep-s01-a1 open
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/sync" <<S
#!/bin/sh
: > "$HOME/.arbitron/maintenance"
exec $SYNC "\$@"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$(j .reason)" = maintenance ]
  [ "$(j '.slices.S01.blocker')" = null ]
  cmp "$T/before" "$ER/state.json"
}

@test "owner merges: a slice still waiting for checks has no owner_merge blocker" {
  MERGES=owner
  approved
  cyc
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none")] | join(" ")')" = "approved none" ]
}

@test "owner merges: the owner's merge of the authorised head is adopted, and the blocker clears" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none"), .owner_merge] | map(tostring) | join(" ")')" = "merged none true" ]
}

@test "the PR at the slice's first publication, not the final review head: blocked pr_changed" {
  approved
  pr 81 5555555555555555555555555555555555555555 arb/ep-s01-a1 open
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked pr_changed" ]
  ! grep -q '^PUT' "$T/gh.log" || false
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
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: true}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  # A sent merge whose answer was lost: who merged cannot be told (null).
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a verified landing is committed at once: a later read error in the same cycle rolls back everything else, never the landing" {
  approved
  cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: true}
    | .slices.S02 += (.slices.S01 | {status, attempt, head, authorised_at, outcome, pr: 82, child: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
        launch: (.launch | .slug = "ep-s02-a1" | .token = "arb:00000000-0000-4000-8000-0000000000ab"
                | if has("inputs") then .inputs.slug = .slug | .inputs.arb_launch = .token else . end),
        merging: (.merging | .pr = 82 | .id = "m-00000000-0000-4000-8000-0000000000f1")} | with_entries(select(.value != null)))' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  # S02's PR shows merged with no merge commit: inconclusive, a read error.
  jq '.number = 82 | .head.ref = "arb/ep-s02-a1" | .merge_commit_sha = null' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/gh/GET_repos_o_r_pulls_82.json"
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .merge_commit, (.merging | tostring)] | join(" ")')" = "merged $SMERGE null" ] || { sj .slices.S01 >&3; false; }
  [ "$(sj '.slices.S02 | [.status, .merging.sent] | map(tostring) | join(" ")')" = "approved true" ]
  [ "$(sj .unreachable)" = 1 ]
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
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r1.json"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 7, "status": "failed"}}' > "$ER/requests/r2.json"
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
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  kids "$SELF"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.slug)" = ep-s01-a1 ]
  [ "$(j .start.inputs.pr_title)" = "ep: Runner registry" ]
  [ "$(jq -r '.reservations | length' "$TR/arb-admission.json")" = 2 ]
}

@test "an unreserved launch saved before expect_plan_path existed resumes with it filled in and saved" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  # As an earlier dispatcher saved it.
  jq 'del(.slices.S01.launch.inputs.expect_plan_path)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.expect_plan_path)" = docs/slices/ep/S01.md ]
  [ "$(sj .slices.S01.launch.inputs.expect_plan_path)" = docs/slices/ep/S01.md ]
}

@test "an unreserved launch of another spawner is blocked as orphaned, never resumed" {
  plans_merged; launching
  jq '.slices.S01.launch |= (.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee" | .reserved = false)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_orphaned" ]
  [ "$(j '.start // "none"')" = none ]
}

@test "maintenance after the reservation is durable: no start now, and no automatic relaunch later" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  # The flag appears once launch.reserved is durable.
  cat > "$T/stubs/sync" <<S
#!/bin/sh
case "\$1" in "$ER") grep -qE '"reserved": *true' "$ER/state.json" && : > "$HOME/.arbitron/maintenance" ;; esac
exec $SYNC "\$@"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$(j .reason)" = maintenance ]
  [ "$(j '.start // "none"')" = none ]
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching true" ]
  rm "$T/stubs/sync" "$HOME/.arbitron/maintenance"
  kids "$SELF"
  cyc
  [ "$(j .action)" = wait ]
  [ "$(j '.start // "none"')" = none ]
  [ "$(sj '.slices.S01 | [.status, .blocker, .attempt] | map(tostring) | join(" ")')" = "launching in_flight 1" ]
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
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a plans PR whose diff leaves the epic's slice directory is never merged" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"files": [{"filename": "docs/slices/ep/S01.md"}, {"filename": "cmd/x.go"}]}'
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a dependent slice waits while its dependency is unmerged" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice running
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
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

@test "an adopt request is invalid: adoption of an engine-retried child is not supported" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "failed" | .attempt = 1 | .child = $c)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"adopt\", \"generation\": 1, \"slice\": \"S01\", \"child\": \"$C\", \"expect\": {\"attempt\": 1, \"status\": \"failed\"}}" > "$ER/requests/ad1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "ad1") | .result] | join(",")')" = invalid ]
  [ "$(sj .slices.S01.status)" = failed ]
}

@test "a later generation closes the earlier generation's open plans PR" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 71, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "fork/r"}}, base: {ref: $b}},
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}},
    {number: 72, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/70" '{}'
  ghj PATCH "repos/o/r/pulls/72" '{}'
  pr 70 "$PCOMMIT" arb/ep-plans-g1 open; pr 72 "$PCOMMIT" arb/ep-plans-g1 open
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g2&state=all&per_page=100" '[]'
  cyc
  [ "$(j .reason)" = superseded_plans_closed ]
  [ "$(grep -c '^PATCH' "$T/gh.log")" = 1 ]
  grep -qx "PATCH repos/o/r/pulls/70 state=closed" "$T/gh.log"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" '[]'
  cyc
  [ "$(j .reason)" = plans_pr_missing ]
}

# --- round 2: the merge rule's bindings ------------------------------------------

@test "a failure outranks a pending check: ci_failed at once, never a 90-minute wait" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 failure
  jq '.check_runs |= map(select(.name != "redaction"))' "$T/gh/GET_$(printf '%s' "repos/o/r/commits/$PCOMMIT/check-runs?per_page=100&filter=latest" | tr '/?&=:' '_____').json" > "$T/x"
  ghj GET "repos/o/r/commits/$PCOMMIT/check-runs?per_page=100&filter=latest" "$(cat "$T/x")"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
}

@test "a layout run for another PR on the same head is not accepted" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj GET "repos/o/r/actions/runs?check_suite_id=51&per_page=10" "$(jq -nc --arg h "$PCOMMIT" '
    {workflow_runs: [{id: 7001, path: ".github/workflows/layout.yml", event: "pull_request", head_sha: $h, head_branch: "arb/ep-plans-g1",
                      run_attempt: 1, pull_requests: [{number: 99, base: {ref: "main"}}]}]}')"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a full page of annotations is never read as complete" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj GET "repos/o/r/check-runs/903/annotations?per_page=100" "$(jq -nc --arg m "pr=70 head=$PCOMMIT" '
    [{title: "arb-redaction", annotation_level: "notice", message: $m}] + [range(99) | {title: "x", annotation_level: "notice", message: "y"}]')"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
}

@test "a plans PR renaming a file into the slice directory is never merged" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"files": [{"filename": "docs/slices/ep/S01.md", "previous_filename": "cmd/x.go", "status": "renamed"}]}'
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a slice PR retargeted to another base is never merged" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  jq '.base.ref = "main"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/x"; ghj GET repos/o/r/pulls/81 "$(cat "$T/x")"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked pr_changed" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a definite merge refusal of an unchanged PR: the intent goes, the refusal counts as a read error" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghe PUT "repos/o/r/pulls/81/merge" "gh: Pull Request is not mergeable (HTTP 405)"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01 | [.status, (.merging // "none"), .unreachable // 0] | map(tostring) | join(" ")')" = "approved none 0" ]
  [ "$(sj .unreachable)" = 1 ]
}

@test "a lost merge response leaves the intent for the next cycle, which records no owner merge" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghe PUT "repos/o/r/pulls/81/merge" "gh: connection reset"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01.merging | [.head, .sent] | map(tostring) | join(" ")')" = "$HEADF true" ]
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
}

@test "a merge on another base, even one later reachable from the epic branch, is foreign_merge" {
  approved
  cyc
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  jq '.base.ref = "main"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/x"; ghj GET repos/o/r/pulls/81 "$(cat "$T/x")"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked foreign_merge" ]
}

@test "a merge newer than the cycle's first tip read is checked against a fresh tip" {
  approved
  cyc
  NEWTIP=8888888888888888888888888888888888888888
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"
  anc "$SMERGE" behind
  ghj GET "repos/o/r/compare/$SMERGE...$NEWTIP" '{"status": "ahead"}'
  ghj GET "repos/o/r/compare/$PMERGE...$NEWTIP" '{"status": "ahead"}'
  ghj GET "repos/o/r/git/commits/$NEWTIP" '{"tree": {"sha": "a000000000000000000000000000000000000000"}}'
  # The second read of the tip sees the merge.
  cat > "$T/ghhook" <<S
#!/bin/sh
k="repos_o_r_git_ref_heads_epic_x"
[ "\$2" = "\$k" ] || exit 0
if [ -e "$T/tipread" ]; then printf '{"object":{"type":"commit","sha":"$NEWTIP"}}' > "$T/gh/GET_\$k.json"; fi
: > "$T/tipread"
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
}

@test "a plan that became a symlink at the tip is never started, whatever its target holds" {
  plans_merged
  plan_tree 120000
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked plan_changed" ]
  [ "$(j '.start // "none"')" = none ]
}

@test "the review PR number binds the receipt: another PR at the same head is no receipt" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  vars "$R" "$(jq -nc --arg h "$HEADF" '{outcome: "approved", init: {run_id: "run-review-0001"},
      finalize: {head_sha: $h, pr_number: 82}, gates: {head_sha: $h}, "plan-keep": {head_sha: $h}}')"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked no_receipt" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

# judge <doer> <judge> [sha]: a required judge's ruling for HEADF.
judge() {
  local ev="$TR/evidence/run-review-0001/$HEADF"
  jq '.judge_required = true' "$ev/summary.json" > "$T/x" && mv "$T/x" "$ev/summary.json"
  mkdir -p "$ev/tamper"; echo '{"findings": []}' > "$ev/tamper/findings.json"
  jq -nc --arg h "${3:-$HEADF}" --arg d "$1" --arg j "$2" --arg fs "$(sha256sum < "$ev/tamper/findings.json" | cut -d' ' -f1)" \
    '{sha: $h, verdict: "pass", findings_sha256: $fs, doer_family: $d, judge_family: $j, rulings: []}' > "$ev/judge.json"
}

@test "a required judge: another family's pass is a receipt; the doer's family, another head or none is not" {
  for v in "deepseek gpt ok" "deepseek DeepSeek no" "deepseek gpt other" "none none no"; do
    set -- $v
    approval; approved
    if [ "$1" != none ]; then
      if [ "$3" = other ]; then judge "$1" "$2" 5555555555555555555555555555555555555555; else judge "$1" "$2"; fi
    else
      jq '.judge_required = true' "$TR/evidence/run-review-0001/$HEADF/summary.json" > "$T/x" && mv "$T/x" "$TR/evidence/run-review-0001/$HEADF/summary.json"
      rm -f "$TR/evidence/run-review-0001/$HEADF/judge.json"
    fi
    cyc
    if [ "$3" = ok ]; then [ "$(sj '.slices.S01 | [.status, .head] | join(" ")')" = "approved $HEADF" ]
    else [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked no_receipt" ]; fi
  done
}

@test "another holder of the state lock: stuck epic_busy, nothing written" {
  flock "$ER/state.lock" sleep 5 &
  sleep 0.5
  cp "$ER/state.json" "$T/before"
  export ARB_STATE_LOCK_WAIT=0; cyc
  [ "$(j .reason)" = epic_busy ]
  cmp "$ER/state.json" "$T/before"
  wait
}

@test "late read errors change nothing but the count: no request consumed, no slice moved, then stuck at six" {
  plans_merged
  jq '.slices.S01 |= (.status = "failed" | .attempt = 1)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r1.json"
  ghrm GET "repos/o/r/git/commits/$TIP"; ghe GET "repos/o/r/git/commits/$TIP" "gh: Bad Gateway (HTTP 502)"
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = unreachable ]; [ "$(sj .unreachable)" = "$i" ]; done
  cyc
  [ "$(j .action)" = stuck ]; [ "$(j .reason)" = unreachable ]
  [ "$(sj '.consumed | length')" = 0 ]
  [ "$(sj '.slices.S01 | [.status, .attempt] | map(tostring) | join(" ")')" = "failed 1" ]
}

@test "a PR retargeted after the cycle's earlier reads is caught by the read just before the merge" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  # The third read of the PR this cycle (the one just before the merge) sees another base.
  cat > "$T/ghhook" <<S
#!/bin/sh
[ "\$2" = repos_o_r_pulls_81 ] || exit 0
echo x >> "$T/prreads"
[ "\$(wc -l < "$T/prreads")" -eq 3 ] || exit 0
jq '.base.ref = "main"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/y" && mv "$T/y" "$T/gh/GET_repos_o_r_pulls_81.json"
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked pr_changed" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

# --- round 3 ----------------------------------------------------------------------

@test "a merge GitHub reports done but shows on another base is foreign_merge, never merged" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  # The PUT is answered merged, but the PR was retargeted just before it.
  printf '#!/bin/sh\nf=%s\njq '"'"'.state = "closed" | .merged_at = "x" | .merge_commit_sha = "%s" | .base.ref = "main"'"'"' "$f" > "$f.n" && mv "$f.n" "$f"\n' \
    "$T/gh/GET_repos_o_r_pulls_81.json" "$SMERGE" > "$T/gh/PUT_repos_o_r_pulls_81_merge.after"
  # The maintenance flag appearing after GitHub's answer never loses the
  # settlement of what was sent.
  maint_after_put 81
  cyc
  [ -e "$HOME/.arbitron/maintenance" ]
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked foreign_merge" ]
}

@test "PR text edited after the redaction check judged it: pr_changed, never merged" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  jq '.body = "edited after the check"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/x"; ghj GET repos/o/r/pulls/81 "$(cat "$T/x")"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked pr_changed" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a redaction notice with no text hash is not accepted" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 success "pr=70 head=$PCOMMIT"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
}

@test "a plans diff whose merge base is not the approval's base is never merged" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1; merge_ok 70 "$PMERGE"
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"merge_base_commit": {"sha": "5555555555555555555555555555555555555555"}, "files": [{"filename": "docs/slices/ep/S01.md"}]}'
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "an intent stopped before its merge was sent: a later hand merge is the owner's" {
  approved
  cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: false}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged true" ]
}

@test "a confirmed merge records the dispatcher's own merge and its sent intent first" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1; merge_ok 81 "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge, (.merging // "none")] | map(tostring) | join(" ")')" = "merged false none" ]
}

@test "a resumed launch whose plan changed meanwhile is blocked, never started" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  kids "$SELF"
  printf 'changed while paused\n' > "$T/p1"; plan_tree
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked plan_changed" ]
  [ "$(j '.start // "none"')" = none ]
}

@test "a resumed launch whose attempt branch appeared meanwhile is blocked, never started" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  kids "$SELF"
  ghj GET "repos/o/r/git/ref/heads/arb/ep-s01-a1" '{"object": {"type": "commit", "sha": "x"}}'
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked branch_exists" ]
  [ "$(j '.start // "none"')" = none ]
}

@test "a retry request for a launch whose child has appeared is stale: the child is kept" {
  plans_merged; launching
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "launching"}}' > "$ER/requests/r1.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
  inst "$C" ARB-slice running
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "running $C" ]
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | join(",")')" = "r1=stale" ]
}

@test "a resumed launch whose reservation is already bound to a run is blocked, never started" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  kids "$SELF"
  jq '.reservations |= map(if .token == "arb:00000000-0000-4000-8000-000000000001" then .run = "ffffffff-ffff-4fff-8fff-ffffffffffff" else . end)' \
    "$TR/arb-admission.json" > "$T/x" && cp "$T/x" "$TR/arb-admission.json"
  inst ffffffff-ffff-4fff-8fff-ffffffffffff ARB-slice running
  vars ffffffff-ffff-4fff-8fff-ffffffffffff '{"arb_launch": "arb:00000000-0000-4000-8000-000000000001"}'
  cyc
  [ "$(j '.start // "none"')" = none ]
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_bound" ]
}

@test "maintenance appearing during the final save of a start (count reset) returns wait, not start" {
  plans_merged
  jq '.unreachable = 2' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$HOME/.arbitron"
  # The flag appears once the reset count is durable: the very last save.
  cat > "$T/stubs/sync" <<S
#!/bin/sh
case "\$1" in "$ER") grep -qE '"unreachable": *0' "$ER/state.json" && : > "$HOME/.arbitron/maintenance" ;; esac
exec $SYNC "\$@"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = maintenance ]
  [ "$(j '.start // "none"')" = none ]
}

@test "a failed close of a superseded plans PR is a read error: no merge, no start" {
  plans_merged
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  pr 70 "$PCOMMIT" arb/ep-plans-g1 open
  ghe PATCH "repos/o/r/pulls/70" "gh: connection reset"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj .unreachable)" = 1 ]
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(j '.start // "none"')" = none ]
}

@test "two merges observed in one cycle, each after its own tip move, are both on the branch" {
  approved
  cyc
  # The plans PR is not yet recorded merged; GitHub shows it merged, and S01 too.
  jq '.plans.status = "open"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plans_pr merged "$PMERGE"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"
  T2=9999999999999999999999999999999999999999; T3=8888888888888888888888888888888888888888
  anc "$PMERGE" behind; anc "$SMERGE" behind
  ghj GET "repos/o/r/compare/$PMERGE...$T2" '{"status": "ahead"}'
  ghj GET "repos/o/r/compare/$SMERGE...$T2" '{"status": "behind"}'
  ghj GET "repos/o/r/compare/$SMERGE...$T3" '{"status": "ahead"}'
  ghj GET "repos/o/r/compare/$PMERGE...$T3" '{"status": "ahead"}'
  ghj GET "repos/o/r/git/commits/$T3" '{"tree": {"sha": "a000000000000000000000000000000000000000"}}'
  cat > "$T/ghhook" <<S
#!/bin/sh
k=repos_o_r_git_ref_heads_epic_x
[ "\$2" = "\$k" ] || exit 0
echo x >> "$T/tipreads"; n=\$(wc -l < "$T/tipreads")
case "\$n" in 2) t=$T2 ;; 3) t=$T3 ;; *) exit 0 ;; esac
printf '{"object":{"type":"commit","sha":"%s"}}' "\$t" > "$T/gh/GET_\$k.json"
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(sj .plans.status)" = merged ]
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
}

@test "children past the first page of 500 are found" {
  plans_merged; launching
  jq -nc --arg p "$SELF" '[range(500) | {id: "0000\(. + 10000)-0000-4000-8000-000000000000" | .[0:36], workflowName: "ARB-other", parentInstanceId: $p}]' \
    | jq -c 'to_entries | map(.value.id = ("00000000-0000-4000-8000-" + ("000000000000" + (.key | tostring))[-12:]) | .value)' \
    > "$T/srv/_instances_parent_${SELF}_limit_500_offset_0_includeDismissed_true.json"
  jq -nc --arg p "$SELF" --arg c "$C" '[{id: $c, workflowName: "ARB-slice", parentInstanceId: $p}]' \
    > "$T/srv/_instances_parent_${SELF}_limit_500_offset_500_includeDismissed_true.json"
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
  inst "$C" ARB-slice running
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "running $C" ]
}

@test "a redaction notice whose text hash is not 64 hex is not accepted" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1 success "pr=70 head=$PCOMMIT text=zz"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
}

@test "the plans PR: an unsent intent then a hand merge is the owner's; a sent one is unknown" {
  for v in "false true" "true null"; do
    set -- $v
    approval; plans_pr merged "$PMERGE"; anc "$PMERGE"
    jq --arg h "$PCOMMIT" --argjson s "$1" '.plans = {number: 70, head: $h, status: "open", authorised_at: "2026-12-04T10:00:00Z",
         merging: {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 70, sent: $s}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    cyc
    [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged $2" ]
  done
}

@test "a retry for a launching slice is invalid (retry is only from failed, blocked, ci_failed, needs_sync): the launch resumes" {
  plans_merged; launching
  jq '.slices.S01.launch.reserved = false' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "launching"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.slice)" = S01 ]
  [ "$(sj '[.consumed[] | select(.id == "r1") | .result] | join(",")')" = invalid ]
  [ "$(sj .slices.S01.attempt)" = 1 ]
}

# docs_repo <kind>: a real repository for the docs-only classifier. The epic
# branch holds docs/a.md and cmd/x.go; the PR head changes docs/a.md, plus
# cmd/x.go when <kind> is mixed. PCOMMIT becomes that head, published as
# refs/pull/70/head; the trusted classifier is installed, and git's fetch of
# the repo URL is pointed at it.
docs_repo() {
  local src="$T/src"
  git init -q -b epic/x "$src"
  mkdir -p "$src/docs" "$src/cmd"; echo a > "$src/docs/a.md"; echo x > "$src/cmd/x.go"
  git -C "$src" add -A; git -C "$src" -c user.name=t -c user.email=t@t commit -qm base
  git -C "$src" checkout -qb arb/ep-plans-g1
  echo b >> "$src/docs/a.md"; [ "$1" != mixed ] || echo y >> "$src/cmd/x.go"
  git -C "$src" -c user.name=t -c user.email=t@t commit -qam head
  PCOMMIT="$(git -C "$src" rev-parse HEAD)"
  git -C "$src" update-ref refs/pull/70/head "$PCOMMIT"
  git init -q --bare "$ER/repo"
  mkdir -p "$TR/bin"; cp "$BATS_TEST_DIRNAME/../../scripts/ops/docs-paths.sh" "$TR/bin/docs-paths.sh"; chmod +x "$TR/bin/docs-paths.sh"
  local real; real="$(readlink -f "$T/bin/git")"
  cat > "$T/stubs/git" <<S
#!/bin/bash
args=()
for x in "\$@"; do
  if [ "\$x" = fetch ]; then args+=(-c protocol.file.allow=always fetch)
  elif [ "\$x" = "https://github.com/o/r.git" ]; then args+=("$src")
  else args+=("\$x"); fi
done
exec $real "\${args[@]}"
S
  chmod +x "$T/stubs/git"
  approval; plans_pr
}

@test "a skipped test on a docs-only plans PR counts, by the trusted classifier on the fetched PR" {
  docs_repo only
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped; merge_ok 70 "$PMERGE"
  cyc
  [ "$(j .reason)" = plans_merging ]
  [ "$(sj .plans.status)" = merged ]
}

@test "a skipped test on a mixed plans PR fails it" {
  docs_repo mixed
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped; merge_ok 70 "$PMERGE"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "maintenance appearing before the docs-only fetch: nothing is fetched or merged" {
  docs_repo only
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped; merge_ok 70 "$PMERGE"
  mkdir -p "$HOME/.arbitron"
  cat > "$T/ghhook" <<S
#!/bin/sh
case "\$2" in *check-runs_903_annotations*|*actions_runs_7001_attempts*) : > "$HOME/.arbitron/maintenance" ;; esac
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(j .reason)" = maintenance ]
  ! git -C "$ER/repo" rev-parse -q --verify refs/arb/check/head || false
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "an adopt naming a child other than the slice's recorded one is invalid" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "failed" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  jq -nc '{action: "adopt", slice: "S01", child: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", expect: {attempt: 1, status: "failed"}}' > "$ER/requests/a1.json"
  inst eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee ARB-slice running
  vars eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "failed $C" ]
  [ "$(sj '.consumed[] | select(.id == "a1") | .result')" = invalid ]
}

@test "maintenance appearing while the state is staged: state.json is not replaced, the committed state is printed" {
  plans_pr
  cp "$ER/state.json" "$T/before.json"
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/sync" <<S
#!/bin/sh
: > "$HOME/.arbitron/maintenance"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$(j .reason)" = maintenance ]
  cmp "$T/before.json" "$ER/state.json"
  [ "$(ls -A "$ER" | grep -c '^\.state\.')" = 0 ]
}

@test "a plans merge that changed more than the slice directory on its tip: stuck plans_foreign_merge" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  MERGE_FILES='["docs/slices/ep/S01.md", "cmd/x.go"]' merge_ok 70 "$PMERGE"
  maint_after_put 70
  cyc
  [ -e "$HOME/.arbitron/maintenance" ]
  [ "$(sj '.plans | [.status, .merge_commit] | join(" ")')" = "changed $PMERGE" ]
}

@test "an unreadable tree of the tip is a read error, not a changed plan" {
  plans_merged
  # A tree the tip's own tree names answers 404: still a read error.
  rm "$T/gh/GET_repos_o_r_git_trees_a300000000000000000000000000000000000000.json"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none")] | join(" ")')" = "pending none" ]
}

@test "a plan changed on the tip read for the start, after the cycle's first read, is blocked" {
  plans_merged
  T2=9999999999999999999999999999999999999999
  anc "$PMERGE"
  ghj GET "repos/o/r/compare/$PMERGE...$T2" '{"status": "ahead"}'
  ghj GET "repos/o/r/git/commits/$T2" '{"tree": {"sha": "a000000000000000000000000000000000000000"}}'
  printf 'other\n' > "$T/p1"; plan_tree
  # The first tip read (the cycle's) sees TIP; the start's own read sees T2.
  cat > "$T/ghhook" <<S
#!/bin/sh
k=repos_o_r_git_ref_heads_epic_x
[ "\$2" = "\$k" ] || exit 0
echo x >> "$T/tipreads"
[ "\$(wc -l < "$T/tipreads")" -ge 2 ] && printf '{"object":{"type":"commit","sha":"$T2"}}' > "$T/gh/GET_\$k.json"
exit 0
S
  chmod +x "$T/ghhook"
  cyc
  grep -q "GET repos/o/r/git/commits/$T2" "$T/gh.log"
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked plan_changed" ]
}

@test "a reservation token already spent is a conflict: blocked reservation_conflict, nothing started" {
  plans_merged
  jq -n '{version: 1, reservations: [], spent: [{token: "arb:00000000-0000-4000-8000-000000000001", run: "ffffffff-ffff-4fff-8fff-ffffffffffff", gen: 1}]}' > "$TR/arb-admission.json"
  cyc
  [ "$(j '.start // "none"')" = none ]
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_conflict" ]
}

@test "a read error after a merge intent was sent: the intent stays, only the count rises" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj PUT "repos/o/r/pulls/70/merge" "$(jq -nc --arg s "$PMERGE" '{merged: true, sha: $s}')"
  cat > "$T/gh/PUT_repos_o_r_pulls_70_merge.after" <<S
#!/bin/sh
# Every later read of the PR fails.
rm -f "$T/gh/GET_repos_o_r_pulls_70.json"
echo "gh: Server Error (HTTP 502)" > "$T/gh/GET_repos_o_r_pulls_70.err"
S
  chmod +x "$T/gh/PUT_repos_o_r_pulls_70_merge.after"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.merging | [.head, .sent] | map(tostring) | join(" ")')" = "$PCOMMIT true" ]
  [ "$(sj .unreachable)" = 1 ]
}

@test "PR text edited after the last read but before the merge is recorded, not hidden" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1; merge_ok 70 "$PMERGE"
  cat >> "$T/gh/PUT_repos_o_r_pulls_70_merge.after" <<S
jq '.title = "edited"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/pt" && mv "$T/pt" "$T/gh/GET_repos_o_r_pulls_70.json"
S
  cyc
  [ "$(sj '.plans | [.status, .text_changed] | map(tostring) | join(" ")')" = "merged true" ]
}

@test "maintenance while staged prints the committed state, not the cycle's uncommitted transitions" {
  plans_merged; launching
  kids "$SELF" "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
  inst "$C" ARB-slice running
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/sync" <<S
#!/bin/sh
: > "$HOME/.arbitron/maintenance"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$(j .reason)" = maintenance ]
  [ "$(j .slices.S01.status)" = launching ]
  [ "$(sj .slices.S01.status)" = launching ]
}

@test "a layout run listing this PR and another is not accepted" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj GET "repos/o/r/actions/runs?check_suite_id=51&per_page=10" "$(jq -nc --arg h "$PCOMMIT" --arg b "$EBR" '
    {workflow_runs: [{id: 7001, path: ".github/workflows/layout.yml", event: "pull_request", head_sha: $h, head_branch: "arb/ep-plans-g1",
                      run_attempt: 1, pull_requests: [{number: 70, base: {ref: $b}}, {number: 71, base: {ref: $b}}]}]}')"
  cyc
  [ "$(j .reason)" = plans_ci_failed ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a plans merge found after a lost answer gets the same landing check: out of scope is stuck" {
  approval; plans_pr merged "$PMERGE" '["docs/slices/ep/S01.md", "cmd/x.go"]'; anc "$PMERGE"
  jq --arg h "$PCOMMIT" '.plans = {number: 70, head: $h, status: "open", authorised_at: "2026-12-04T10:00:00Z",
       merging: {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 70, sent: true}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
  [ "$(sj '.plans | [.status, .blocker] | join(" ")')" = "changed foreign_merge" ]
}

@test "a recorded foreign plans merge stays stuck on the next cycle" {
  approval; plans_pr merged "$PMERGE" '["docs/slices/ep/S01.md", "cmd/x.go"]'; anc "$PMERGE"
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
  scoped "$PMERGE"
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
  [ "$(sj .plans.status)" = changed ]
}

@test "a merge found after a lost answer whose PR text changed since the check is recorded" {
  approval; plans_pr merged "$PMERGE"; anc "$PMERGE"
  jq --arg h "$PCOMMIT" '.plans = {number: 70, head: $h, status: "open", authorised_at: "2026-12-04T10:00:00Z",
       merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", head: $h, pr: 70, sent: true, text: "0000000000000000000000000000000000000000000000000000000000000000"}}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(sj '.plans | [.status, .text_changed] | map(tostring) | join(" ")')" = "merged true" ]
}

@test "the sent intent keeps the redaction-bound text" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghe PUT "repos/o/r/pulls/70/merge" "gh: Server Error (HTTP 502)"
  cyc
  [ "$(sj '.plans.merging.text | length')" = 64 ]
}

@test "a comparison answering 404 is a read error, never proof a merge is off the branch" {
  approval; plans_pr merged "$PMERGE"
  rm -f "$T/gh/GET_repos_o_r_compare_${PMERGE}...${TIP}.json"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.blocker // "none"')" = none ]
}

@test "a request file unreadable this cycle is left unconsumed" {
  plans_merged
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 0, "status": "pending"}}' > "$ER/requests/r1.json"
  chmod 000 "$ER/requests/r1.json"
  cyc
  chmod 600 "$ER/requests/r1.json"
  [ "$(sj '[.consumed[] | select(.id == "r1")] | length')" = 0 ]
}

@test "a comparison answering with an unknown status is a read error" {
  approval; plans_pr merged "$PMERGE"; anc "$PMERGE" "weird"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.blocker // "none"')" = none ]
}

@test "a slice merge found after a lost answer whose PR text changed since the check is recorded" {
  approved
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  jq --arg h "$HEADF" '.slices.S01 |= (.status = "approved" | .head = $h | .pr = 81 | .authorised_at = "2026-12-04T10:00:00Z"
       | .merging = {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: true, text: "0000000000000000000000000000000000000000000000000000000000000000"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(sj '.slices.S01 | [.status, .text_changed] | map(tostring) | join(" ")')" = "merged true" ]
}

@test "maintenance set during a resumed launch's branch lookup: the admission record is untouched" {
  plans_merged; launching
  jq '.slices.S01.launch.reserved = false' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  mkdir -p "$HOME/.arbitron"
  cat > "$T/ghhook" <<S
#!/bin/sh
case "\$2" in *git_ref_heads_arb_ep-s01-a1*) : > "$HOME/.arbitron/maintenance" ;; esac
exit 0
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(j .reason)" = maintenance ]
  [ ! -e "$TR/arb-admission.json" ] || [ "$(jq -r '.reservations | length' "$TR/arb-admission.json")" = 0 ]
}

@test "a plans PR already merged from another head: a durable foreign merge" {
  approval
  pr 70 5555555555555555555555555555555555555555 arb/ep-plans-g1 merged "$PMERGE"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" '[{"number": 70, "head": {"ref": "arb/ep-plans-g1"}}]'
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
  [ "$(sj '.plans | [.blocker, .merge_commit] | join(" ")')" = "foreign_merge $PMERGE" ]
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
}

@test "a docs-only classifier that cannot answer is a read error, not a failed check" {
  docs_repo only
  printf '#!/bin/sh\nexit 2\n' > "$TR/bin/docs-paths.sh"
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.status')" != ci_failed ]
}

@test "a PR head that moved during the docs-only fetch is a read error, not a failed check" {
  docs_repo only
  green 70 "$PCOMMIT" arb/ep-plans-g1 skipped
  # A force-push: the fetched head is no longer the authorised one.
  echo c >> "$T/src/docs/a.md"
  git -C "$T/src" -c user.name=t -c user.email=t@t commit -qam moved
  git -C "$T/src" update-ref refs/pull/70/head HEAD
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.status')" != ci_failed ]
}

@test "a check from an older workflow attempt is not accepted for the current one" {
  plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  # The run is now on attempt 2, whose test job is a different check run.
  ghj GET "repos/o/r/actions/runs?check_suite_id=51&per_page=10" "$(jq -nc --arg h "$PCOMMIT" --arg b "$EBR" '
    {workflow_runs: [{id: 7001, path: ".github/workflows/layout.yml", event: "pull_request", head_sha: $h, head_branch: "arb/ep-plans-g1",
                      run_attempt: 2, pull_requests: [{number: 70, base: {ref: $b}}]}]}')"
  ghj GET "repos/o/r/actions/runs/7001/attempts/2/jobs?per_page=100" '{"jobs": [{"name": "test", "check_run_url": "https://api.github.com/repos/o/r/check-runs/911"}, {"name": "font-portability", "check_run_url": "https://api.github.com/repos/o/r/check-runs/902"}]}'
  merge_ok 70 "$PMERGE"
  cyc
  [ "$(j .reason)" = plans_checks ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a rollback that cannot restore the committed state fails the cycle and saves nothing" {
  approval; plans_pr merged "$PMERGE"
  cp "$ER/state.json" "$T/before.json"
  # A read error raised inside a conditional: `if on_branch` on the merge.
  ghe GET "repos/o/r/compare/$PMERGE...$TIP" "gh: Server Error (HTTP 502)"
  real="$(readlink -f "$T/bin/mv")"
  cat > "$T/stubs/mv" <<S
#!/bin/sh
for a in "\$@"; do case "\$a" in */st.rb) exit 1 ;; esac; done
exec $real "\$@"
S
  chmod +x "$T/stubs/mv"
  cyc
  [ "$status" -ne 0 ]
  [[ "$stderr" == *"cannot restore the committed state"* ]]
  cmp "$T/before.json" "$ER/state.json"
}

@test "a successful merge answer with the PR record still open waits; the next cycle reconciles it" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj PUT "repos/o/r/pulls/70/merge" "$(jq -nc --arg s "$PMERGE" '{merged: true, sha: $s}')"
  cyc
  [ "$(j .reason)" = merge_reconcile ]
  [ "$(sj '.plans | [.status, .merging.merged, (.blocker // "none")] | join(" ")')" = "open $PMERGE none" ]
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cyc
  [ "$(sj '.plans | [.status, .merge_commit] | join(" ")')" = "merged $PMERGE" ]
}

@test "an epic branch with a URL-significant character is read by its encoded name" {
  EBR='epic/a#b'
  for f in "$ER/state.json" "$ER/plans/g1.json"; do
    jq --arg b "$EBR" 'if has("epic_branch") then .epic_branch = $b else . end
                       | if has("identity") then .identity.epic_branch = $b else . end' "$f" > "$T/x" && mv "$T/x" "$f"
  done
  ghj GET "repos/o/r/git/ref/heads/epic/a%23b" "$(jq -nc --arg s "$TIP" '{object: {type: "commit", sha: $s}}')"
  plans_pr
  cyc
  grep -q '^GET repos/o/r/git/ref/heads/epic/a%23b$' "$T/gh.log"
  [ "$status" -eq 0 ]
}

@test "a confirmed merge GitHub does not show yet: never sent again, stuck after six cycles" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj PUT "repos/o/r/pulls/70/merge" "$(jq -nc --arg s "$PMERGE" '{merged: true, sha: $s}')"
  cyc
  [ "$(j .reason)" = merge_reconcile ]
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = merge_reconcile ]; done
  cyc
  [ "$(j .reason)" = plans_merge_unconfirmed ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

@test "a confirmed merge whose PR then reports another merge commit is foreign" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj PUT "repos/o/r/pulls/70/merge" "$(jq -nc --arg s "$PMERGE" '{merged: true, sha: $s}')"
  cyc
  plans_pr merged 9999999999999999999999999999999999999999; anc 9999999999999999999999999999999999999999
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
}

@test "a confirmed merge whose follow-up read fails keeps the answer, and reconciles as the dispatcher's" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj PUT "repos/o/r/pulls/70/merge" "$(jq -nc --arg s "$PMERGE" '{merged: true, sha: $s}')"
  cat > "$T/gh/PUT_repos_o_r_pulls_70_merge.after" <<S
#!/bin/sh
rm -f "$T/gh/GET_repos_o_r_pulls_70.json"; echo "gh: Server Error (HTTP 502)" > "$T/gh/GET_repos_o_r_pulls_70.err"
S
  chmod +x "$T/gh/PUT_repos_o_r_pulls_70_merge.after"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj .plans.merging.merged)" = "$PMERGE" ]
  rm -f "$T/gh/GET_repos_o_r_pulls_70.err" "$T/gh/PUT_repos_o_r_pulls_70_merge.after"
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

@test "a merge GitHub answered merged with no SHA is kept as answered: six open reads block it merge_unconfirmed, never sent again" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" '{"merged": true, "sha": null}'
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output" >&3; false; }
  [ "$(sj '.slices.S01.merging | [.sent, .answered] | map(tostring) | join(" ")')" = "true true" ]
  for i in 1 2 3 4 5; do cyc; [ "$(sj .slices.S01.status)" = approved ] || { echo "$output" >&3; false; }; done
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked merge_unconfirmed" ] || { echo "$output" >&3; false; }
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
  # The owner resolves it once GitHub shows the landing: still the
  # dispatcher's own merge (owner_merge false), never sent again.
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"; scoped "$SMERGE" ""
  _id="$(sj '.slices.S01.merging.id')"; [ "$_id" != null ] || { sj .slices.S01 >&3; false; }
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"$_id\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"unknown\"}" > "$ER/requests/rm1.json"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ] || { echo "$output" >&3; sj .slices.S01 >&3; sj .consumed >&3; false; }
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

@test "an answered merge with no SHA that GitHub then shows landed is the dispatcher's own (owner_merge false)" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  merge_ok 81 "$SMERGE"
  ghj PUT "repos/o/r/pulls/81/merge" '{"merged": true, "sha": null}'
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output" >&3; false; }
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ] || { echo "$output" >&3; sj .slices.S01 >&3; false; }
}

@test "the state validator refuses a plans status outside its set" {
  plans_merged
  for bad in '"bogus"' '1' 'null' '"MERGED"'; do
    jq --argjson v "$bad" '.plans.status = $v' "$ER/state.json" > "$T/s"
    cp "$T/s" "$T/before"; cp "$T/s" "$ER/state.json"
    cyc
    [ "$status" -ne 0 ] || { echo "[$bad] $output" >&3; false; }
    cmp -s "$ER/state.json" "$T/before"
  done
  jq '.plans.status = "merged"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
}

@test "the state validator refuses an answered flag that is not a boolean" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" '{"merged": true, "sha": null}'
  cyc
  [ "$(sj .slices.S01.merging.answered)" = true ]
  jq '.slices.S01.merging.answered = "yes"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -ne 0 ] || { echo "$output" >&3; false; }
  cmp -s "$ER/state.json" "$T/before"
}

@test "an answered plans merge with no SHA that GitHub then shows landed is the dispatcher's own" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  ghj PUT "repos/o/r/pulls/70/merge" '{"merged": true, "sha": null}'
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output" >&3; false; }
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ] || { echo "$output" >&3; sj .plans >&3; false; }
}

@test "a slice whose confirmed merge GitHub never shows is blocked after six cycles, never sent again" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  cyc
  [ "$(j .reason)" = merge_reconcile ]
  # It waits without holding the cycle (in_flight), and is never sent again.
  for i in 1 2 3 4 5; do cyc; [ "$(sj .slices.S01.status)" = approved ]; done
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked merge_unconfirmed" ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

@test "a slice whose confirmed merge is then reported as another merge commit is foreign" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  cyc
  pr 81 "$HEADF" arb/ep-s01-a1 merged 9999999999999999999999999999999999999999; anc 9999999999999999999999999999999999999999
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked foreign_merge" ]
}


# sent_plans: the plans PR's merge was sent (its answer lost) with the PR's
# current text; GitHub still shows it open.
sent_plans() {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  local txt; txt="$(grep -o 'text=[0-9a-f]*' "$T/gh/GET_repos_o_r_check-runs_903_annotations_per_page_100.json" | cut -d= -f2)"
  jq --arg h "$PCOMMIT" --arg t "$txt" '.plans = {number: 70, head: $h, status: "open", authorised_at: "2026-12-04T10:00:00Z",
       merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 70, sent: true, text: $t}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
}

@test "a sent merge is never sent again while GitHub shows the PR open; after six cycles it is settled and sent fresh" {
  sent_plans; merge_ok 70 "$PMERGE"
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = merge_reconcile ]; done
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(sj .plans.merging.waits)" = 5 ]
  cyc
  [ "$(j .reason)" = plans_merging ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ]
}

@test "a lost send that GitHub later shows merged is reconciled without another send" {
  sent_plans
  cyc
  [ "$(j .reason)" = merge_reconcile ]
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a refused send with the PR shown open clears the intent, so a fresh send may follow" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghe PUT "repos/o/r/pulls/70/merge" "gh: Method Not Allowed (HTTP 405)"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.merging // "none"')" = none ]
}

@test "an unanswered send keeps its intent for reconciliation" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghe PUT "repos/o/r/pulls/70/merge" "gh: Server Error (HTTP 502)"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.merging | [.sent, (.text | length)] | map(tostring) | join(" ")')" = "true 64" ]
}

@test "a slice waiting on a sent merge does not hold up an independent start" {
  approved
  cyc
  # S02 no longer depends on S01, so it can start while S01 waits.
  jq '.slices |= map(if .id == "S02" then .depends_on = [] else . end)' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.slice)" = S02 ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a slice blocked merge_unconfirmed that GitHub later shows merged is settled; a retry written before is stale" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  for i in 1 2 3 4 5 6 7; do cyc; done
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked merge_unconfirmed" ]
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/r1.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged false" ]
  [ "$(sj '.consumed[] | select(.id == "r1") | .result')" = stale ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

@test "maintenance set while a successful merge is in flight: the answer is still recorded, never sent again" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghj PUT "repos/o/r/pulls/70/merge" "$(jq -nc --arg s "$PMERGE" '{merged: true, sha: $s}')"
  mkdir -p "$HOME/.arbitron"
  cat > "$T/gh/PUT_repos_o_r_pulls_70_merge.after" <<S
#!/bin/sh
: > "$HOME/.arbitron/maintenance"
S
  chmod +x "$T/gh/PUT_repos_o_r_pulls_70_merge.after"
  cyc
  [ "$(sj .plans.merging.merged)" = "$PMERGE" ]
  rm "$HOME/.arbitron/maintenance" "$T/gh/PUT_repos_o_r_pulls_70_merge.after"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(j .reason)" = plans_merge_unconfirmed ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

# lost_then <jq edit>: the plans merge is sent and unanswered; the PR record
# then shows the edit (applied as the send goes out).
lost_then() {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  ghe PUT "repos/o/r/pulls/70/merge" "gh: Server Error (HTTP 502)"
  jq "$1" "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p.after"
  printf 'case "$2" in *pulls_70_merge) cp "%s" "%s" ;; esac\n' "$T/p.after" "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/ghhook"
  chmod +x "$T/ghhook"
  cyc
  rm -f "$T/ghhook"
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.plans.merging.sent')" = true ]
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
}

@test "an unanswered send then a behind PR keeps the intent; the later merge is reconciled" {
  lost_then '.mergeable_state = "behind"'
}

@test "an unanswered send then a changed PR head keeps the intent; the later merge is reconciled" {
  lost_then '.head.sha = "5555555555555555555555555555555555555555"'
}

@test "a retry for a slice whose confirmed merge GitHub does not show yet waits, then is stale once it shows" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  for i in 1 2 3 4 5 6 7; do cyc; done
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked merge_unconfirmed" ]
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "r1")] | length')" = 0 ]
  [ "$(sj .slices.S01.status)" = blocked ]
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj .slices.S01.status)" = merged ]
  cyc
  [ "$(sj '.consumed[] | select(.id == "r1") | .result')" = stale ]
}

@test "a sent plans merge is resolved by its recorded PR number whatever discovery returns" {
  sent_plans
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" '[]'
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" '[{"number": 71, "head": {"ref": "arb/ep-plans-g1"}}, {"number": 72, "head": {"ref": "arb/ep-plans-g1"}}]'
  cyc
  [ "$(sj '.plans | [.status, .number] | map(tostring) | join(" ")')" = "merged 70" ]
}

@test "a read error between open observations restarts the settlement count" {
  sent_plans; merge_ok 70 "$PMERGE"
  for i in 1 2 3 4 5; do cyc; done
  [ "$(sj .plans.merging.waits)" = 5 ]
  ghe GET "repos/o/r/pulls/70" "gh: Server Error (HTTP 502)"; ghrm GET "repos/o/r/pulls/70"
  cp "$T/gh/GET_repos_o_r_pulls_70.json" "$T/keep" 2>/dev/null || true
  cyc
  [ "$(j .reason)" = unreachable ]
  rm -f "$T/gh/GET_repos_o_r_pulls_70.err"; plans_pr
  cyc
  [ "$(sj .plans.merging.waits)" = 1 ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a sent plans merge is settled from its PR without any listing call, even when listing fails" {
  sent_plans
  ghe GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100" "gh: Server Error (HTTP 502)"
  ghrm GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100"
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  ghrm GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=all&per_page=100"
  : > "$T/gh.log"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
  ! grep -q 'pulls?head=' "$T/gh.log" || false
}

@test "an unanswered plans send whose PR stays open but edited settles after six cycles, then is changed" {
  sent_plans
  jq '.head.sha = "5555555555555555555555555555555555555555"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = merge_reconcile ]; done
  cyc
  [ "$(j .reason)" = plans_pr_changed ]
  [ "$(sj '.plans.merging // "none"')" = none ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "a slice's sent merge with its PR missing, then shown merged, settles; a waiting retry is then stale" {
  approved; cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "approved"}}' > "$ER/requests/r1.json"
  ghrm GET "repos/o/r/pulls/81"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "r1")] | length')" = 0 ]
  [ "$(sj '.slices.S01.merging.sent')" = true ]
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
  [ "$(sj '.consumed[] | select(.id == "r1") | .result')" = stale ]
}

@test "a slice's sent merge settled foreign clears the intent and keeps the evidence; a retry then applies" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  cyc
  pr 81 "$HEADF" arb/ep-s01-a1 merged 9999999999999999999999999999999999999999; anc 9999999999999999999999999999999999999999
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker, (.merging // "none"), .foreign.merge_commit, .foreign.answered] | map(tostring) | join(" ")')" = \
    "blocked foreign_merge none 9999999999999999999999999999999999999999 $SMERGE" ]
  # Archived with its intent in merge_history, which every approval keeps.
  # The answer's SHA and the intent's answered flag are separate fields.
  [ "$(sj '.merge_history | map("\(.generation) \(.target) \(.outcome) \(.merge_commit) \(.answered_sha) \(.answered)") | join(",")')" = \
    "1 S01 foreign_merge 9999999999999999999999999999999999999999 $SMERGE true" ]
  [ "$(sj .slices.S01.foreign.confirmed)" = true ]
  jq -e '.merge_history[0].id | test("^m-[0-9a-f-]{36}$")' "$ER/state.json" >/dev/null
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj '.consumed[] | select(.id == "r1") | .result')" = applied ]
}

@test "missing-PR reads break the open streak: five 404s then an open read does not settle" {
  sent_plans; merge_ok 70 "$PMERGE"
  mv "$T/gh/GET_repos_o_r_pulls_70.json" "$T/pr70"
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = merge_reconcile ]; done
  mv "$T/pr70" "$T/gh/GET_repos_o_r_pulls_70.json"
  cyc
  [ "$(j .reason)" = merge_reconcile ]
  [ "$(sj '.plans.merging | [.waits, .nonopen, .sent] | map(tostring) | join(" ")')" = "1 0 true" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "six closed reads of a sent plans merge leave it unresolved for the owner, the intent kept" {
  sent_plans
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5; do cyc; [ "$(j .reason)" = merge_reconcile ]; done
  cyc
  [ "$(j .reason)" = plans_merge_unresolved ]
  [ "$(sj .plans.merging.sent)" = true ]
}

@test "a slice's sent merge: 404s break the open streak; six of them block it unresolved, the intent kept" {
  approved; cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mv "$T/gh/GET_repos_o_r_pulls_81.json" "$T/pr81"
  for i in 1 2 3 4 5; do cyc; done
  mv "$T/pr81" "$T/gh/GET_repos_o_r_pulls_81.json"
  cyc
  [ "$(sj '.slices.S01.merging | [.waits, .sent] | map(tostring) | join(" ")')" = "1 true" ]
  mv "$T/gh/GET_repos_o_r_pulls_81.json" "$T/pr81"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(sj '.slices.S01 | [.status, .blocker, .merging.sent] | map(tostring) | join(" ")')" = "blocked merge_unresolved true" ]
}

@test "generation two: the current sent plans merge settles before the superseded sweep, whose list fails" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  pr 70 "$PCOMMIT" arb/ep-plans-g2 merged "$PMERGE"; anc "$PMERGE"; scoped "$PMERGE"
  jq --arg h "$PCOMMIT" '.plans = {number: 70, head: $h, status: "open", authorised_at: "2026-12-04T10:00:00Z",
       merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 70, sent: true, text: "x"}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghe GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "gh: Server Error (HTTP 502)"
  cyc
  [ "$(sj '.plans | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged null" ]
}

@test "a refusal followed by a closed PR keeps the sent intent; a waiting retry is deferred" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghe PUT "repos/o/r/pulls/81/merge" "gh: Method Not Allowed (HTTP 405)"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/p.after"
  printf 'case "$2" in *pulls_81_merge) cp "%s" "%s" ;; esac\n' "$T/p.after" "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/ghhook"
  chmod +x "$T/ghhook"
  cyc
  rm -f "$T/ghhook"
  [ "$(j .reason)" = unreachable ]
  [ "$(sj .slices.S01.merging.sent)" = true ]
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "approved"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "r1")] | length')" = 0 ]
}

@test "an immediately seen foreign slice merge keeps its evidence through a later retry" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  # GitHub's record then shows another merge commit.
  cat > "$T/gh/PUT_repos_o_r_pulls_81_merge.after" <<S
#!/bin/sh
jq '.state = "closed" | .merged_at = "2026-12-04T11:00:00Z" | .merge_commit_sha = "9999999999999999999999999999999999999999"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/pt" && mv "$T/pt" "$T/gh/GET_repos_o_r_pulls_81.json"
S
  chmod +x "$T/gh/PUT_repos_o_r_pulls_81_merge.after"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker, .foreign.merge_commit, .foreign.answered] | join(" ")')" = \
    "blocked foreign_merge 9999999999999999999999999999999999999999 $SMERGE" ]
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj '.consumed[] | select(.id == "r1") | .result')" = applied ]
  [ "$(sj '.slices.S01.foreign.merge_commit')" = 9999999999999999999999999999999999999999 ]
}

@test "generation two: settling the sent plans merge comes before closing an open earlier-generation PR" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  pr 70 "$PCOMMIT" arb/ep-plans-g2 merged "$PMERGE"; anc "$PMERGE"; scoped "$PMERGE"
  jq --arg h "$PCOMMIT" '.plans = {number: 70, head: $h, status: "open", authorised_at: "2026-12-04T10:00:00Z",
       merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 70, sent: true, text: "x"}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 60, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  pr 60 5555555555555555555555555555555555555555 arb/ep-plans-g1 open
  cyc
  [ "$(sj .plans.status)" = merged ]
  ! grep -q '^PATCH' "$T/gh.log" || false
}

@test "an unreadable earlier-generation list does not hold up the current generation" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  pr 70 "$PCOMMIT" arb/ep-plans-g2 open
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g2&state=all&per_page=100" '[{"number": 70, "head": {"ref": "arb/ep-plans-g2"}}]'
  ghj GET "repos/o/r/compare/$TIP...$PCOMMIT" '{"merge_base_commit": {"sha": "4444444444444444444444444444444444444444"}, "files": [{"filename": "docs/slices/ep/S01.md"}]}'
  ghj GET "repos/o/r/commits/$PCOMMIT/check-runs?per_page=100&filter=latest" '{"check_runs": []}'
  ghe GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "gh: Server Error (HTTP 502)"
  cyc
  [ "$(j .reason)" = plans_checks ]
  [ "$(sj .plans.number)" = 70 ]
}

@test "a resumed launch at 400 children is not started: stuck spawner_full, the intent kept (0011)" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  jq -nc --arg p "$SELF" '[range(400) | {id: ("c\(.)"), workflowName: "ARB-other", parentInstanceId: $p}]' \
    > "$T/srv/_instances_parent_${SELF}_limit_500_offset_0_includeDismissed_true.json"
  cyc
  [ "$(j .reason)" = spawner_full ]
  [ "$(sj '.slices.S01 | [.status, .launch.slug, .launch.reserved] | map(tostring) | join(" ")')" = "launching ep-s01-a1 false" ]
}

# --- accepted checks are bound to what they were accepted for ---------------------------

@test "owner merges: a superseded-plans sweep that returns early keeps no owner_merge hint" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.blocker')" = owner_merge ]
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/70" '{}'
  pr 70 "$PCOMMIT" arb/ep-plans-g1 open
  MERGES=auto cyc
  [ "$(j .reason)" = superseded_plans_closed ]
  [ "$(j '.slices.S01.blocker')" = null ]
  [ "$(sj '.slices.S01.blocker')" = null ]
}

@test "accepted check-run ids are recorded with the PR and head they were accepted for: plans and slice" {
  MERGES=owner
  approval; plans_pr
  green 70 "$PCOMMIT" arb/ep-plans-g1
  cyc
  [ "$(j .reason)" = plans_owner_merge ]
  [ "$(sj '.plans.checks_for | "\(.pr) \(.head)"')" = "70 $PCOMMIT" ]
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  cyc
  [ "$(sj '.slices.S01.checks_for | "\(.pr) \(.head)"')" = "81 $HEADF" ]
}

@test "a retried slice drops the previous attempt's accepted checks" {
  plans_merged
  jq '.slices.S01 |= (.status = "needs_sync" | .attempt = 1 | .blocker = "behind" | .pr = 81
                      | .head = "5555555555555555555555555555555555555555"
                      | .checks = {"ci": 9} | .checks_for = {pr: 81, head: "5555555555555555555555555555555555555555"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "needs_sync"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(j .start.inputs.slug)" = ep-s01-a2 ]
  [ "$(sj '.slices.S01 | [(.checks // "none"), (.checks_for // "none")] | join(" ")')" = "none none" ]
}

# stranded_setup: S01's run (and, with "review", its awaited review) shown
# running, with a replan pending for this generation.
stranded_setup() {
  approved
  if [ "${1:-}" = review ]; then
    inst "$C" ARB-slice waiting; inst "$R" ARB-review running; kids "$C" "$R:ARB-review"
  else
    inst "$C" ARB-slice running
  fi
  vars "$C" '{"slug": "ep-s01-a1"}'
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
}

@test "L1: with a replan pending, a running slice run no walker drives is reported in ask by id; the replan stays pending" {
  stranded_setup
  echo '{"walkers": []}' > "$T/srv/_system_hold.json"
  cyc
  [ "$(j '[.ask[] | select(.kind == "stranded") | "\(.slice) \(.run)"] | join(",")')" = "S01 $C" ] || { echo "$output" >&3; false; }
  [ "$(sj '.consumed | length')" = 0 ]
}

@test "L1: the walker report is read once, after every running candidate's row (a run started meanwhile is listed)" {
  stranded_setup
  E=eeeeeeee-1111-4eee-8eee-eeeeeeeeeeee
  jq --arg e "$E" '.slices.S02 |= (.status = "running" | .attempt = 1 | .child = $e
       | .launch = {slug: "ep-s02-a1", token: "arb:00000000-0000-4000-8000-0000000000cc", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$E" ARB-slice running; vars "$E" '{"slug": "ep-s02-a1"}'
  jq -nc --arg e "$E" '{walkers: [{instance_id: $e}]}' > "$T/srv/_system_hold.json"
  : > "$T/srv.log"
  cyc
  [ "$(j '[.ask[] | select(.kind == "stranded") | "\(.slice) \(.run)"] | join(",")')" = "S01 $C" ] || { echo "$output" >&3; false; }
  [ "$(grep -c '^_system_hold$' "$T/srv.log")" = 1 ]
  h="$(grep -n '^_system_hold$' "$T/srv.log" | cut -d: -f1)"
  for id in "$C" "$E"; do
    r="$(grep -n "^_instances_$id\$" "$T/srv.log" | head -1 | cut -d: -f1)"
    [ -n "$r" ] && [ "$r" -lt "$h" ] || { echo "$id row $r, hold $h" >&3; false; }
  done
}

@test "L1: a run whose row changes, or that leaves running, after the walker report is never reported stranded" {
  # As the report is read, the slice enters its review wait (its walker
  # left), or its row moves on: either way the two reads are not one interval.
  for st in waiting running; do
    stranded_setup; echo '{"walkers": []}' > "$T/srv/_system_hold.json"
    if [ "$st" = waiting ]; then
      jq -nc --arg i "$C" '{id:$i, workflowName:"ARB-slice", state:"waiting", updatedAt:"2026-12-04T10:00:00Z"}' > "$T/after.json"
    else
      jq -nc --arg i "$C" '{id:$i, workflowName:"ARB-slice", state:"running", updatedAt:"2026-12-04T10:05:00Z"}' > "$T/after.json"
    fi
    cp "$T/srv/_system_hold.json" "$T/hold.keep"
    rm -f "$T/srv/_system_hold.json"
    cat > "$T/stubs/curl.wrap" <<S
#!/bin/sh
for a in "\$@"; do case "\$a" in *system/hold*) cp "$T/hold.keep" "$T/srv/_system_hold.json"; cp "$T/after.json" "$T/srv/_instances_$C.json" ;; esac; done
exec "$T/stubs/curl.real" "\$@"
S
    [ -e "$T/stubs/curl.real" ] || mv "$T/stubs/curl" "$T/stubs/curl.real"
    cp "$T/stubs/curl.wrap" "$T/stubs/curl"; chmod +x "$T/stubs/curl"
    cyc
    [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ] || { echo "$st: $output" >&3; false; }
    mv "$T/stubs/curl.real" "$T/stubs/curl"
  done
}

@test "L1: a running awaited review no walker drives is reported in ask by its id" {
  stranded_setup review
  echo '{"walkers": []}' > "$T/srv/_system_hold.json"
  cyc
  [ "$(j '[.ask[] | select(.kind == "stranded") | "\(.slice) \(.run)"] | join(",")')" = "S01 $R" ] || { echo "$output" >&3; false; }
}

@test "L1: a run the walker report lists, or any run when the report is unavailable, is never reported stranded" {
  stranded_setup
  jq -nc --arg c "$C" '{walkers: [{instance_id: $c, node_id: "doer", node_type: "agent_call", since: "2026-12-04T10:00:00Z"}]}' > "$T/srv/_system_hold.json"
  cyc
  [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ] || { echo "$output" >&3; false; }
  rm -f "$T/srv/_system_hold.json"
  cyc
  [ "$(j .reason)" != unreachable ] || { echo "$output" >&3; false; }
  [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ]
  echo '{"walkers": "x"}' > "$T/srv/_system_hold.json"
  cyc
  [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ]
  # A report whose entries lack an instance id proves nothing.
  echo '{"walkers": [{}]}' > "$T/srv/_system_hold.json"
  cyc
  [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ] || { echo "$output" >&3; false; }
}

@test "L1: without a replan pending, a running run no walker drives is never reported stranded" {
  stranded_setup
  rm -f "$ER/requests/rp1.json"
  echo '{"walkers": []}' > "$T/srv/_system_hold.json"
  cyc
  [ "$(j '[.ask[]? | select(.kind == "stranded")] | length')" = 0 ] || { echo "$output" >&3; false; }
}

@test "a replan pending for the approved generation: reconciled, the approved slice held for the owner (draining), no start" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j .action)" = wait ]
  [ "$(j .reason)" = replan_draining ]
  [ "$(sj '.slices.S01.status')" = approved ]
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(sj '.consumed | length')" = 0 ]
  echo '{"action": "replan", "generation": 9}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j .reason)" != replan_draining ]
}


@test "a replan pending: no superseded-plans close is sent either" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/70" '{}'
  pr 70 "$PCOMMIT" arb/ep-plans-g1 open
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g2&state=all&per_page=100" '[]'
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 2}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j .reason)" != superseded_plans_closed ]
  ! grep -q '^PATCH' "$T/gh.log" || false
}

@test "a request whose file name holds a newline never stops the cycle" {
  approved
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/$(printf 'rp1\nBAD!')".json
  cyc
  [ "$(j .reason)" != replan_pending ]
}


@test "superseded-plans close: maintenance raised while the requests are scanned sends no close" {
  jq '.generation = 2 | .approval = "plans/g2.json"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/70" '{}'
  pr 70 "$PCOMMIT" arb/ep-plans-g1 open
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g2&state=all&per_page=100" '[]'
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 9}' > "$ER/requests/zz1.json"
  real="$(readlink "$T/bin/jq")"; rm "$T/bin/jq"
  printf '#!/bin/sh\nfor a; do case "$a" in */requests/zz1.json) mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance" ;; esac; done\nexec %s "$@"\n' "$real" > "$T/bin/jq"
  chmod +x "$T/bin/jq"
  cyc
  ! grep -q '^PATCH' "$T/gh.log" || false
}


# replan_on_read <path fragment>: the gh stub queues a replan for generation 1
# when it is called with a matching path.
replan_on_read() {
  mv "$T/stubs/gh" "$T/stubs/gh.real"
  cat > "$T/stubs/gh" <<S
#!/bin/sh
case "\$*" in *"$1"*) mkdir -p "$ER/requests"; echo '{"action": "replan", "generation": 1}' > "$ER/requests/late1.json" ;; esac
exec "$T/stubs/gh.real" "\$@"
S
  chmod +x "$T/stubs/gh"
}

# crash_after_w2: S01's launch stops between W2 and W3 (the maintenance flag
# appears inside admission): launching, reserved false, both holds unbound.
crash_after_w2() {
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
  grep -q "\"$TOK1\"" "$TR/arb-admission.json"
}
fence_of() { sj "[(.fences // [])[] | select(.slice == \"$1\")] | last | $2"; }

@test "a replan written after the batch was read (R2) does not stop this invocation's start; the next one drains" {
  plans_merged
  replan_on_read "git/ref/heads/arb/ep-s01-a1"
  cyc
  [ "$(j .action)" = start ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '[.consumed[].id] | index("late1") // "none"')" = none ]
  kids "$SELF"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "wait replan_draining" ]
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "launching in_flight" ]
}

@test "a replan queued during the merge checks: the approved slice still merges (the generation drains)" {
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  replan_on_read "annotations"
  cyc
  grep -q '^PUT' "$T/gh.log"
}

@test "a replan pending: the cycle's own merge of the last in-flight slice drains the generation, so it stops replan_pending at once" {
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  merge_ok 81 "$SMERGE"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  grep -q '^PUT' "$T/gh.log"
  [ "$(sj .slices.S01.status)" = merged ] || { echo "$output $(sj .slices.S01)" >&3; false; }
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ] || { echo "$output" >&3; false; }
}

@test "a sent merge whose answer was lost is reconciled before a pending replan stops the cycle" {
  approved
  cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: true}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(sj '.slices.S01.status')" = merged ]
  [ "$(j .reason)" = replan_pending ]
}

@test "a slice whose depends_on cannot be read is never launched" {
  jq '.slices[0].depends_on = null' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  plans_merged
  cyc
  [ "$(j .action)" != start ]
  [ "$(sj '.slices.S01.status')" != launching ]
}


@test "a replan pending with a superseded plans PR open: no close, and a lost slice merge is still reconciled" {
  approved
  cyc
  jq --arg h "$HEADF" '.generation = 2 | .approval = "plans/g2.json"
     | .slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: true}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/70" '{}'
  pr 70 "$PCOMMIT" arb/ep-plans-g1 open
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 2}' > "$ER/requests/rp1.json"
  cyc
  ! grep -q '^PATCH' "$T/gh.log" || false
  [ "$(sj '.slices.S01.status')" = merged ] || { echo "$output" >&3; false; }
}


@test "a replan pending while the generation drains: wait replan_draining, nothing new starts; once settled, stuck replan_pending" {
  MERGES=owner
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "wait replan_draining" ]
  [ "$(sj '.slices.S01.status')" = approved ]
  ! grep -q '^PUT' "$T/gh.log" || false
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01.status')" = merged ]
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ]
}

@test "a replan pending: the superseded-plans sweep is skipped, so an unreadable older PR blocks nothing" {
  approved
  cyc
  jq --arg h "$HEADF" '.generation = 2 | .approval = "plans/g2.json"
     | .slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", text: "x", at: "2026-12-04T10:00:00Z", head: $h, pr: 81, sent: true}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 70, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  rm -f "$T/gh/GET_repos_o_r_pulls_70.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 2}' > "$ER/requests/rp1.json"
  cyc
  [ "$(sj '.slices.S01.status')" = merged ] || { echo "$output $stderr" >&3; false; }
  ! grep -q 'pulls/70$' "$T/gh.log" || false
}

@test "an unresolved plans merge is the owner's to settle: reopening the PR settles it as not merged, then a replan can apply" {
  MERGES=owner
  sent_plans
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(j .reason)" = plans_merge_unresolved ]
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  jq '.state = "open"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6 7; do cyc; done
  [ "$(sj '.plans.merging // "none"')" = none ] || { echo "$output" >&3; false; }
  [ "$(j .reason)" = replan_pending ]
  ! ( . "$LIB/trust.sh"; arb_epic_draining "$ER/state.json" )
}


@test "identity: an approval for another repository is refused by the cycle" {
  jq '.repo = "https://github.com/fork/r.git"' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  plans_merged
  cyc
  [ "$status" -eq 1 ]
  ! grep -q '^PUT\|^POST' "$T/gh.log" || false
}


@test "draining with a replan pending: no launch preparation at all for an eligible slice" {
  jq '.slices[1].depends_on = []' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-000000000001", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice running
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000001", "outcome": "running"}'
  kids "$SELF" "$C:ARB-slice"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "wait replan_draining" ] || { echo "$output $stderr" >&3; false; }
  ! grep -q 'git/ref/heads/arb/ep-s02' "$T/gh.log" || false
  [ "$(sj '[.slices.S02.status, .slices.S02.attempt, (.attempts["ep-s02-a"] // 0)] | map(tostring) | join(" ")')" = "pending 0 0" ]
}

@test "L2, same spawner, a replan pending: reservation_orphaned and fenced, nothing resumed; the holds stay" {
  plans_merged; crash_after_w2
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_orphaned" ]
  [ "$(fence_of S01 '[.open, .reserved, .token, .generation, .attempt] | map(tostring) | join(" ")')" = "true false $TOK1 1 1" ]
  grep -q "\"$TOK1\"" "$TR/arb-admission.json"
}

@test "L1, same spawner, a replan pending: reservation_orphaned and fenced (reserved false), no admission read" {
  plans_merged; launching
  jq '.slices.S01.launch.reserved = false' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  echo 'not json' > "$TR/arb-admission.json"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_orphaned" ]
  [ "$(fence_of S01 '.reserved')" = false ]
}

@test "a replan pending, the launch's own reservation held without its review: never withdrawn (no orphan)" {
  plans_merged
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/flock" <<S
#!/bin/sh
case "\$*" in *8*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/flock") "\$@"
S
  chmod +x "$T/stubs/flock"
  cyc
  rm "$T/stubs/flock" "$HOME/.arbitron/maintenance"
  jq '.reservations |= map(select(.token != "arb:00000000-0000-4000-8000-000000000001/review"))' "$TR/arb-admission.json" > "$T/x" && cp "$T/x" "$TR/arb-admission.json"
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(sj '.slices.S01.launch.token // "none"')" = "arb:00000000-0000-4000-8000-000000000001" ] || { echo "$output $stderr" >&3; false; }
  grep -q '"arb:00000000-0000-4000-8000-000000000001"' "$TR/arb-admission.json"
}


@test "another spawner, a replan pending: reservation_orphaned and fenced; its holds do not hold the replan" {
  plans_merged; crash_after_w2
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_orphaned" ]
  [ "$(fence_of S01 '[.open, .spawner] | map(tostring) | join(" ")')" = "true eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee" ]
  grep -q "\"$TOK1\"" "$TR/arb-admission.json"
}

@test "a retry waits while the slice's fence is open; close_fence (after the procedure) then the retry apply in one batch" {
  plans_merged; crash_after_w2
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_orphaned" ]
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/rt1.json"
  jq '.reservations = []' "$TR/arb-admission.json" > "$T/x" && cp "$T/x" "$TR/arb-admission.json"
  cyc
  [ "$(sj '[.consumed[].id] | index("rt1") // "none"')" = none ]
  [ "$(fence_of S01 .open)" = true ]
  # The procedure ran: the holds were released; close the fence by its own generation.
  echo "{\"action\": \"close_fence\", \"generation\": 1, \"slice\": \"S01\", \"attempt\": 1, \"token\": \"$TOK1\"}" > "$ER/requests/zf1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "zf1" or .id == "rt1") | "\(.id)=\(.result)"] | sort | join(",")')" = "rt1=applied,zf1=applied" ]
  [ "$(fence_of S01 '[.open, .closed_by] | map(tostring) | join(" ")')" = "false zf1" ]
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.slug)" = ep-s01-a2 ]
}

@test "an admission record of the wrong shape is unreachable for a retry's hold check, never no holds" {
  plans_merged
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/rt1.json"
  jq --arg t "$TOK1" '.slices.S01 = (.slices.S01 + {status: "blocked", attempt: 1, launch: {slug: "ep-s01-a1", token: $t, spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"}})' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  echo '{"version": 1, "reservations": {}, "spent": []}' > "$TR/arb-admission.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "wait unreachable" ] || { echo "$output $stderr" >&3; false; }
}

@test "a resumable launch with a replan pending is fenced without reading the admission record (L3)" {
  plans_merged; crash_after_w2
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  jq '.reservations = {}' "$TR/arb-admission.json" > "$T/x" && cp "$T/x" "$TR/arb-admission.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked reservation_orphaned" ]
}


# --- the state model (DR-007): stalled launches, fences, requests --------------

@test "L3: a reserved launch with no child after 30 minutes is launch_stalled, fenced, and the run stops" {
  plans_merged; launching
  jq '.slices.S01.launch.at = "2026-01-01T00:00:00Z"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck launch_stalled" ]
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked launch_stalled" ]
  [ "$(fence_of S01 '[.open, .reserved, .token, .slug] | map(tostring) | join(" ")')" = "true true $TOK1 ep-s01-a1" ]
}

@test "L3: within 30 minutes and its spawner alive, a reserved launch waits in_flight" {
  plans_merged; launching
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee
  inst eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee ARB-epic running
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "launching in_flight" ]
  [ "$(sj '(.fences // []) | length')" = 0 ]
}

@test "L3: another spawner that has ended: launch_stalled at once" {
  plans_merged; launching
  jq '.slices.S01.launch.spawner = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee
  inst eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee ARB-epic cancelled
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck launch_stalled" ]
  [ "$(fence_of S01 '.spawner')" = eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee ]
}

@test "a child must carry the launch's token as well as its slug" {
  plans_merged; launching
  kids "$SELF" "$C:ARB-slice"
  vars "$C" '{"slug": "ep-s01-a1", "arb_launch": "arb:00000000-0000-4000-8000-000000000999", "outcome": "running"}'
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "launching in_flight" ]
}

@test "two children with the launch's slug and token: ambiguous_child, fenced" {
  plans_merged; launching
  D=dddddddd-dddd-4ddd-8ddd-dddddddddddd
  kids "$SELF" "$C:ARB-slice" "$D:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"; vars "$D" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked ambiguous_child" ]
  [ "$(fence_of S01 .open)" = true ]
}

@test "a late child of an open fence in its own generation: the fence closes and the slice takes the child" {
  plans_merged; launching
  jq '.slices.S01.launch.at = "2026-01-01T00:00:00Z"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(sj .slices.S01.blocker)" = launch_stalled ]
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"outcome\": \"running\"}"
  inst "$C" ARB-slice running
  cyc
  [ "$(sj '.slices.S01 | [.status, .child] | join(" ")')" = "running $C" ]
  [ "$(fence_of S01 '[.open, .child, .closed_by] | map(tostring) | join(" ")')" = "false $C late_child" ]
  [ "$(sj '(.leftovers // []) | length')" = 0 ]
}

@test "a late child of an older generation's fence goes to leftovers; the current slice is untouched" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 0, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "fence_open" | .attempt = 1
                      | .launch = {slug: "ep-s01-a1", token: $t, spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  # Even with the same launch on the slice, an older generation's child never attaches.
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked fence_open" ]
  [ "$(sj '.leftovers | map("\(.generation) \(.slice) \(.child)") | join(",")')" = "0 S01 $C" ]
  [ "$(fence_of S01 .open)" = false ]
}

@test "S11: a pending slice with an open fence is blocked fence_open, never launched" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: false, at: "2026-01-01T00:00:00Z", blocker: "reservation_orphaned", holds_possible: true, open: true, child: null}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked fence_open" ]
  [ "$(j .action)" != start ]
}

@test "close_fence matches the fence's own generation and token; any other is stale and the fence stays open" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: false, at: "2026-01-01T00:00:00Z", blocker: "reservation_orphaned", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .attempt = 1 | .blocker = "reservation_orphaned")' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"close_fence\", \"generation\": 2, \"slice\": \"S01\", \"attempt\": 1, \"token\": \"$TOK1\"}" > "$ER/requests/f1.json"
  echo '{"action": "close_fence", "generation": 1, "slice": "S01", "attempt": 1, "token": "arb:00000000-0000-4000-8000-0000000000bb"}' > "$ER/requests/f2.json"
  cyc
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | sort | join(",")')" = "f1=stale,f2=stale" ]
  [ "$(fence_of S01 .open)" = true ]
}

@test "a request for another generation is stale" {
  plans_merged
  jq '.slices.S01 |= (.status = "failed" | .attempt = 1)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 2, "slice": "S01", "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r1.json"
  echo '{"action": "retry", "slice": "S01", "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r2.json"
  cyc
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | sort | join(",")')" = "r1=stale,r2=invalid" ]
  [ "$(sj .slices.S01.status)" = failed ]
}

@test "a capacity refusal opens no fence (S5: nothing was admitted)" {
  plans_merged
  MAXF=3
  for t in a b; do sh "$LIB/arb-admission.sh" --reserve --workflow ARB-fix --token "h-$t" --limit 6 >/dev/null; done
  cyc
  [ "$(j .reason)" = capacity ]
  [ "$(sj '(.fences // []) | length')" = 0 ]
}

@test "an admitted reservation whose response cannot be read keeps its launch (S5): the attempt is never withdrawn" {
  plans_merged
  cp -R "$LIB" "$T/lib2"
  mv "$T/lib2/arb-admission.sh" "$T/lib2/real-admission.sh"
  printf '#!/bin/sh\nsh "$(dirname "$0")/real-admission.sh" "$@" > /dev/null || exit $?\nprintf "{not json"\n' > "$T/lib2/arb-admission.sh"
  _l="$LIB"; LIB="$T/lib2"; cyc; LIB="$_l"
  [ "$(j '[.action, .reason] | join(" ")')" = "wait unreachable" ] || { echo "$output" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .attempt, .launch.token] | map(tostring) | join(" ")')" = "launching 1 arb:00000000-0000-4000-8000-000000000001" ]
  [ "$(sj '.attempts["ep-s01-a"]')" = 1 ]
  [ "$(jq '[.reservations[] | select(.token == "arb:00000000-0000-4000-8000-000000000001")] | length' "$TR/arb-admission.json")" = 1 ]
}

@test "an admission answer refusing without its count and limit is unreadable: the launch is kept, never withdrawn" {
  plans_merged
  cp -R "$LIB" "$T/lib2"
  mv "$T/lib2/arb-admission.sh" "$T/lib2/real-admission.sh"
  printf '#!/bin/sh\nsh "$(dirname "$0")/real-admission.sh" "$@" > /dev/null || exit $?\nprintf "{\\"admitted\\": false, \\"already\\": false}"\n' > "$T/lib2/arb-admission.sh"
  _l="$LIB"; LIB="$T/lib2"; cyc; LIB="$_l"
  [ "$(j '[.action, .reason] | join(" ")')" = "wait unreachable" ] || { echo "$output" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .attempt] | map(tostring) | join(" ")')" = "launching 1" ]
}

@test "an admission that commits and then prints nothing, or two values, keeps the launch: only an explicit refusal withdraws" {
  for body in '' '{"admitted": true, "already": false}{"admitted": true, "already": false}' \
              '{"admitted": false, "already": false, "count": 6, "limit": 6} {"admitted": false, "already": false, "count": 6, "limit": 6}' \
              '{"admitted": true, "already": false, "admitted": false, "count": 6, "limit": 6}'; do
    rm -rf "$T/lib2" "$ER/state.json" "$TR/arb-admission.json" "$T/uuid.n"; approval; plans_merged
    cp -R "$LIB" "$T/lib2"
    mv "$T/lib2/arb-admission.sh" "$T/lib2/real-admission.sh"
    printf '%s\n' '#!/bin/sh' 'sh "$(dirname "$0")/real-admission.sh" "$@" > /dev/null || exit $?' "printf '%s' '$body'" > "$T/lib2/arb-admission.sh"
    _l="$LIB"; LIB="$T/lib2"; cyc; LIB="$_l"
    [ "$(j '[.action, .reason] | join(" ")')" = "wait unreachable" ] || { echo "[$body] $output" >&3; false; }
    [ "$(sj '.slices.S01 | [.status, .attempt, .launch.token] | map(tostring) | join(" ")')" = "launching 1 arb:00000000-0000-4000-8000-000000000001" ]
    [ "$(jq '[.reservations[] | select(.token == "arb:00000000-0000-4000-8000-000000000001")] | length' "$TR/arb-admission.json")" = 1 ]
  done
}

@test "a resumed launch whose plan changed is blocked plan_changed and fenced (L2 holds may exist)" {
  plans_merged; crash_after_w2
  kids "$SELF"
  printf 'other\n' > "$T/p1"; plan_tree
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked plan_changed" ]
  [ "$(fence_of S01 '[.open, .reserved] | map(tostring) | join(" ")')" = "true false" ]
}

@test "S9: a state the shared validator refuses is never replaced (a fence without its spawner)" {
  plans_merged
  jq '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", reserved: false, open: true, child: null, at: "2026-01-01T00:00:00Z"}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"fences is not valid"* ]] || [[ "$output" == *"fences is not valid"* ]]
  cmp "$T/before" "$ER/state.json"
}

# unresolved_slice: S01's sent merge (intent m-1) blocked merge_unresolved
# (PR 81 closed six cycles running).
unresolved_slice() {
  approved; cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-000000000001", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_81.json"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(sj '.slices.S01 | [.status, .blocker] | join(" ")')" = "blocked merge_unresolved" ]
}

@test "a merge intent carries a unique id (m-<uuid>), committed before the send" {
  approved
  green 81 "$HEADF" arb/ep-s01-a1
  echo "gh: connection reset" > "$T/gh/PUT_repos_o_r_pulls_81_merge.err"
  cyc
  grep -q '^PUT' "$T/gh.log"
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01.merging | [.sent, .id] | map(tostring) | join(" ")')" = "true m-00000000-0000-4000-8000-000000000001" ]
}

@test "resolve_merge not_merged: the recorded intent moves to merge_history; the slice is blocked merge_abandoned" {
  unresolved_slice
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "rm1") | .result] | join(",")')" = applied ]
  [ "$(sj '[.slices.S01.status, .slices.S01.blocker, (.slices.S01.merging // "none"), .merge_history[0].id, .merge_history[0].outcome, .merge_history[0].target, .merge_history[0].generation] | map(tostring) | join(" ")')" = \
    "blocked merge_abandoned none m-00000000-0000-4000-8000-000000000001 not_merged S01 1" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "resolve_merge for another intent, PR or head is stale; unknown needs the PR gone; a slice not unresolved is stale" {
  unresolved_slice
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000000\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm1.json"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 82, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm2.json"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"unknown\"}" > "$ER/requests/rm3.json"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S02\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm4.json"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"merged\"}" > "$ER/requests/rm5.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id | startswith("rm")) | "\(.id)=\(.result)"] | sort | join(",")')" = "rm1=stale,rm2=stale,rm3=stale,rm4=stale,rm5=invalid" ]
  [ "$(sj '.slices.S01 | [.status, .blocker, .merging.id] | join(" ")')" = "blocked merge_unresolved m-00000000-0000-4000-8000-000000000001" ]
}

@test "resolve_merge unknown applies when GitHub no longer shows the PR" {
  unresolved_slice
  rm "$T/gh/GET_repos_o_r_pulls_81.json"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"unknown\"}" > "$ER/requests/rm1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "rm1") | .result] | join(",")')" = applied ]
  [ "$(sj '.slices.S01.blocker')" = merge_abandoned ]
}

@test "resolve_merge for the plans at their unresolved stop: plans_merge_abandoned, and it stays stopped" {
  sent_plans
  jq '.plans.merging.id = "m-00000000-0000-4000-8000-00000000000f"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(j .reason)" = plans_merge_unresolved ]
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"plans\", \"intent_id\": \"m-00000000-0000-4000-8000-00000000000f\", \"pr\": 70, \"head\": \"$PCOMMIT\", \"outcome\": \"not_merged\"}" > "$ER/requests/rp1.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck plans_merge_abandoned" ]
  [ "$(sj '[.plans.status, (.plans.merging // "none"), .merge_history[0].id, .merge_history[0].target] | map(tostring) | join(" ")')" = "merge_abandoned none m-00000000-0000-4000-8000-00000000000f plans" ]
  cyc
  [ "$(j .reason)" = plans_merge_abandoned ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "R3: a late child that opens its PR after its fence closed: the fence and its leftover get the PR, never the slice" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  inst "$C" ARB-slice running
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.leftovers | map("\(.child) \(.pr)") | join(",")')" = "$C null" ] || { echo "$output" >&3; false; }
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 81}}"
  cyc
  [ "$(sj '.leftovers | map("\(.child) \(.pr)") | join(",")')" = "$C 81" ] || { echo "$output" >&3; false; }
  [ "$(sj '.fences[0] | "\(.pr) \(.pr_final // false)"')" = "81 false" ]
  [ "$(sj '.slices.S01 | [.status, (.pr // "none"), (.child // "none")] | join(" ")')" = "blocked none none" ]
  # Known: no further reads change it.
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.leftovers | map("\(.child) \(.pr)") | join(",")')" = "$C 81" ]
}

@test "the state validator refuses a fence whose pr_final is not a boolean" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  inst "$C" ARB-slice running
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.fences[0].closed_by')" = late_child ] || { echo "$output" >&3; false; }
  jq '.fences[0].pr_final = "yes"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -ne 0 ] || { echo "$output" >&3; false; }
  cmp -s "$ER/state.json" "$T/before"
}

@test "R3: a closed late-child fence whose child a slice took is reconciled with that slice, never read for the fence" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  inst "$C" ARB-slice running
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.fences[0] | "\(.closed_by) \(.child)"')" = "late_child $C" ] || { echo "$output" >&3; false; }
  # A slice now holds that child as its own run: the fence loop leaves it.
  jq --arg c "$C" '.slices.S02.child = $c' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 81}}"
  cyc
  [ "$(sj '.fences[0].pr')" = null ] || { echo "$output" >&3; sj .fences >&3; false; }
}

@test "R3: a late child that ends with no PR is read one last time, then no more" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  inst "$C" ARB-slice failed
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.fences[0] | "\(.pr) \(.pr_final // false)"')" = "null true" ] || { echo "$output" >&3; false; }
  printf '%s\n' "_instances_${C}_variables" "_instances_${C}" >> "$T/srv/FAIL"
  cyc
  [ "$(j .reason)" != unreachable ]
}

@test "R3: a late child that ends with no PR in its output: discovery for its branch stays open across read errors until GitHub shows its PR" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  inst "$C" ARB-slice failed
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  ghrm GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100"
  ghe GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" "gh: Bad Gateway (HTTP 502)"
  cyc
  [ "$status" -eq 0 ] && [ "$(j .reason)" != unreachable ] || { echo "$output $stderr" >&3; false; }
  # The engine is done with the child; GitHub is not.
  [ "$(sj '.fences[0] | "\(.pr) \(.pr_final // false)"')" = "null true" ] || { echo "$output" >&3; false; }
  [ "$(sj '[.discovery[] | "\(.branch) \(.child)"] | join(",")')" = "arb/ep-s01-a1 $C" ]
  rm -f "$T/gh/GET_repos_o_r_pulls_head_o_arb_ep-s01-a1_state_all_per_page_100.err"
  # Not found, not a list, or a list with no state: no evidence, discovery stays open.
  for ans in 404 '{}' '[{"number": 84, "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'; do
    ghrm GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100"
    [ "$ans" = 404 ] || ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" "$ans"
    cyc
    [ "$status" -eq 0 ] && [ "$(j .reason)" != unreachable ] || { echo "[$ans] $output $stderr" >&3; false; }
    [ "$(sj '[.fences[0].pr, (.discovery | length)] | map(tostring) | join(" ")')" = "null 1" ] || { echo "[$ans] $output" >&3; false; }
  done
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" \
    '[{"number": 7, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "fork/r"}}}, {"number": 84, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '[.fences[0].pr, .fences[0].open_prs, (.discovery | length)] | map(tojson) | join(" ")')" = '84 [84] 0' ] || { echo "$output" >&3; false; }
}

@test "R3: a late child that ends with a PR in its output still has its branch looked up: a replacement PR is reported open" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  # Its fence closes while it runs, with no PR yet.
  inst "$C" ARB-slice running
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[]'
  cyc
  [ "$(sj '.fences[0] | [.open, .pr] | map(tojson) | join(" ")')" = 'false null' ] || { echo "$output" >&3; sj .fences >&3; false; }
  # It ends naming its first PR; its branch has a replacement open.
  inst "$C" ARB-slice failed
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 83}}"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" \
    '[{"number": 83, "state": "closed", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}, {"number": 85, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '[.fences[0].pr, .fences[0].open_prs, (.discovery | length)] | map(tojson) | join(" ")')" = '83 [85] 0' ] || { echo "$output $stderr" >&3; sj .fences >&3; false; }
}

@test "discovery: a clean empty answer keeps it open for 30 minutes (a cancelled child's create may still land), then it closes" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .pr = null | .observed_pr = null
      | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice cancelled
  vars "$C" '{"slug": "ep-s01-a1"}'
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[]'
  cyc
  [ "$(sj '[.slices.S01.status, (.discovery | length)] | map(tostring) | join(" ")')" = "failed 1" ] || { echo "$output" >&3; false; }
  cyc
  [ "$(sj '.discovery | length')" = 1 ]
  # The create lands after the cancel: still recorded.
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[{"number": 83, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '[.slices.S01.observed_pr, .slices.S01.open_prs, (.discovery | length)] | map(tojson) | join(" ")')" = '83 [83] 0' ] || { echo "$output" >&3; false; }
  # A discovery opened more than 30 minutes ago that still finds nothing closes.
  jq --arg c "$C" '.discovery = [{branch: "arb/ep-s01-a1", child: $c, slice: "S01", generation: 1, since: "2020-01-01T00:00:00Z"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[]'
  cyc
  [ "$(sj '.discovery | length')" = 0 ] || { echo "$output" >&3; false; }
  # ...but never on a read error.
  jq --arg c "$C" '.discovery = [{branch: "arb/ep-s01-a1", child: $c, slice: "S01", generation: 1, since: "2020-01-01T00:00:00Z"}]' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghrm GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100"; ghe GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" "gh: Bad Gateway (HTTP 502)"
  cyc
  [ "$(sj '.discovery | length')" = 1 ] || { echo "$output" >&3; false; }
}

@test "a terminal slice child whose branch shows two PRs from this repository is credited with neither; the open one is reported" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .pr = null | .observed_pr = null
      | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice failed
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "failed"}'
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" \
    '[{"number": 83, "state": "closed", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}, {"number": 85, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '.slices.S01 | [.status, .observed_pr, .open_prs] | map(tojson) | join(" ")')" = '"failed" null [85]' ] || { echo "$output" >&3; false; }
  [ "$(sj '.discovery | length')" = 0 ]
}

@test "a terminal slice child with no PR in its output settles at once; a list read error leaves discovery open and the PR is recorded when seen" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .pr = null | .observed_pr = null
      | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice failed
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "failed"}'
  ghrm GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100"
  ghe GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" "gh: Bad Gateway (HTTP 502)"
  cyc
  [ "$(j .reason)" != unreachable ] || { echo "$output" >&3; false; }
  [ "$(sj '[.slices.S01.status, .slices.S01.observed_pr, (.discovery | length)] | map(tostring) | join(" ")')" = "failed null 1" ]
  rm -f "$T/gh/GET_repos_o_r_pulls_head_o_arb_ep-s01-a1_state_all_per_page_100.err"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[{"number": 83, "state": "closed", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '.slices.S01 | [.status, .observed_pr, .open_prs] | map(tojson) | join(" ")')" = '"failed" 83 []' ] || { echo "$output" >&3; false; }
  [ "$(sj '.discovery | length')" = 0 ]
}

@test "an open ambiguous fence has its branch's open PRs recorded, no child credited" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" --arg c "$C" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "ambiguous_child", holds_possible: true, open: true, child: null,
       children: [$c, "dddddddd-dddd-4ddd-8ddd-dddddddddddd"]}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "ambiguous_child")' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-s01-a1&state=all&per_page=100" '[{"number": 84, "state": "open", "head": {"ref": "arb/ep-s01-a1", "repo": {"full_name": "o/r"}}}]'
  cyc
  [ "$(sj '.fences[0] | [.open_prs, .pr, .child] | map(tojson) | join(" ")')" = '[84] null null' ] || { echo "$output $stderr" >&3; false; }
}

@test "a late child of an own-generation fence whose slice has since launched again goes to leftovers" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 2
                      | .launch = {slug: "ep-s01-a2", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker, (.child // "none")] | join(" ")')" = "blocked launch_stalled none" ]
  [ "$(sj '.leftovers | map("\(.generation) \(.slice) \(.child)") | join(",")')" = "1 S01 $C" ]
}

@test "S10: a retry waits, unconsumed, while admission holds an unbound reservation for the slice's launch token" {
  plans_merged; crash_after_w2
  jq '.slices.S01 |= (.status = "blocked" | .blocker = "reservation_orphaned")' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "blocked"}}' > "$ER/requests/rt1.json"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "rt1")] | length')" = 0 ]
  [ "$(sj '.slices.S01 | [.status, .attempt] | map(tostring) | join(" ")')" = "blocked 1" ]
}

@test "resolve_merge: a landing seen only on its check read is settled merged, and a later 404 does not lose it (slice)" {
  unresolved_slice
  cp "$T/gh/GET_repos_o_r_pulls_81.json" "$T/closed81"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cp "$T/gh/GET_repos_o_r_pulls_81.json" "$T/merged81"; cp "$T/closed81" "$T/gh/GET_repos_o_r_pulls_81.json"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm1.json"
  # GitHub shows the merge on the check read only; afterwards the PR is gone.
  echo 0 > "$T/n81"
  cat > "$T/ghhook" <<S
#!/bin/sh
[ "\$1 \$2" = "GET repos_o_r_pulls_81" ] || exit 0
n=\$(( \$(cat "$T/n81") + 1 )); echo "\$n" > "$T/n81"
if [ "\$n" -eq 2 ]; then cp "$T/merged81" "$T/gh/GET_repos_o_r_pulls_81.json"
elif [ "\$n" -gt 2 ]; then rm -f "$T/gh/GET_repos_o_r_pulls_81.json"; echo "gh: Not Found (HTTP 404)" > "$T/gh/GET_repos_o_r_pulls_81.err"; fi
exit 0
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(cat "$T/n81")" -ge 2 ]
  [ "$(sj '[.consumed[] | select(.id == "rm1") | .result] | join(",")')" = stale ] || { echo "$output" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
  cyc
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "resolve_merge: a landing seen only on its check read is settled merged (plans)" {
  sent_plans
  jq '.plans.merging.id = "m-00000000-0000-4000-8000-00000000000f"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(j .reason)" = plans_merge_unresolved ]
  cp "$T/gh/GET_repos_o_r_pulls_70.json" "$T/closed70"
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  cp "$T/gh/GET_repos_o_r_pulls_70.json" "$T/merged70"; cp "$T/closed70" "$T/gh/GET_repos_o_r_pulls_70.json"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"plans\", \"intent_id\": \"m-00000000-0000-4000-8000-00000000000f\", \"pr\": 70, \"head\": \"$PCOMMIT\", \"outcome\": \"not_merged\"}" > "$ER/requests/rp1.json"
  echo 0 > "$T/n70"
  cat > "$T/ghhook" <<S
#!/bin/sh
[ "\$1 \$2" = "GET repos_o_r_pulls_70" ] || exit 0
n=\$(( \$(cat "$T/n70") + 1 )); echo "\$n" > "$T/n70"
[ "\$n" -eq 2 ] && cp "$T/merged70" "$T/gh/GET_repos_o_r_pulls_70.json"
exit 0
S
  chmod +x "$T/ghhook"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "rp1") | .result] | join(",")')" = stale ] || { echo "$output" >&3; false; }
  [ "$(sj '.plans | [.status, .merge_commit] | join(" ")')" = "merged $PMERGE" ] || { echo "$output" >&3; false; }
  ! grep -q '^PUT' "$T/gh.log" || false
}

# fail_nth_get <pr> <n>: the n-th GET of pull <pr> from now answers HTTP 503.
fail_nth_get() {
  echo 0 > "$T/n$1"
  cat > "$T/ghhook" <<S
#!/bin/sh
[ "\$1 \$2" = "GET repos_o_r_pulls_$1" ] || exit 0
n=\$(( \$(cat "$T/n$1") + 1 )); echo "\$n" > "$T/n$1"
if [ "\$n" -eq $2 ]; then
  mv "$T/gh/GET_repos_o_r_pulls_$1.json" "$T/held$1"; echo "gh: Service Unavailable (HTTP 503)" > "$T/gh/GET_repos_o_r_pulls_$1.err"
elif [ -f "$T/held$1" ]; then
  mv "$T/held$1" "$T/gh/GET_repos_o_r_pulls_$1.json"; rm -f "$T/gh/GET_repos_o_r_pulls_$1.err"
fi
exit 0
S
  chmod +x "$T/ghhook"
}

@test "resolve_merge: a read error while checking it ends the cycle unreachable and leaves the request unconsumed (slice)" {
  unresolved_slice
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"S01\", \"intent_id\": \"m-00000000-0000-4000-8000-000000000001\", \"pr\": 81, \"head\": \"$HEADF\", \"outcome\": \"not_merged\"}" > "$ER/requests/rm1.json"
  fail_nth_get 81 2
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '[.consumed[] | select(.id == "rm1")] | length')" = 0 ]
  rm "$T/ghhook"; [ ! -f "$T/held81" ] || mv "$T/held81" "$T/gh/GET_repos_o_r_pulls_81.json"; rm -f "$T/gh/GET_repos_o_r_pulls_81.err"
  cyc
  [ "$(sj '[.consumed[] | select(.id == "rm1") | .result] | join(",")')" = applied ]
}

@test "resolve_merge: a read error while checking it ends the cycle unreachable and leaves the request unconsumed (plans)" {
  sent_plans
  jq '.plans.merging.id = "m-00000000-0000-4000-8000-00000000000f"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6; do cyc; done
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"plans\", \"intent_id\": \"m-00000000-0000-4000-8000-00000000000f\", \"pr\": 70, \"head\": \"$PCOMMIT\", \"outcome\": \"not_merged\"}" > "$ER/requests/rp1.json"
  fail_nth_get 70 2
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '[.consumed[] | select(.id == "rp1")] | length')" = 0 ]
  [ "$(sj '.plans.merging.sent')" = true ]
}

@test "the closed streak is consecutive: five closed reads, a read error, one closed read is not unresolved" {
  approved; cyc
  jq --arg h "$HEADF" '.slices.S01.merging = {id: "m-00000000-0000-4000-8000-000000000001", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_81.json"
  for i in 1 2 3 4 5; do cyc; done
  fail_nth_get 81 1
  cyc
  [ "$(j .reason)" = unreachable ]
  rm "$T/ghhook"; mv "$T/held81" "$T/gh/GET_repos_o_r_pulls_81.json"; rm -f "$T/gh/GET_repos_o_r_pulls_81.err"
  cyc
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none"), .merging.nonopen] | map(tostring) | join(" ")')" = "approved none 1" ]
}

@test "S2: maintenance raised after the cycle's last read of the launch, before admission: no hold is written" {
  plans_merged
  local real; real="$(command -v jq)"; mkdir -p "$T/jwrap"
  cat > "$T/jwrap/jq" <<S
#!/bin/sh
case "\$*" in *'.launch.token //'*) ;; *'| .launch.token'*) mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance" ;; esac
exec "$real" "\$@"
S
  chmod +x "$T/jwrap/jq"
  PATH="$T/jwrap:$PATH" cyc
  [ "$(j .reason)" = maintenance ]
  [ ! -s "$TR/arb-admission.json" ] || [ "$(jq '.reservations | length' "$TR/arb-admission.json")" = 0 ]
}

@test "a plans merge GitHub answers with one commit and shows with another keeps both" {
  plans_pr; green 70 "$PCOMMIT" arb/ep-plans-g1
  merge_ok 70 "$PMERGE"
  O=5555555555555555555555555555555555555555
  sed -i "s/\"$PMERGE\"/\"$O\"/" "$T/gh/PUT_repos_o_r_pulls_70_merge.after"
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
  [ "$(sj '.plans | [.merge_commit, .merge_answer] | join(" ")')" = "$O $PMERGE" ]
}

@test "two late children of an open fence: it stays open and records both" {
  plans_merged
  D=dddddddd-dddd-4ddd-8ddd-dddddddddddd
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 1)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice" "$D:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"; vars "$D" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(fence_of S01 '[.open, (.children | sort | join("+"))] | map(tostring) | join(" ")')" = "true $C+$D" ]
}

@test "ambiguous_child records every matching child in its fence" {
  plans_merged; launching
  D=dddddddd-dddd-4ddd-8ddd-dddddddddddd
  kids "$SELF" "$C:ARB-slice" "$D:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"; vars "$D" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(fence_of S01 '.children | sort | join("+")')" = "$C+$D" ]
}

@test "an older generation's late child with a PR: the PR is kept in the fence and in leftovers" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.fences = [{slice: "S01", generation: 0, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "fence_open")' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 91}}"
  cyc
  [ "$(fence_of S01 '[.child, .pr] | map(tostring) | join(" ")')" = "$C 91" ]
  [ "$(sj '.leftovers | map("\(.child) \(.pr)") | join(",")')" = "$C 91" ]
}

@test "R3: a retry in the same batch as a replan records the outgoing attempt's PR and child in leftovers" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "ci_failed" | .attempt = 1 | .pr = 81 | .child = $c)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "generation": 1, "slice": "S01", "expect": {"attempt": 1, "status": "ci_failed"}}' > "$ER/requests/a1.json"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/b1.json"
  cyc
  [ "$(sj '.slices.S01 | [.status, (.pr // "none")] | map(tostring) | join(" ")')" = "pending none" ]
  [ "$(sj '.leftovers | map("\(.generation) \(.slice) \(.status) \(.pr) \(.child) \(.reason)") | join(",")')" = "1 S01 ci_failed 81 $C retried" ]
}

@test "launch_stalled names the attempt, token, spawner and recovery step in ask" {
  plans_merged; launching
  jq '.slices.S01.launch.at = "2026-01-01T00:00:00Z"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(j '.ask[0] | [.slice, .kind, .attempt, .token, .spawner] | map(tostring) | join(" ")')" = "S01 launch_stalled 1 $TOK1 $SELF" ]
  [[ "$(j '.ask[0].step')" == *"close_fence"* ]]
  # The whole procedure (decisions 0022, 0023), never a shortcut.
  [ "$(j '.ask[0].reserved')" = true ]
  for w in "stalled-launch procedure" "terminal" "a paused spawner is not" "walker report" "instance_list by parent" "review hold first"; do
    [[ "$(j '.ask[0].step')" == *"$w"* ]] || { echo "missing: $w" >&3; false; }
  done
}

@test "a slice run, or its awaited review, paused on its own is named in ask; a replan stays pending" {
  plans_merged
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c
       | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  inst "$C" ARB-slice paused
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "running"}'
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j '.ask | map("\(.slice) \(.kind) \(.run)") | join(",")')" = "S01 paused $C" ]
  [ "$(sj '[.consumed[] | select(.id == "rp1")] | length')" = 0 ]
  # The awaited review paused, the slice waiting on it.
  inst "$C" ARB-slice waiting
  kids "$C" "$R:ARB-review"
  inst "$R" ARB-review paused
  cyc
  [ "$(j '.ask | map("\(.slice) \(.kind) \(.run)") | join(",")')" = "S01 paused $R" ]
}

@test "S9: the cycle refuses an approval route would refuse (a base_sha that is not a lowercase commit id), even with the plans merged" {
  plans_merged
  jq '.base_sha = "ABCDEF0123456789ABCDEF0123456789ABCDEF01"' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -eq 1 ]
  [[ "$stderr$output" == *"or is incomplete"* ]]
  cmp "$T/before" "$ER/state.json"
}


# --- review round 2 (DR-007/0008 state model) ---------------------------------------

@test "an owner merge landing between the reconcile read and the merge preflight is never pr_changed: nothing sent, settled from that read" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  # The reconcile read and the merge pass's read show it open; the
  # preflight's (the third) shows it merged.
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; cp "$T/gh/GET_repos_o_r_pulls_81.json" "$T/merged81"
  pr 81 "$HEADF" arb/ep-s01-a1 open
  printf '#!/bin/sh\nn=$(( $(cat "%s" 2>/dev/null || echo 0) + 1 )); echo "$n" > "%s"\n[ "$n" -lt 2 ] || cp "%s" "%s"\n' \
    "$T/n81" "$T/n81" "$T/merged81" "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/gh/GET_repos_o_r_pulls_81.after"
  chmod +x "$T/gh/GET_repos_o_r_pulls_81.after"
  anc "$SMERGE"
  cyc
  [ "$status" -eq 0 ]
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(sj '.slices.S01 | [.status, (.blocker // "none")] | join(" ")')" != "blocked pr_changed" ]
  # Settled from the preflight's own read: a later read error loses nothing.
  [ "$(sj '.slices.S01 | [.status, .owner_merge, .merge_commit] | map(tostring) | join(" ")')" = "merged true $SMERGE" ]
  rm -f "$T/gh/GET_repos_o_r_pulls_81.after"; ghrm GET repos/o/r/pulls/81
  cyc
  [ "$(sj '.slices.S01 | [.status, .owner_merge] | map(tostring) | join(" ")')" = "merged true" ]
}

@test "the plans PR landing between the reconcile read and the merge preflight is settled from that read" {
  plans_pr merged "$PMERGE"; cp "$T/gh/GET_repos_o_r_pulls_70.json" "$T/merged70"
  sent_plans; jq '.plans.merging = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  printf '#!/bin/sh\ncp "%s" "%s"\n' "$T/merged70" "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/gh/GET_repos_o_r_pulls_70.after"
  chmod +x "$T/gh/GET_repos_o_r_pulls_70.after"
  anc "$PMERGE"; scoped "$PMERGE"
  cyc
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(j '[.action, .reason] | join(" ")')" = "wait merge_reconcile" ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.plans | [.status, .owner_merge, .merge_commit] | map(tostring) | join(" ")')" = "merged true $PMERGE" ]
}

@test "the plans PR landing at another head, first seen by the merge preflight, is foreign" {
  plans_pr merged "$PMERGE"
  jq '.head.sha = "5555555555555555555555555555555555555555"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/merged70"
  sent_plans; jq '.plans.merging = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  printf '#!/bin/sh\ncp "%s" "%s"\n' "$T/merged70" "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/gh/GET_repos_o_r_pulls_70.after"
  chmod +x "$T/gh/GET_repos_o_r_pulls_70.after"
  anc "$PMERGE"; scoped "$PMERGE"
  cyc
  ! grep -q '^PUT' "$T/gh.log" || false
  [ "$(j .reason)" = plans_foreign_merge ] || { echo "$output $stderr" >&3; false; }
  [ "$(sj '.plans | [.blocker, .merge_commit] | join(" ")')" = "foreign_merge $PMERGE" ]
}

@test "a refused send whose follow-up read shows the PR merged is settled from that read" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; cp "$T/gh/GET_repos_o_r_pulls_81.json" "$T/merged81"
  pr 81 "$HEADF" arb/ep-s01-a1 open
  ghe PUT "repos/o/r/pulls/81/merge" "gh: Pull Request is not mergeable (HTTP 405)"
  printf '#!/bin/sh\ncp "%s" "%s"\n' "$T/merged81" "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/hook.cp"; chmod +x "$T/hook.cp"
  printf '#!/bin/sh\n[ "$1 $2" = "PUT repos_o_r_pulls_81_merge" ] && "%s"\nexit 0\n' "$T/hook.cp" > "$T/ghhook"; chmod +x "$T/ghhook"
  anc "$SMERGE"
  cyc
  rm -f "$T/ghhook"
  grep -q '^PUT' "$T/gh.log"
  [ "$(sj '.slices.S01 | [.status, (.merging // "none"), .merge_commit] | map(tostring) | join(" ")')" = "merged none $SMERGE" ] || { echo "$output $(sj .slices.S01)" >&3; false; }
  ghrm GET repos/o/r/pulls/81
  cyc
  [ "$(sj .slices.S01.status)" = merged ]
}

@test "a PR record without merged_at proves nothing: a read error, never open or merged" {
  approved
  cyc
  green 81 "$HEADF" arb/ep-s01-a1
  jq 'del(.merged_at)' "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/x"; ghj GET repos/o/r/pulls/81 "$(cat "$T/x")"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "wait unreachable" ] || { echo "$output" >&3; false; }
  ! grep -q '^PUT' "$T/gh.log" || false
}

@test "the PR a cancelled or failed child's finalize opened is recorded and carried into leftovers on retry" {
  plans_merged
  for row in cancelled:running failed:approved; do
    IFS=: read -r st oc <<< "$row"
    jq --arg c "$C" '.slices.S01 |= (.status = "running" | .attempt = 1 | .child = $c | .pr = null | .observed_pr = null
        | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", spawner: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", reserved: true, at: "2026-01-01T00:00:00Z"})' \
      "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
    inst "$C" ARB-slice "$st"
    vars "$C" "$(jq -nc --arg o "$oc" '{slug: "ep-s01-a1", outcome: $o, finalize: {pr_number: 81}}')"
    cyc
    [ "$(sj '.slices.S01 | [.status, .observed_pr] | map(tostring) | join(" ")')" = "failed 81" ] || { echo "$row $(sj .slices.S01)" >&3; false; }
  done
  # A bad number is never recorded.
  jq --arg c "$C" '.slices.S01 |= (.status = "running" | .child = $c | .observed_pr = null)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  vars "$C" '{"slug": "ep-s01-a1", "outcome": "running", "finalize": {"pr_number": 1000000000}}'
  cyc
  [ "$(sj '.slices.S01.observed_pr')" = null ]
  jq '.slices.S01.observed_pr = 81' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  jq -nc '{action: "retry", slice: "S01", generation: 1, expect: {attempt: 1, status: "failed"}}' > "$ER/requests/r1.json"
  cyc
  [ "$(sj '.leftovers | map("\(.slice) \(.pr) \(.reason)") | join(",")')" = "S01 81 retried" ]
  [ "$(sj '.slices.S01.observed_pr')" = null ]
}

@test "a plans PR merged at another head, with no merge intent, is foreign even in scope and on the branch" {
  plans_pr merged "$PMERGE"; anc "$PMERGE"
  jq '.head.sha = "5555555555555555555555555555555555555555"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/x"; ghj GET repos/o/r/pulls/70 "$(cat "$T/x")"
  cyc
  [ "$(j .reason)" = plans_foreign_merge ] || { echo "$output" >&3; false; }
  [ "$(sj '.plans | [.blocker, .merge_commit] | join(" ")')" = "foreign_merge $PMERGE" ]
}

@test "a foreign plans landing keeps the answer the recorded intent got, on every path" {
  sent_plans
  # As the send saves them: the answer and its SHA in one write.
  jq --arg m "$PMERGE" '.plans.merging.merged = $m | .plans.merging.answered = true' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  # Merged, but GitHub shows another head: not the approved commit.
  plans_pr merged 9999999999999999999999999999999999999999
  jq '.head.sha = "5555555555555555555555555555555555555555"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/x"; ghj GET repos/o/r/pulls/70 "$(cat "$T/x")"
  cyc
  [ "$(j .reason)" = plans_foreign_merge ]
  [ "$(sj '.plans | [.blocker, .merge_commit, .merge_answer, (.merging // "none")] | map(tostring) | join(" ")')" = "foreign_merge 9999999999999999999999999999999999999999 $PMERGE none" ]
  # Archived in merge_history (every approval keeps it): both SHAs and the intent's id.
  [ "$(sj '.merge_history | map("\(.generation) \(.target) \(.outcome) \(.merge_commit) \(.answered_sha) \(.answered) \(.id != null)") | join(",")')" = \
    "1 plans foreign_merge 9999999999999999999999999999999999999999 $PMERGE true true" ]
}

@test "a sibling's stalled launch stops the cycle only after sent merges are observed" {
  plans_merged
  jq --arg sp "$SELF" --arg h "$HEADF" '.slices.S01 |= (.status = "launching" | .attempt = 1
       | .launch = {slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-000000000001", spawner: $sp, at: "2026-01-01T00:00:00Z", reserved: true})
     | .slices.S02 |= (.status = "approved" | .attempt = 1 | .head = $h | .pr = 82 | .authorised_at = "2026-12-04T10:00:00Z"
       | .launch = {slug: "ep-s02-a1", token: "arb:00000000-0000-4000-8000-0000000000bb", spawner: $sp, at: "2026-01-01T00:00:00Z", reserved: true}
       | .merging = {id: "m-00000000-0000-4000-8000-0000000000f1", at: "2026-12-04T09:00:00Z", text: "x", head: $h, pr: 82, sent: true})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  pr 82 "$HEADF" arb/ep-s02-a1 open
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck launch_stalled" ]
  [ "$(sj '.slices.S02.merging.waits')" = 1 ]
}

@test "late children of carried fences are reconciled even when the plans PR stops the cycle" {
  plans_merged
  jq --arg t "$TOK1" --arg sp "$SELF" '.plans.status = "merge_abandoned"
     | .fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: true, at: "2026-01-01T00:00:00Z", blocker: "launch_stalled", holds_possible: true, open: true, child: null}]
     | .slices.S01 |= (.status = "blocked" | .blocker = "launch_stalled" | .attempt = 1
                      | .launch = {slug: "ep-s01-a1", token: $t, spawner: $sp, reserved: true, at: "2026-01-01T00:00:00Z"})' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(j .reason)" = plans_merge_abandoned ]
  [ "$(sj '.fences[0] | [.open, .child] | map(tostring) | join(" ")')" = "false $C" ]
}

@test "a launch record whose directory sync failed is never reserved until it is durable (W1 before W2)" {
  plans_merged
  cat > "$T/stubs/sync" <<S
#!/bin/sh
case "\$1" in "$ER") exit 1 ;; esac
exec $SYNC "\$@"
S
  chmod +x "$T/stubs/sync"
  cyc
  [ "$status" -ne 0 ]
  [ "$(sj '.slices.S01 | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching false" ]
  # The same spawner, the sync still failing: nothing reaches admission.
  kids "$SELF"
  cyc
  [ "$status" -ne 0 ]
  [[ "$stderr" == *"not known durable; nothing reserved"* ]]
  [ ! -e "$TR/arb-admission.json" ] || [ "$(jq -r '.reservations | length' "$TR/arb-admission.json")" = 0 ]
  rm "$T/stubs/sync"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.slug)" = ep-s01-a1 ]
}

@test "the next attempt passes the prefix's high-water mark (an attempt number is never reused)" {
  plans_merged
  jq '.attempts = {"ep-s01-a": 3}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(j .action)" = start ]
  [ "$(j .start.inputs.slug)" = ep-s01-a4 ]
  [ "$(sj '[.slices.S01.attempt, .attempts["ep-s01-a"]] | map(tostring) | join(" ")')" = "4 4" ]
}

@test "a prefix high-water mark of 99 exhausts the slice's attempts" {
  plans_merged
  jq '.attempts = {"ep-s01-a": 99}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$(sj '[.slices.S01.status, .slices.S01.blocker] | join(" ")')" = "blocked attempts_exhausted" ]
  [ ! -e "$TR/arb-admission.json" ] || [ "$(jq -r '.reservations | length' "$TR/arb-admission.json")" = 0 ]
}

@test "a landing first seen by the merge pass's read is adopted before its checks: never ci_failed (replan pending)" {
  approved
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cp "$T/gh/GET_repos_o_r_pulls_81.json" "$T/merged81.json"
  pr 81 "$HEADF" arb/ep-s01-a1 open
  green 81 "$HEADF" arb/ep-s01-a1 failure
  # The owner merges right after 2e's read.
  printf '#!/bin/sh\ncp "%s" "%s"\nrm -f "$0"\n' "$T/merged81.json" "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/gh/GET_repos_o_r_pulls_81.after"
  chmod +x "$T/gh/GET_repos_o_r_pulls_81.after"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp.json"
  cyc
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
}

@test "a cycle that ends at the superseded-plans close restarts every sent slice merge's streak (six consecutive observations)" {
  approved
  cyc
  [ "$(sj .slices.S01.status)" = approved ]
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  jq --arg h "$HEADF" '.generation = 2 | .approval = "plans/g2.json"
     | .slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x", waits: 5}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 73, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/73" '{}'
  pr 73 "$PCOMMIT" arb/ep-plans-g1 open
  cyc
  [ "$(j .reason)" = superseded_plans_closed ]
  [ "$(sj '[.slices.S01.merging.waits, .slices.S01.merging.nonopen] | map(tostring) | join(" ")')" = "0 0" ]
  # The next cycle sees the PR open once: one observation, never six.
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" '[]'
  cyc
  [ "$(sj '.slices.S01.merging.waits')" = 1 ]
  [ "$(sj '.slices.S01.merging.sent')" = true ]
}

@test "a carried fence closes by its close_fence request even while the current plans stop the cycle (plans_merge_abandoned)" {
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  jq --arg t "$TOK1" --arg sp "$SELF" '.generation = 2 | .approval = "plans/g2.json"
     | .plans = {number: 70, head: "2222222222222222222222222222222222222222", status: "merge_abandoned"}
     | .fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: $t, spawner: $sp,
       reserved: false, at: "2026-01-01T00:00:00Z", blocker: "reservation_orphaned", holds_possible: true, open: true, child: null}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  mkdir -p "$ER/requests"
  echo "{\"action\": \"close_fence\", \"generation\": 1, \"slice\": \"S01\", \"attempt\": 1, \"token\": \"$TOK1\"}" > "$ER/requests/f1.json"
  cyc
  [ "$(j .reason)" = plans_merge_abandoned ]
  [ "$(fence_of S01 '[.open, .closed_by] | map(tostring) | join(" ")')" = "false f1" ]
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | join(",")')" = "f1=applied" ]
  # Never applied twice.
  cyc
  [ "$(sj '.consumed | length')" = 1 ]
}

@test "an ambiguous launch keeps the PRs its children already report, each with its child (R3)" {
  plans_merged; launching
  D=dddddddd-dddd-4ddd-8ddd-dddddddddddd
  kids "$SELF" "$C:ARB-slice" "$D:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 81}}"
  vars "$D" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 1000000000}}"
  cyc
  [ "$(sj '.slices.S01.blocker')" = ambiguous_child ]
  [ "$(fence_of S01 '.prs' | jq -c .)" = "[{\"child\":\"$C\",\"pr\":81}]" ]
}

@test "a late child reporting an out-of-range PR number closes its fence with no PR; the state stays valid" {
  plans_merged; launching
  jq '.slices.S01.launch.at = "2026-01-01T00:00:00Z"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(sj .slices.S01.blocker)" = launch_stalled ]
  kids "$SELF" "$C:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"outcome\": \"running\", \"finalize\": {\"pr_number\": 1000000000}}"
  inst "$C" ARB-slice running
  cyc
  [ "$status" -eq 0 ]
  [ "$(fence_of S01 '[.open, .child, .pr] | map(tostring) | join(" ")')" = "false $C null" ]
}

@test "S9: the unreachable count saturates at the stuck threshold, so a read error never writes a count route refuses" {
  jq '.unreachable = 999999' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghe GET "repos/o/r/git/ref/heads/$EBR" "gh: Server Error (HTTP 502)"
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj .unreachable)" = 6 ]
  jq '.unreachable = 1000000' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"unreachable is not valid"* ]]
  cmp "$T/before" "$ER/state.json"
}

@test "S2: the flag raised while the start result is being built: the result is maintenance, never start" {
  plans_merged
  kids "$SELF"
  mkdir -p "$HOME/.arbitron"
  cat > "$T/stubs/jq" <<S
#!/bin/sh
case "\$*" in *"--slurpfile s "*"start.json"*) : > "$HOME/.arbitron/maintenance" ;; esac
exec $(readlink -f "$T/bin/jq") "\$@"
S
  chmod +x "$T/stubs/jq"
  cyc
  [ "$(j .action)" = wait ]; [ "$(j .reason)" = maintenance ]
  [ "$(j '.start // "none"')" = none ]
}

@test "an open fence that later finds two children keeps the PRs they report (R3)" {
  plans_merged; launching
  jq '.slices.S01.launch.at = "2026-01-01T00:00:00Z"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  kids "$SELF"
  cyc
  [ "$(sj .slices.S01.blocker)" = launch_stalled ]
  D=dddddddd-dddd-4ddd-8ddd-dddddddddddd
  kids "$SELF" "$C:ARB-slice" "$D:ARB-slice"
  vars "$C" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\", \"finalize\": {\"pr_number\": 81}}"
  vars "$D" "{\"slug\": \"ep-s01-a1\", \"arb_launch\": \"$TOK1\"}"
  cyc
  [ "$(fence_of S01 .open)" = true ]
  [ "$(fence_of S01 '.prs' | jq -c .)" = "[{\"child\":\"$C\",\"pr\":81}]" ]
}

@test "a foreign landing first seen in 2e (no merge sent) keeps its evidence in merge_history" {
  approved
  pr 81 "$HEADF" arb/ep-s01-a1 merged 9999999999999999999999999999999999999999; anc 9999999999999999999999999999999999999999 behind
  cyc
  [ "$(sj '.slices.S01 | [.status, .blocker, .foreign.merge_commit] | join(" ")')" = "blocked foreign_merge 9999999999999999999999999999999999999999" ]
  [ "$(sj '.merge_history | map("\(.target) \(.outcome) \(.merge_commit)") | join(",")')" = "S01 foreign_merge 9999999999999999999999999999999999999999" ]
}

# --- PR #85 review round 4

@test "a slice named maintenance starts: its start is printed, never read as the maintenance exit" {
  jq '.slices[0].id = "maintenance" | .slices[1].depends_on = ["maintenance"]' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  jq '.slices = {maintenance: .slices.S01, S02: .slices.S02}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plans_merged
  cyc
  [ "$(j '[.action, .reason, .start.slice] | join(" ")')" = "start maintenance maintenance" ] || { echo "$output" >&3; false; }
  [ "$(j .start.inputs.slug)" = ep-s01-a1 ]
  [ "$(sj '.slices.maintenance | [.status, .launch.reserved] | map(tostring) | join(" ")')" = "launching true" ]
}

@test "S9: a plans directory that is a link to valid approvals is refused: nothing starts, the state is unchanged" {
  plans_merged
  mv "$ER/plans" "$T/plans-real"; ln -s "$T/plans-real" "$ER/plans"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -ne 0 ] || { echo "$output" >&3; false; }
  cmp -s "$ER/state.json" "$T/before"
}

@test "S9: an approval that is a link to a valid approval is refused: nothing starts, the state is unchanged" {
  plans_merged
  mv "$ER/plans/g1.json" "$T/g1-real.json"; ln -s "$T/g1-real.json" "$ER/plans/g1.json"
  cp "$ER/state.json" "$T/before"
  cyc
  [ "$status" -ne 0 ]
  cmp -s "$ER/state.json" "$T/before"
}

@test "the launch's time is read as W1 is written, not at cycle entry (the stall runs from the launch)" {
  plans_merged
  # A clock that reads 10:00 for the cycle's entry reads and 10:05 after.
  mkdir -p "$T/clk"; echo 0 > "$T/clkn"; real="$(command -v date)"
  cat > "$T/clk/date" <<S
#!/bin/sh
n=\$(( \$(cat "$T/clkn") + 1 )); echo "\$n" > "$T/clkn"
case "\$*" in *-d*|*--date*) exec "$real" "\$@" ;; esac
if [ "\$n" -le 2 ]; then t=2026-12-04T10:00:00Z; else t=2026-12-04T10:05:00Z; fi
case "\$*" in *%s*) exec "$real" -u -d "\$t" +%s ;; *) echo "\$t" ;; esac
S
  chmod +x "$T/clk/date"
  PATH="$T/clk:$PATH" cyc
  [ "$(j .action)" = start ] || { echo "$output" >&3; false; }
  [ "$(sj .slices.S01.launch.at)" = 2026-12-04T10:05:00Z ]
}

@test "a slice named unreachable starts: the start resets the read-error count, as any committing result does" {
  jq '.slices[0].id = "unreachable" | .slices[1].depends_on = ["unreachable"]' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  jq '.slices = {unreachable: .slices.S01, S02: .slices.S02} | .unreachable = 3' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plans_merged
  cyc
  [ "$(j '[.action, .reason, .start.slice] | join(" ")')" = "start unreachable unreachable" ] || { echo "$output" >&3; false; }
  [ "$(sj .unreachable)" = 0 ]
}

@test "the last slice landing between the two PR reads, with a replan pending: stuck replan_pending, never done" {
  approved
  jq '.slices.S02 |= (.status = "merged" | .merge_commit = "5555555555555555555555555555555555555555")' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cp "$T/gh/GET_repos_o_r_pulls_81.json" "$T/merged81.json"
  pr 81 "$HEADF" arb/ep-s01-a1 open
  green 81 "$HEADF" arb/ep-s01-a1
  printf '#!/bin/sh\ncp "%s" "%s"\nrm -f "$0"\n' "$T/merged81.json" "$T/gh/GET_repos_o_r_pulls_81.json" > "$T/gh/GET_repos_o_r_pulls_81.after"
  chmod +x "$T/gh/GET_repos_o_r_pulls_81.after"
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp.json"
  cyc
  [ "$(sj '.slices.S01 | [.status, .merge_commit] | join(" ")')" = "merged $SMERGE" ]
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck replan_pending" ] || { echo "$output" >&3; false; }
  [ "$(sj '.consumed | length')" = 0 ]
}

@test "maintenance raised during a successful superseded-plans close: the sent slice merge's streak is already restarted" {
  approved
  cyc
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  jq --arg h "$HEADF" '.generation = 2 | .approval = "plans/g2.json"
     | .slices.S01.merging = {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T09:00:00Z", head: $h, pr: 81, sent: true, text: "x", waits: 5}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" "$(jq -nc --arg b "$EBR" '[
    {number: 73, state: "open", head: {ref: "arb/ep-plans-g1", repo: {full_name: "o/r"}}, base: {ref: $b}}]')"
  ghj PATCH "repos/o/r/pulls/73" '{}'
  printf '#!/bin/sh\nmkdir -p "%s/.arbitron"; : > "%s/.arbitron/maintenance"\n' "$HOME" "$HOME" > "$T/gh/PATCH_repos_o_r_pulls_73.after"
  chmod +x "$T/gh/PATCH_repos_o_r_pulls_73.after"
  pr 73 "$PCOMMIT" arb/ep-plans-g1 open
  cyc
  # The close happened (nothing more to commit, so the result says so).
  [ "$(j .reason)" = superseded_plans_closed ]
  [ "$(sj '[.slices.S01.merging.waits, .slices.S01.merging.nonopen] | map(tostring) | join(" ")')" = "0 0" ]
  rm -f "$HOME/.arbitron/maintenance"
  ghj GET "repos/o/r/pulls?head=o:arb/ep-plans-g1&state=open&per_page=100" '[]'
  cyc
  [ "$(sj '.slices.S01.merging.waits')" = 1 ]
  [ "$(sj '.slices.S01.merging.sent')" = true ]
}

@test "an unresolved plans intent stays unresolved after a read error: its resolve_merge applies on the next verified read" {
  sent_plans
  jq '.plans.merging.id = "m-00000000-0000-4000-8000-00000000000f"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6; do cyc; done
  [ "$(j .reason)" = plans_merge_unresolved ]
  [ "$(sj .plans.merging.unsettled)" = unresolved ]
  mkdir -p "$ER/requests"
  echo "{\"action\": \"resolve_merge\", \"generation\": 1, \"target\": \"plans\", \"intent_id\": \"m-00000000-0000-4000-8000-00000000000f\", \"pr\": 70, \"head\": \"$PCOMMIT\", \"outcome\": \"not_merged\"}" > "$ER/requests/rp1.json"
  fail_nth_get 70 2
  cyc
  [ "$(j .reason)" = unreachable ]
  rm "$T/ghhook"; mv "$T/held70" "$T/gh/GET_repos_o_r_pulls_70.json"; rm -f "$T/gh/GET_repos_o_r_pulls_70.err"
  # The closed streak restarted at one, but the disposition holds.
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck plans_merge_abandoned" ] || { echo "$output" >&3; false; }
  [ "$(sj '[.consumed[] | select(.id == "rp1") | .result] | join(",")')" = applied ]
}

@test "an unresolved plans intent with no request stays stuck unresolved while the closed streak rebuilds" {
  sent_plans
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  for i in 1 2 3 4 5 6; do cyc; done
  fail_nth_get 70 1
  cyc
  [ "$(j .reason)" = unreachable ]
  rm "$T/ghhook"; mv "$T/held70" "$T/gh/GET_repos_o_r_pulls_70.json"; rm -f "$T/gh/GET_repos_o_r_pulls_70.err"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck plans_merge_unresolved" ]
  [ "$(sj .plans.merging.nonopen)" = 1 ]
}

@test "the observation counters saturate at six: the highest accepted values still give their results" {
  sent_plans
  jq '.plans.merging.nonopen = 999999' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  jq '.state = "closed"' "$T/gh/GET_repos_o_r_pulls_70.json" > "$T/p" && mv "$T/p" "$T/gh/GET_repos_o_r_pulls_70.json"
  cyc
  [ "$status" -eq 0 ]
  [ "$(j .reason)" = plans_merge_unresolved ]
  [ "$(sj .plans.merging.nonopen)" = 6 ]
  sent_plans
  jq '.plans.merging.waits = 999999 | .plans.merging.answered = true | .plans.merging.merged = "9999999999999999999999999999999999999999"' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  cyc
  [ "$status" -eq 0 ]
  [ "$(j .reason)" = plans_merge_unconfirmed ]
  [ "$(sj .plans.merging.waits)" = 6 ]
}

@test "a merged slice record without a merge commit is inconclusive: the answer is kept and the next read settles it" {
  approved; cyc
  green 81 "$HEADF" arb/ep-s01-a1
  ghj PUT "repos/o/r/pulls/81/merge" "$(jq -nc --arg s "$SMERGE" '{merged: true, sha: $s}')"
  cat > "$T/gh/PUT_repos_o_r_pulls_81_merge.after" <<S
#!/bin/sh
f="$T/gh/GET_repos_o_r_pulls_81.json"
jq '.state = "closed" | .merged_at = "2026-12-04T11:00:00Z" | .merge_commit_sha = null' "\$f" > "\$f.new" && mv "\$f.new" "\$f"
S
  chmod +x "$T/gh/PUT_repos_o_r_pulls_81_merge.after"
  # Immediate verification.
  cyc
  [ "$(j .reason)" = unreachable ] || { echo "$output" >&3; false; }
  [ "$(sj '.slices.S01 | [.status, .merging.merged, (.foreign // "none")] | map(tostring) | join(" ")')" = "approved $SMERGE none" ]
  # Reconciliation from the recorded intent, still without a merge commit.
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01 | [.status, .merging.merged, (.foreign // "none")] | map(tostring) | join(" ")')" = "approved $SMERGE none" ]
  # GitHub then shows the answered commit on the epic branch: merged, the dispatcher's.
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .merge_commit, .owner_merge] | map(tostring) | join(" ")')" = "merged $SMERGE false" ]
  [ "$(grep -c '^PUT' "$T/gh.log")" = 1 ]
}

@test "a slice landing first seen without a merge commit (no intent) is inconclusive, never foreign" {
  approved; cyc
  [ "$(sj .slices.S01.status)" = approved ]
  pr 81 "$HEADF" arb/ep-s01-a1 merged
  cyc
  [ "$(j .reason)" = unreachable ]
  [ "$(sj '.slices.S01 | [.status, (.foreign // "none"), (.blocker // "none")] | map(tostring) | join(" ")')" = "approved none none" ]
  pr 81 "$HEADF" arb/ep-s01-a1 merged "$SMERGE"; anc "$SMERGE"
  cyc
  [ "$(sj '.slices.S01 | [.status, .merge_commit, .owner_merge] | map(tostring) | join(" ")')" = "merged $SMERGE true" ]
}

@test "S9: a committed state without its identity, or whose slices are not the approval's, is refused before any side effect" {
  plans_merged
  cp "$ER/state.json" "$T/good"
  for f in 'del(.identity)' '.identity = null' '.identity.repo = "https://github.com/fork/r.git"' '.slices = {}' '.slices = {S01: .slices.S01}' \
           '.slices.S03 = .slices.S02'; do
    jq "$f" "$T/good" > "$ER/state.json"
    jq '.slices |= map_values(.status = "merged" | .merge_commit = "5555555555555555555555555555555555555555")' "$ER/state.json" > "$T/s" &&
      { [ "$f" = '.slices = {}' ] || mv "$T/s" "$ER/state.json"; }
    : > "$T/gh.log"
    cyc
    [ "$status" -eq 1 ] || { echo "$f: $output" >&3; false; }
    [[ "$stderr" == *"does not match its approval"* ]]
    ! grep -q '^PUT\|^POST\|^PATCH' "$T/gh.log" || false
  done
}

@test "a replan whose generation is not an integer literal (1e0) holds nothing and is left for route, which consumes it invalid" {
  plans_merged
  mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1e0}' > "$ER/requests/rp1.json"
  cyc
  [ "$(j .action)" = start ] || { echo "$output" >&3; false; }
  [ "$(sj '.consumed | length')" = 0 ]
}

@test "a retry whose action ends in a newline is consumed invalid: the attempt is unchanged" {
  approved
  jq '.slices.S01 |= (.status = "failed" | .attempt = 1)' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry\n", "slice": "S01", "generation": 1, "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r1.json"
  echo '{"action": "retry", "slice": "S01\n", "generation": 1, "expect": {"attempt": 1, "status": "failed"}}' > "$ER/requests/r2.json"
  cyc
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | sort | join(",")')" = "r1=invalid,r2=invalid" ] || { echo "$output" >&3; false; }
  [ "$(sj '.slices.S01 | "\(.status) \(.attempt)"')" = "failed 1" ]
}

@test "requests of an earlier generation are consumed stale even while the plans stop the cycle (plans_merge_abandoned)" {
  jq '.generation = 2' "$ER/plans/g1.json" > "$ER/plans/g2.json"
  jq '.generation = 2 | .approval = "plans/g2.json"
      | .plans = {number: 70, head: "2222222222222222222222222222222222222222", status: "merge_abandoned"}' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  mkdir -p "$ER/requests"
  echo '{"action": "retry", "slice": "S01", "generation": 1, "expect": {"attempt": 0, "status": "failed"}}' > "$ER/requests/r1.json"
  echo '{"action": "resolve_merge", "generation": 1, "target": "plans", "intent_id": "m-00000000-0000-4000-8000-00000000000f", "pr": 70, "head": "x", "outcome": "not_merged"}' > "$ER/requests/r2.json"
  # This generation's retry waits for its reconciliation step.
  echo '{"action": "retry", "slice": "S01", "generation": 2, "expect": {"attempt": 0, "status": "failed"}}' > "$ER/requests/r3.json"
  cyc
  [ "$(j '[.action, .reason] | join(" ")')" = "stuck plans_merge_abandoned" ]
  [ "$(sj '[.consumed[] | "\(.id)=\(.result)"] | sort | join(",")')" = "r1=stale,r2=stale" ]
}
