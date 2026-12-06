#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# epic-publish.sh --plans: ARB-epic's Stage 4 (docs/designs/2026-12-03-arb-epic.md).
# A real bare origin holds the epic branch epic/x at BASE; the work clone
# commits the plans; epic-plans.sh checks them and epic-dispatch.sh --approve
# records generation 1. gh is a stub: "pr list" prints $T/gh-list.json,
# "pr create" prints a PR URL. The trusted scanner blocks BLOCKME.
setup() {
  arb_setup
  mkdir -p "$T/home"
  export HOME="$T/home"
  export ARB_TRUSTED_ROOT="$T/trusted"
  mkrepo "$T/seed"
  mkdir -p "$T/seed/domain/thing"
  printf 'package thing\n\ntype Existing struct{}\n' > "$T/seed/domain/thing/thing.go"
  git -C "$T/seed" add -A && git -C "$T/seed" commit -q -m base
  git -C "$T/seed" branch epic/x
  git clone -q --bare "$T/seed" "$T/origin.git"
  ORIGIN="file://$T/origin.git"
  WS="$T/ws"
  WORK="$WS/work"
  mkdir -p "$WS"
  git clone -q -b epic/x "$T/origin.git" "$WORK"
  BASE="$(git -C "$WORK" rev-parse HEAD)"
  git -C "$WORK" checkout -q -b arb/ep-kickoff
  EPIC=ep
  D="$WORK/docs/slices/$EPIC"
  mkdir -p "$D"
  plan S01 '[]' Registry
  plan S02 '[S01]' Dispatcher
  index S01 S02
  commit kickoff
  TARGET=epic/x
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  mkdir -p "$ARB_TRUSTED_ROOT/bin"
  cat > "$ARB_TRUSTED_ROOT/bin/redaction-check.sh" <<'SCAN'
#!/bin/bash
echo "$*" >> "${SCAN_LOG:?}"
[ -z "${SCAN_RC:-}" ] || exit "$SCAN_RC"
if [ "$2" = --diff ]; then
  if git log -p --format=%B "$3..$5" | grep -q BLOCKME; then echo "commit: denylist" >&2; exit 1; fi
  exit 0
fi
if grep -q BLOCKME; then echo "text: denylist" >&2; exit 1; fi
exit 0
SCAN
  export SCAN_LOG="$T/scan.log"
  echo '[]' > "$T/gh-list.json"
  export GH_CREATE_RC=0 GH_LIST_RC=0
  stub gh '
case "$1 $2" in
  "pr list") [ "$GH_LIST_RC" = 0 ] || exit "$GH_LIST_RC"; cat "'"$T"'/gh-list.json" ;;
  "pr create") [ "$GH_CREATE_RC" = 0 ] || exit "$GH_CREATE_RC"; echo "https://example.com/o/r/pull/42" ;;
  "pr view") if [ -f "'"$T"'/gh-view.json" ]; then cat "'"$T"'/gh-view.json"; else
      jq -nc --arg h "$PUB_HEAD" --arg b "$PUB_BRANCH" "{number: 42, state: \"OPEN\", headRefOid: \$h, headRefName: \$b,
        baseRefName: \"epic/x\", isCrossRepository: false}"; fi ;;
  *) exit 9 ;;
esac'
  export PATH="$T/stubs:$PATH"
}

plan() {
  local test="Test$3_Root"
  {
    printf -- '---\nslice: %s\ndepends_on: %s\nroot_test: adapter/runner:%s\nentry_point: %s\n' "$1" "$2" "$test" "$3"
    printf 'scope_paths: [adapter/runner/, docs/slices/%s/%s.md]\nproduces: [%s]\nconsumes: []\n---\n\n# Slice %s\n\n' "$EPIC" "$1" "$3" "$1"
    printf '## Task 1: build it\n- [ ] write adapter/runner:%s driving %s\n- [ ] make it pass\n' "$test" "$3"
    [ -z "${4:-}" ] || printf '%s\n' "$4"
  } > "$D/$1.md"
}
index() { jq -nc --arg e "$EPIC" '{epic: $e, slices: $ARGS.positional}' --args "$@" > "$D/index.json"; }
commit() { git -C "$WORK" add -A; git -C "$WORK" commit -q -m "$1"; HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"; }

init_obj() {
  jq -nc --arg w "$WORK" --arg ws "$WS" --arg b "$BASE" --arg t "${INIT_TARGET:-$TARGET}" --arg run "${RUN_ID:-run-0001}" \
    --arg r "$ORIGIN" \
    '{work_dir:$w, workspace:$ws, base_sha:$b, target:$t, branch:"arb/ep-kickoff", run_id:$run, repo_url:$r}'
}

# approved: the plan check and the approval of HEAD as generation ${GENX:-1}.
approved() {
  run_lib epic-plans.sh "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')" --init-key init --epic "$EPIC" \
    --epic-scope 'adapter/' --final-target main
  [ "$status" -eq 0 ]
  [ "$(j .verdict)" = pass ] || { echo "$output" >&3; false; }
  local chk="$output"
  run_lib epic-dispatch.sh "$(jq -nc --argjson i "$(init_obj)" --argjson c "$chk" \
      --argjson g "${GENX:-1}" '{init: $i, route: {generation: $g}, check: $c, verdict: {verdict: "approve", must_fix_count: 0, must_fix: []}}')" \
    --approve --init-key init --epic "$EPIC" --generation-key route.generation --check-key check \
    --verdict-key verdict --judge-family gpt
  [ "$status" -eq 0 ] || { echo "$stderr" >&3; false; }
}

# approved_unchecked: an approval made with the plan check's history rule
# (trust.sh arb_plans_history) switched off, as by a check that predates it
# or a tampered one: publication applies the same rule again, as a backstop.
approved_unchecked() {
  local keep="$LIB"
  rm -rf "$T/lib-pre"; cp -r "$LIB" "$T/lib-pre"
  sed -i 's|^_rc=0; _why="$(arb_plans_history tg |_rc=0; _why="$(: |' "$T/lib-pre/epic-plans.sh"
  grep -q '_why="$(: ' "$T/lib-pre/epic-plans.sh"
  LIB="$T/lib-pre"; approved; LIB="$keep"
}

publish() { fill_launch "$ARB_TRUSTED_ROOT/epics/ep/state.json"; export PUB_HEAD="$HEAD_SHA" PUB_BRANCH="arb/ep-plans-g${GENX:-1}"
  run_lib epic-publish.sh "$(jq -nc --argjson i "$(init_obj)" '{init: $i}')" --plans --init-key init --epic "$EPIC" "$@"; }

origin_ref() { git -C "$T/origin.git" rev-parse --verify -q "refs/heads/$1" || true; }
# pr_list <state> [head] [base] [cross] [branch]: one PR from the plans branch.
pr_list() { jq -nc --arg h "${2:-$HEAD_SHA}" --arg s "$1" --arg b "${3:-epic/x}" --argjson x "${4:-false}" \
  --arg br "${5:-arb/ep-plans-g1}" \
  '[{number: 42, url: "https://example.com/o/r/pull/42", state: $s, headRefOid: $h, baseRefName: $b,
     headRefName: $br, isCrossRepository: $x}]' > "$T/gh-list.json"; }
stopped() { [ "$status" -eq 0 ] && [ "$(j .published)" = false ] && [ "$(j .stop)" = "$1" ] ||
  { echo "status=$status out=$output err=$stderr" >&3; false; }; }

# --- success ---------------------------------------------------------------

@test "publishes the approved commit to arb/<epic>-plans-g1 and opens the PR into the epic branch" {
  approved
  publish
  [ "$status" -eq 0 ]
  [ "$(j .published)" = true ] || { echo "OUT=$output ERR=$stderr" >&3; false; }
  [ "$(j .action)" = created ]
  [ "$(j .generation)" = 1 ]
  [ "$(j .commit)" = "$HEAD_SHA" ]
  [ "$(j .branch)" = arb/ep-plans-g1 ]
  [ "$(j .pr_number)" = 42 ]
  [ "$(j .pr_state)" = open ]
  [ "$(origin_ref arb/ep-plans-g1)" = "$HEAD_SHA" ]
  calls gh | grep -q -- "pr create --repo $ORIGIN --base epic/x --head arb/ep-plans-g1"
}

@test "plans whose merge was abandoned are never published again: no push, no create" {
  approved
  f="$ARB_TRUSTED_ROOT/epics/ep/state.json"
  jq '.plans = {number: 42, head: "'"$HEAD_SHA"'", status: "merge_abandoned"}' "$f" > "$T/s" && mv "$T/s" "$f"
  publish
  stopped plans_merge_abandoned
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create' || false
}

@test "S9: an approval that is a link to a valid approval is refused before anything is published" {
  approved
  d="$ARB_TRUSTED_ROOT/epics/ep/plans"
  mv "$d/g1.json" "$T/g1-real.json"; ln -s "$T/g1-real.json" "$d/g1.json"
  publish
  [ "$status" -ne 0 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create' || false
}

@test "S9: a plans directory that is a link to valid approvals is refused before anything is published" {
  approved
  d="$ARB_TRUSTED_ROOT/epics/ep/plans"
  mv "$d" "$T/plans-real"; ln -s "$T/plans-real" "$d"
  publish
  [ "$status" -ne 0 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create' || false
}

@test "the remote is the trigger's repo_url; the work tree's remotes play no part" {
  approved
  git -C "$WORK" remote set-url origin "file://$T/elsewhere.git"
  publish
  [ "$status" -eq 0 ]
  [ "$(origin_ref arb/ep-plans-g1)" = "$HEAD_SHA" ]
}

@test "the publish needs no checkout" {
  approved
  rm -rf "$WORK"
  publish
  [ "$status" -eq 0 ]
  [ "$(origin_ref arb/ep-plans-g1)" = "$HEAD_SHA" ]
}

@test "a retry adopts the branch and the open PR at the approved commit: no push, no create" {
  approved
  publish
  pr_list OPEN
  : > "$T/stub.log"
  publish
  [ "$status" -eq 0 ]
  [ "$(j .action)" = adopted ]
  [ "$(j .pr_number)" = 42 ]
  [ "$(j .pr_state)" = open ]
  ! calls gh | grep -q 'pr create'
}

@test "a branch pushed before a stop is adopted and the PR is then created" {
  approved
  git -C "$T/origin.git" update-ref refs/heads/arb/ep-plans-g1 "$HEAD_SHA" 2>/dev/null ||
    git -C "$WORK" push -q "$T/origin.git" "$HEAD_SHA:refs/heads/arb/ep-plans-g1"
  publish
  [ "$status" -eq 0 ]
  [ "$(j .action)" = created ]
  calls gh | grep -q 'pr create'
}

@test "a PR already merged at the approved commit is reported merged, nothing redone" {
  approved
  pr_list MERGED
  publish
  [ "$status" -eq 0 ]
  [ "$(j .pr_state)" = merged ]
  [ "$(j .action)" = adopted ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create'
}

@test "a plans PR merged normally (the epic branch moved, the branch deleted) is adopted" {
  approved
  git -C "$T/seed" fetch -q "$T/origin.git" epic/x
  git -C "$T/seed" checkout -q epic/x
  git -C "$T/seed" fetch -q "$WORK" "$HEAD_SHA"
  git -C "$T/seed" merge -q --no-ff --no-edit "$HEAD_SHA"
  git -C "$T/seed" push -q "$T/origin.git" epic/x
  pr_list MERGED
  publish
  [ "$status" -eq 0 ]
  [ "$(j .action)" = adopted ]
  [ "$(j .pr_state)" = merged ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "fork PRs from a same-named branch never count" {
  approved
  pr_list OPEN "$HEAD_SHA" epic/x true
  publish
  [ "$status" -eq 0 ]
  [ "$(j .action)" = created ]
  pr_list CLOSED "$BASE" epic/x true
  git -C "$T/origin.git" update-ref -d refs/heads/arb/ep-plans-g1
  publish
  [ "$status" -eq 0 ]
  [ "$(j .action)" = created ]
}

@test "generation 2 publishes on its own branch and ignores the old generation's PR" {
  approved
  publish
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  plan S02 '[S01]' Dispatcher 'Revised.'
  commit revised
  GENX=2 approved
  pr_list CLOSED "$BASE" epic/x false arb/ep-plans-g1
  GENX=2 publish
  [ "$status" -eq 0 ]
  [ "$(j .generation)" = 2 ]
  [ "$(j .branch)" = arb/ep-plans-g2 ]
  [ "$(origin_ref arb/ep-plans-g2)" = "$HEAD_SHA" ]
  [ "$(origin_ref arb/ep-plans-g1)" != "$HEAD_SHA" ]
}

# --- stops -------------------------------------------------------------------

@test "a changed PR is plans_pr_changed even after the epic branch moved" {
  approved
  git -C "$T/seed" checkout -q epic/x
  commit_file "$T/seed" other.txt moved
  git -C "$T/seed" push -q "$T/origin.git" epic/x
  pr_list CLOSED
  publish
  stopped plans_pr_changed
}

@test "a branch another writer creates at an ancestor meanwhile is never fast-forwarded" {
  approved
  mkdir -p "$T/wrap"
  printf '#!/bin/sh
case "$*" in *" push "*) [ -e "%s/raced" ] || { : > "%s/raced"; "%s" -C "%s" update-ref refs/heads/arb/ep-plans-g1 %s; } ;; esac
exec "%s" "$@"
' \
    "$T" "$T" "$(command -v git)" "$T/origin.git" "$BASE" "$(command -v git)" > "$T/wrap/git"
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  stopped branch_conflict
  [ "$(origin_ref arb/ep-plans-g1)" = "$BASE" ]
  ! calls gh | grep -q 'pr create'
}

@test "a plans branch moved after the push stops before the PR call" {
  approved
  mkdir -p "$T/wrap"
  cat > "$T/wrap/git" <<W
#!/bin/sh
case "\$*" in *" ls-remote "*refs/heads/arb/ep-plans-g1*)
  n=\$(cat "$T/n" 2>/dev/null || echo 0); n=\$((n+1)); echo \$n > "$T/n"
  if [ "\$n" = 2 ]; then
    "$(command -v git)" -C "$T/origin.git" rev-parse --verify -q refs/heads/arb/ep-plans-g1 > "$T/seen"
    "$(command -v git)" -C "$T/origin.git" update-ref refs/heads/arb/ep-plans-g1 $BASE
  fi ;;
esac
exec "$(command -v git)" "\$@"
W
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  stopped branch_conflict
  [ "$(cat "$T/seen")" = "$HEAD_SHA" ]
  ! calls gh | grep -q 'pr create'
}

@test "a scanner error is a failure, not a redaction stop" {
  approved
  SCAN_RC=2 publish
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"could not scan"* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

# subtree_commit <name>: a commit on HEAD whose docs/slices/ep/ also holds an
# empty subtree <name> (plumbing: no work tree can hold an empty directory).
subtree_commit() {
  local e ep sl docs root
  e="$(git -C "$WORK" hash-object -t tree -w /dev/null)"
  ep="$( { git -C "$WORK" ls-tree HEAD:docs/slices/ep; printf '040000 tree %s\t%s\n' "$e" "$1"; } | git -C "$WORK" mktree)"
  sl="$( { git -C "$WORK" ls-tree HEAD:docs/slices | grep -v "	ep$"; printf '040000 tree %s\tep\n' "$ep"; } | git -C "$WORK" mktree)"
  docs="$( { git -C "$WORK" ls-tree HEAD:docs | grep -v "	slices$"; printf '040000 tree %s\tslices\n' "$sl"; } | git -C "$WORK" mktree)"
  root="$( { git -C "$WORK" ls-tree HEAD | grep -v "	docs$"; printf '040000 tree %s\tdocs\n' "$docs"; } | git -C "$WORK" mktree)"
  git -C "$WORK" update-ref refs/heads/arb/ep-kickoff "$(git -C "$WORK" commit-tree "$root" -p HEAD -m "subtree $1")"
}

@test "a denylisted empty subtree added under the plans dir and removed again is plans_scope" {
  subtree_commit AcmeSecretProj
  git -C "$WORK" update-ref refs/heads/arb/ep-kickoff \
    "$(git -C "$WORK" commit-tree "$(git -C "$WORK" rev-parse 'HEAD~1^{tree}')" -p HEAD -m "drop the subtree")"
  git -C "$WORK" reset -q --hard
  HEAD_SHA="$(git -C "$WORK" rev-parse HEAD)"
  approved_unchecked
  publish
  stopped plans_scope
  [[ "$output$stderr" != *AcmeSecretProj* ]]
}

@test "the plans dir replaced by a file for one commit is plans_scope" {
  git -C "$WORK" rm -q -r docs/slices/ep
  mkdir -p "$WORK/docs/slices"
  printf 'x\n' > "$WORK/docs/slices/ep"
  commit blobbed
  rm "$WORK/docs/slices/ep"
  git -C "$WORK" checkout -q HEAD~1 -- docs/slices/ep
  commit restored
  approved_unchecked
  publish
  stopped plans_scope
}

@test "an open plans PR is not adopted once the epic branch moved" {
  approved
  publish
  pr_list OPEN
  git -C "$T/seed" checkout -q epic/x
  commit_file "$T/seed" other.txt moved
  git -C "$T/seed" push -q "$T/origin.git" epic/x
  publish
  stopped plans_base_moved
}

@test "maintenance raised by the last remote read defers before the PR call" {
  approved
  mkdir -p "$T/wrap" "$HOME/.arbitron"
  cat > "$T/wrap/git" <<W
#!/bin/sh
case "\$*" in *" ls-remote "*refs/heads/arb/ep-plans-g1*)
  n=\$(cat "$T/n" 2>/dev/null || echo 0); n=\$((n+1)); echo \$n > "$T/n"
  if [ "\$n" = 2 ]; then
    "$(command -v git)" -C "$T/origin.git" rev-parse --verify -q refs/heads/arb/ep-plans-g1 > "$T/seen"
    : > "$HOME/.arbitron/maintenance"
  fi ;;
esac
exec "$(command -v git)" "\$@"
W
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  [ "$status" -eq 3 ]
  [ "$(cat "$T/seen")" = "$HEAD_SHA" ]
  ! calls gh | grep -q 'pr create'
}

@test "a broken pin ref is a failure, not pin_mismatch" {
  approved
  git -C "$ER/repo" pack-refs --all 2>/dev/null || true
  mkdir -p "$ER/repo/refs/arb/plans"
  echo garbage > "$ER/repo/refs/arb/plans/g1"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a plan blob that cannot be read is a failure, not plan_hash_mismatch" {
  approved
  R="$ER/repo"
  for pk in "$R"/objects/pack/*.pack; do
    [ -e "$pk" ] || continue
    mv "$pk" "$T/p.pack"; rm -f "${pk%.pack}".*
    git -C "$R" unpack-objects -q < "$T/p.pack"
  done
  B="$(git -C "$R" rev-parse "$HEAD_SHA:docs/slices/ep/S02.md")"
  chmod 000 "$R/objects/${B:0:2}/${B:2}"
  publish
  chmod 644 "$R/objects/${B:0:2}/${B:2}"
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "a state.json holding more than one JSON value is a failure" {
  approved
  { printf '1\n'; jq -c '.approval = null' "$ER/state.json"; } > "$T/s" && mv "$T/s" "$ER/state.json"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an out-of-scope raw mode change, restored before the approved tip, is plans_scope" {
  R="$(git -C "$WORK" rev-parse 'HEAD^{tree}')"
  BAD="$(git -C "$WORK" cat-file tree "$R" | perl -0777 -pe 's/100644 go\.mod\0/100664 go.mod\0/ or die' |
    git -C "$WORK" hash-object -t tree -w --literally --stdin)"
  C1="$(git -C "$WORK" commit-tree "$BAD" -p HEAD -m oddmode)"
  C2="$(git -C "$WORK" commit-tree "$R" -p "$C1" -m restore)"
  git -C "$WORK" update-ref refs/heads/arb/ep-kickoff "$C2"
  git -C "$WORK" reset -q --hard
  HEAD_SHA="$C2"
  approved
  publish
  stopped plans_scope
}

@test "an open PR at the approved commit is adopted only after the same checks" {
  mkdir -p "$WORK/.github/workflows"
  printf 'on: push\n' > "$WORK/.github/workflows/x.yml"
  commit sneak
  rm -rf "$WORK/.github"
  commit unsneak
  approved_unchecked
  pr_list OPEN
  publish
  stopped plans_scope
}

@test "a merged PR is adopted even when the epic branch can no longer be fetched" {
  approved
  pr_list MERGED
  git -C "$T/origin.git" update-ref -d refs/heads/epic/x
  publish
  [ "$status" -eq 0 ]
  [ "$(j .pr_state)" = merged ]
}

@test "the push never follows tags, and a push-only URL rewrite refuses" {
  approved
  git -C "$ER/repo" tag -a -m t v-arb "$HEAD_SHA"
  printf '[push]\n\tfollowTags = true\n' > "$T/gc"
  GIT_CONFIG_GLOBAL="$T/gc" publish
  [ "$status" -eq 0 ]
  [ -z "$(git -C "$T/origin.git" tag)" ]
  git clone -q --bare "$T/origin.git" "$T/other.git"
  git -C "$T/origin.git" update-ref -d refs/heads/arb/ep-plans-g1
  git -C "$T/other.git" update-ref -d refs/heads/arb/ep-plans-g1 2>/dev/null || true
  echo '[]' > "$T/gh-list.json"
  printf '[url "file://%s/other.git"]\n\tpushInsteadOf = %s\n' "$T" "$ORIGIN" > "$T/gc"
  GIT_CONFIG_GLOBAL="$T/gc" publish
  [ "$status" -eq 1 ]
  [[ "$stderr" == *pushInsteadOf* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  [ -z "$(git -C "$T/other.git" rev-parse --verify -q refs/heads/arb/ep-plans-g1 || true)" ]
}

@test "the fetch never starts git's automatic maintenance" {
  approved
  mkdir -p "$T/wrap"
  printf '#!/bin/sh\necho "$*" >> "%s/git.log"\nexec "%s" "$@"\n' "$T" "$(command -v git)" > "$T/wrap/git"
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  [ "$status" -eq 0 ]
  grep ' fetch ' "$T/git.log" | grep -q -- '--no-auto-maintenance'
  ! grep ' fetch ' "$T/git.log" | grep -v -q -- '--no-auto-maintenance'
}

@test "an insteadOf rewrite of repo_url refuses before any network operation" {
  approved
  git clone -q --bare "$T/origin.git" "$T/other.git"
  printf '[url "file://%s/other.git"]\n\tinsteadOf = %s\n' "$T" "$ORIGIN" > "$T/gc"
  : > "$T/stub.log"
  GIT_CONFIG_GLOBAL="$T/gc" publish
  [ "$status" -eq 1 ]
  [[ "$stderr" == *insteadOf* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  [ -z "$(git -C "$T/other.git" rev-parse --verify -q refs/heads/arb/ep-plans-g1 || true)" ]
  [ -z "$(calls gh)" ]
}

@test "a remote named repo_url with another pushurl refuses before any network operation" {
  approved
  git clone -q --bare "$T/origin.git" "$T/other.git"
  printf '[remote "%s"]\n\turl = %s\n\tpushurl = file://%s/other.git\n' "$ORIGIN" "$ORIGIN" "$T" > "$T/gc"
  : > "$T/stub.log"
  GIT_CONFIG_GLOBAL="$T/gc" publish
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"remote is configured"* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  [ -z "$(git -C "$T/other.git" rev-parse --verify -q refs/heads/arb/ep-plans-g1 || true)" ]
  [ -z "$(calls gh)" ]
}

@test "a strict object check that cannot run is a failure, not plans_scope" {
  approved
  mkdir -p "$T/wrap"
  printf '#!/bin/sh\ncase "$*" in *index-pack*) echo "fatal: unable to write: No space left on device" >&2; exit 128 ;; esac\nexec "%s" "$@"\n' \
    "$(command -v git)" > "$T/wrap/git"
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "a state.lock that cannot be opened is a failure (exit 1), not bad input" {
  approved
  mv "$ER/state.lock" "$T/lk" 2>/dev/null || true
  mkdir "$ER/state.lock"
  : > "$T/stub.log"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ -z "$(calls gh)" ]
}

@test "a state.json that is a directory or a dangling symlink is a failure, not no_approval" {
  approved
  rm "$ER/state.json"
  mkdir "$ER/state.json"
  : > "$T/stub.log"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ -z "$(calls gh)" ]
  rmdir "$ER/state.json"
  ln -s "$T/nowhere" "$ER/state.json"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an epic state path that is not a directory is a failure, not no_approval" {
  rm -rf "$ER"
  mkdir -p "$(dirname "$ER")"
  : > "$ER"
  : > "$T/stub.log"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
  [ -z "$(calls gh)" ]
}

@test "a PR gh opened at another head is plans_pr_changed" {
  approved
  jq -nc --arg h "$BASE" '{number: 42, state: "OPEN", headRefOid: $h, headRefName: "arb/ep-plans-g1",
    baseRefName: "epic/x", isCrossRepository: false}' > "$T/gh-view.json"
  publish
  stopped plans_pr_changed
}

@test "an empty subtree added outside the plans dir is plans_scope" {
  E="$(git -C "$WORK" hash-object -t tree -w /dev/null)"
  NT="$( { git -C "$WORK" ls-tree HEAD; printf '040000 tree %s	zz
' "$E"; } | git -C "$WORK" mktree)"
  NC="$(git -C "$WORK" commit-tree "$NT" -p HEAD -m empty-subtree)"
  git -C "$WORK" update-ref refs/heads/arb/ep-kickoff "$NC"
  HEAD_SHA="$NC"
  approved_unchecked
  publish
  stopped plans_scope
}

@test "a nested path inside the plans dir, made and removed, is plans_scope" {
  mkdir -p "$D/sub"
  printf 'x
' > "$D/sub/x.md"
  commit nested
  rm -rf "$D/sub"
  commit unnested
  approved_unchecked
  publish
  stopped plans_scope
}

@test "an out-of-scope path name is never printed" {
  mkdir -p "$WORK/AcmeSecretProj"
  printf 'x
' > "$WORK/AcmeSecretProj/x.txt"
  commit secretpath
  approved_unchecked
  publish
  stopped plans_scope
  [[ "$output$stderr" != *AcmeSecretProj* ]]
}

@test "the installed redaction check blocks denylisted plans: nothing pushed, no PR" {
  cp "$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh" "$ARB_TRUSTED_ROOT/bin/redaction-check.sh"
  printf 'AcmeSecretProj\n' > "$T/deny"; export ARB_REDACT_DENYLIST="$T/deny"
  plan S02 '[S01]' Dispatcher 'Ported from AcmeSecretProj.'
  commit denied
  approved
  publish
  stopped redaction
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create'
}



@test "a closed, moved or retargeted plans PR is plans_pr_changed" {
  approved
  for c in "CLOSED $HEAD_SHA epic/x" "OPEN $BASE epic/x" "MERGED $BASE epic/x" "OPEN $HEAD_SHA main"; do
    # shellcheck disable=SC2086
    pr_list $c
    : > "$T/stub.log"
    publish
    stopped plans_pr_changed
    ! calls gh | grep -q 'pr create' || false
  done
}

@test "a branch at another commit is branch_conflict, never forced" {
  approved
  git -C "$WORK" push -q "$T/origin.git" "$BASE:refs/heads/arb/ep-plans-g1"
  publish
  stopped branch_conflict
  [ "$(origin_ref arb/ep-plans-g1)" = "$BASE" ]
  ! calls gh | grep -q 'pr create'
}

@test "no approval yet is no_approval" {
  publish
  stopped no_approval
  approved
  jq '.generation = 2 | .approval = null' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  publish
  stopped no_approval
}

@test "a pin that does not hold the approved commit is pin_mismatch" {
  approved
  git -C "$ER/repo" update-ref refs/arb/plans/g1 "$BASE" 2>/dev/null ||
    { git -C "$ER/repo" fetch -q "$WORK" "+$BASE:refs/arb/plans/g1"; }
  publish
  stopped pin_mismatch
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "a plan whose bytes do not match the approval is plan_hash_mismatch" {
  approved
  jq '.slices[1].plan_sha256 = ("0" * 64)' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  publish
  stopped plan_hash_mismatch
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "an approval naming a file outside the epic's plans fails the shared approval check, even with its true hash" {
  approved
  jq --arg h "$(git -C "$WORK" show HEAD:go.mod | sha256sum | cut -d' ' -f1)" \
    '.slices[1].file = "go.mod" | .slices[1].plan_sha256 = $h' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  publish
  [ "$status" -eq 1 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "an epic branch fast-forwarded into the plans range is plans_base_moved" {
  plan S02 '[S01]' Dispatcher 'More.'
  commit second
  approved
  git -C "$WORK" push -q "$T/origin.git" "HEAD~1:refs/heads/epic/x"
  publish
  stopped plans_base_moved
}

@test "an approval whose commit adds nothing to the epic branch is plans_scope" {
  approved
  git -C "$WORK" push -q "$T/origin.git" "$HEAD_SHA:refs/heads/epic/x"
  jq --arg h "$HEAD_SHA" '.base_sha = $h' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  publish
  stopped plans_scope
}

@test "an approved commit that touches anything outside docs/slices/<epic>/ is plans_scope" {
  mkdir -p "$WORK/adapter/runner"
  printf 'package runner\n' > "$WORK/adapter/runner/x.go"
  commit extra
  approved_unchecked
  publish
  stopped plans_scope
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "a change outside the plans dir made and reverted in the range is still plans_scope" {
  mkdir -p "$WORK/.github/workflows"
  printf 'on: push\n' > "$WORK/.github/workflows/x.yml"
  commit sneak
  rm -rf "$WORK/.github"
  commit unsneak
  approved_unchecked
  publish
  stopped plans_scope
}

@test "a merge commit in the range is plans_scope" {
  git -C "$WORK" checkout -q -b side "$BASE"
  mkdir -p "$D"
  printf 'side\n' > "$D/notes.txt"
  git -C "$WORK" add -A && git -C "$WORK" commit -q -m side
  git -C "$WORK" checkout -q arb/ep-kickoff
  git -C "$WORK" merge -q --no-edit side
  git -C "$WORK" rm -q "docs/slices/ep/notes.txt"
  commit merged
  approved_unchecked
  publish
  stopped plans_scope
}

@test "an epic branch that moved since the plans were cut is plans_base_moved" {
  approved
  git -C "$T/seed" checkout -q epic/x
  commit_file "$T/seed" other.txt moved
  git -C "$T/seed" push -q "$T/origin.git" epic/x
  publish
  stopped plans_base_moved
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "a trigger whose target is not the approved epic branch is epic_branch_mismatch" {
  approved
  git -C "$T/seed" push -q "$T/origin.git" "$BASE:refs/heads/epic/y"
  INIT_TARGET=epic/y publish
  stopped epic_branch_mismatch
}

@test "the redaction check flagging the plans is redaction: nothing pushed, no PR" {
  plan S02 '[S01]' Dispatcher 'Note: BLOCKME.'
  commit kickoff2
  approved
  publish
  stopped redaction
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create'
}

@test "the trusted scanner is the one that runs, and a missing one refuses" {
  approved
  publish
  grep -q -- '--diff' "$SCAN_LOG"
  grep -q -- '--stdin pr-text' "$SCAN_LOG"
  grep -q -- '--stdin ref' "$SCAN_LOG"
  rm "$ARB_TRUSTED_ROOT/bin/redaction-check.sh"
  git -C "$T/origin.git" update-ref -d refs/heads/arb/ep-plans-g1
  echo '[]' > "$T/gh-list.json"
  publish
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"no redaction check"* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "the installed redaction check passes clean plans" {
  cp "$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh" "$ARB_TRUSTED_ROOT/bin/redaction-check.sh"
  printf 'AcmeSecretProj\n' > "$T/deny"; export ARB_REDACT_DENYLIST="$T/deny"
  approved
  publish
  [ "$status" -eq 0 ] || { echo "$output $stderr" >&3; false; }
  [ "$(j .published)" = true ] || { echo "OUT=$output ERR=$stderr" >&3; false; }
}

# --- maintenance, lock, failures ----------------------------------------------

@test "while the maintenance flag exists it defers, touching nothing" {
  approved
  mkdir -p "$HOME/.arbitron"
  : > "$HOME/.arbitron/maintenance"
  publish
  [ "$status" -eq 3 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  [ -z "$(calls gh)" ]
}

@test "maintenance appearing during the push defers before the PR call; a retry creates it" {
  approved
  mkdir -p "$T/wrap" "$HOME/.arbitron"
  printf '#!/bin/sh\ncase "$*" in *" push "*) : > "%s" ;; esac\nexec "%s" "$@"\n' \
    "$HOME/.arbitron/maintenance" "$(command -v git)" > "$T/wrap/git"
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  [ "$status" -eq 3 ]
  [ "$(origin_ref arb/ep-plans-g1)" = "$HEAD_SHA" ]
  ! calls gh | grep -q 'pr create' || false
  rm "$HOME/.arbitron/maintenance"
  publish
  [ "$status" -eq 0 ]
  [ "$(j .action)" = created ]
}

@test "maintenance appearing before the push defers with nothing pushed" {
  approved
  mkdir -p "$T/wrap" "$HOME/.arbitron"
  printf '#!/bin/sh\ncase "$*" in *" ls-remote "*refs/heads/arb/ep-plans-g1*) : > "%s"; : > "%s" ;; esac\nexec "%s" "$@"\n' \
    "$T/reached" "$HOME/.arbitron/maintenance" "$(command -v git)" > "$T/wrap/git"
  chmod +x "$T/wrap/git"
  PATH="$T/wrap:$PATH" publish
  [ "$status" -eq 3 ]
  [ -e "$T/reached" ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "maintenance raised during the lock wait defers with nothing published" {
  approved
  mkdir -p "$HOME/.arbitron"
  ( flock 8; : > "$T/held"; sleep 1; : > "$HOME/.arbitron/maintenance"; sleep 4 ) 8>"$ER/state.lock" &
  while [ ! -e "$T/held" ]; do sleep 0.1; done
  ARB_STATE_LOCK_WAIT=2 publish
  wait
  [ "$status" -eq 3 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  [ -z "$(calls gh)" ]
}

@test "a git lockfile left by a hard stop is cleared under the lock" {
  approved
  mkdir -p "$ER/repo/refs/arb"
  : > "$ER/repo/refs/arb/epic-tip.lock"
  publish
  [ "$status" -eq 0 ]
  [ ! -e "$ER/repo/refs/arb/epic-tip.lock" ]
}

@test "a malformed state.json is a failure, never no_approval" {
  approved
  printf 'not json' > "$ER/state.json"
  publish
  [ "$status" -eq 1 ]
  [ -z "$output" ]
}

@test "an epic branch missing from repo_url is a failure with nothing pushed" {
  approved
  git -C "$T/origin.git" update-ref -d refs/heads/epic/x
  publish
  [ "$status" -eq 1 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create'
}

@test "a held state lock is epic_busy" {
  approved
  exec 8>"$ER/state.lock"
  flock 8
  ARB_STATE_LOCK_WAIT=1 publish
  exec 8>&-
  [ "$status" -eq 1 ]
  [[ "$stderr" == *epic_busy* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "gh failing is a failure (exit 1), never a stop" {
  approved
  GH_LIST_RC=1 publish
  [ "$status" -eq 1 ]
  GH_CREATE_RC=1 publish
  [ "$status" -eq 1 ]
}

@test "flags are required, given once, and well formed" {
  S="$(jq -nc --argjson i "$(init_obj)" '{init: $i}')"
  for args in "--init-key init --epic ep" "--plans --epic ep" "--plans --init-key init" \
              "--plans --init-key init --epic EP" "--plans --plans --init-key init --epic ep" \
              "--plans --init-key init --epic ep --bogus"; do
    # shellcheck disable=SC2086
    run_lib epic-publish.sh "$S" $args
    [ "$status" -eq 2 ]
    [ -z "$output" ]
  done
}

@test "a replan pending for the approved generation stops publication (replan_pending); a stale or consumed one does not" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"; mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  publish
  stopped replan_pending
  [ "$(origin_ref arb/ep-plans-g1)" = "" ]
  echo '{"action": "replan", "generation": 7}' > "$ER/requests/rp1.json"
  publish
  [ "$(j .published)" = true ]
}


@test "a replan request whose file name holds a newline does not stop publication" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"; mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/$(printf 'rp1\nBAD!')".json
  publish
  [ "$(j .published)" = true ]
}


@test "S8: a replan queued after publication read its requests, before the push, is for the next run: the branch is pushed" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  real="$(command -v git)"; mkdir -p "$T/wrap"
  printf '#!/bin/sh\nfor a; do case "$a" in ls-remote) mkdir -p "%s/requests"; echo "{\\"action\\": \\"replan\\", \\"generation\\": 1}" > "%s/requests/late1.json" ;; esac; done\nexec %s "$@"\n' "$ER" "$ER" "$real" > "$T/wrap/git"
  chmod +x "$T/wrap/git"; PATH="$T/wrap:$PATH"
  publish
  [ "$status" -eq 0 ]
  [ -n "$(origin_ref arb/ep-plans-g1)" ]
  [ -f "$ER/requests/late1.json" ]
}

# maint_on_scan <n> <dir>: a jq wrapper in <dir> that raises the maintenance
# flag on the n-th replan scan of a request (the filter naming
# .expect.generation), and runs the real jq.
maint_on_scan() {
  local real; real="$(command -v jq)"; mkdir -p "$2"
  cat > "$2/jq" <<S
#!/bin/sh
case "\$*" in *'action == "replan"'*)
  n=\$(( \$(cat "$T/scan.n" 2>/dev/null || echo 0) + 1 )); echo "\$n" > "$T/scan.n"
  [ "\$n" -ne $1 ] || { mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"; } ;;
esac
exec "$real" "\$@"
S
  chmod +x "$2/jq"
}

@test "maintenance raised during the replan scan before the push: nothing pushed" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"; mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 9}' > "$ER/requests/other1.json"
  maint_on_scan 1 "$T/wrap"; PATH="$T/wrap:$PATH"
  publish
  [ "$status" -eq 3 ]
  [ "$(origin_ref arb/ep-plans-g1)" = "" ]
}

# git_on_push <script>: a git wrapper that runs <script> after a push.
git_on_push() {
  local real; real="$(command -v git)"; mkdir -p "$T/gwrap"
  printf '%s\n' "$1" > "$T/gwrap.hook"
  cat > "$T/gwrap/git" <<S
#!/bin/sh
"$real" "\$@"; rc=\$?
case "\$*" in *" push "*) sh "$T/gwrap.hook" ;; esac
exit \$rc
S
  chmod +x "$T/gwrap/git"
}

@test "maintenance raised after the push, before the PR call: no PR created" {
  approved
  git_on_push 'mkdir -p "$HOME/.arbitron"; : > "$HOME/.arbitron/maintenance"'
  PATH="$T/gwrap:$PATH" publish
  [ "$status" -eq 3 ]
  [ -n "$(origin_ref arb/ep-plans-g1)" ]
  ! calls gh | grep -q 'pr create' || false
}

@test "S8: the requests are read once; a replan written after the push is for the next run, and the PR is created" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"; mkdir -p "$ER/requests"
  git_on_push "printf '{\"action\": \"replan\", \"generation\": 1}\\n' > '$ER/requests/late1.json'"
  PATH="$T/gwrap:$PATH" publish
  [ "$status" -eq 0 ]
  [ -f "$ER/requests/late1.json" ]
  calls gh | grep -q 'pr create'
}

@test "a replan pending once the plans PR exists: publication adopts it (no new write), so the cycle can reconcile" {
  approved
  publish
  [ "$(j .published)" = true ]
  ER="$ARB_TRUSTED_ROOT/epics/ep"; mkdir -p "$ER/requests"
  echo '{"action": "replan", "generation": 1}' > "$ER/requests/rp1.json"
  pr_list OPEN
  publish
  [ "$(j .published)" = true ] || { echo "$output" >&3; false; }
  [ "$(j .action)" = adopted ]
}


@test "a plans merge sent and unresolved: publication hands over to the cycle, whatever the PR now is" {
  approved
  publish
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  jq '.plans = {status: "open", pr: 42, merging: {id: "m-00000000-0000-4000-8000-0000000000f0", at: "2026-12-04T10:00:00Z", text: "x", pr: 42, head: "x", sent: true}}' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  pr_list CLOSED
  publish
  [ "$(j .published)" = true ] || { echo "$output" >&3; false; }
  [ "$(j .action)" = merge_sent ]
  [ "$(j .pr_number)" = 42 ]
}


@test "identity: an approval for another repository is never published" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  jq '.repo = "https://example.com/fork/r.git"' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  publish
  [ "$status" -ne 0 ] || [ "$(j .published)" = false ]
  [ "$(origin_ref arb/ep-plans-g1)" = "" ]
}

@test "S9: publication refuses a state the shared validator refuses (a fence without its spawner), pushing nothing" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  jq '.fences = [{slice: "S01", generation: 1, attempt: 1, slug: "ep-s01-a1", token: "arb:00000000-0000-4000-8000-0000000000aa", reserved: false, open: true, child: null, at: "2026-01-01T00:00:00Z"}]' \
    "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  publish
  [ "$status" -eq 1 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "S9: publication refuses an approval route would refuse (a base_sha that is not a lowercase commit id)" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  jq '.base_sha = "ABCDEF0123456789ABCDEF0123456789ABCDEF01"' "$ER/plans/g1.json" > "$T/g" && mv "$T/g" "$ER/plans/g1.json"
  publish
  [ "$status" -eq 1 ]
  [[ "$stderr$output" == *"or is incomplete"* ]]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "S9: publication refuses a state with a duplicate key, as route and the cycle do, pushing nothing" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  sed 's/^{/{"generation": 1, /' "$ER/state.json" > "$T/s" && mv "$T/s" "$ER/state.json"
  ! python3 -c 'import json,sys; json.load(open(sys.argv[1]), object_pairs_hook=lambda p: (_ for _ in ()).throw(ValueError()) if len(p) != len(dict(p)) else dict(p))' "$ER/state.json" 2>/dev/null
  publish
  [ "$status" -eq 1 ]
  [ -z "$(origin_ref arb/ep-plans-g1)" ]
}

@test "S9: a committed state without its identity, or whose slices are not the approval's, is a failure; nothing published" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"
  cp "$ER/state.json" "$T/good"
  for f in 'del(.identity)' '.slices = {}' '.slices.S99 = {status: "pending", attempt: 0}'; do
    jq "$f" "$T/good" > "$ER/state.json"
    publish
    [ "$status" -ne 0 ] || { echo "$f: $output" >&3; false; }
    [ "$(origin_ref arb/ep-plans-g1)" = "" ]
  done
}

@test "a replan whose generation is not an integer literal (1e0, 1.0) does not stop publication, as route and the cycle read it" {
  approved
  ER="$ARB_TRUSTED_ROOT/epics/ep"; mkdir -p "$ER/requests"
  for g in 1e0 1.0; do
    printf '{"action": "replan", "generation": %s}\n' "$g" > "$ER/requests/rp1.json"
    publish
    [ "$(j .published)" = true ] || { echo "$g: $output $stderr" >&3; false; }
  done
}
