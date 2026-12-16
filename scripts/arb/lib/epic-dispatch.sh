#!/bin/sh
# epic-dispatch.sh: ARB-epic's dispatcher, the only writer of an epic's
# state.json (docs/designs/2026-12-03-arb-epic.md, "State").
#
#   epic-dispatch.sh --critic-pack --init-key <key> --epic <slug> --check-key <key>
#   epic-dispatch.sh --route --init-key <key> --epic <slug>
#   epic-dispatch.sh --cycle --init-key <key> --epic <slug> --max-in-flight <3-6>
#                    --merges <owner|auto>
#   epic-dispatch.sh --approve --init-key <key> --epic <slug> \
#                    --generation-key <key> --check-key <key> \
#                    --verdict-key <key> --judge-family <f>
#
# --route (a run's first step): under the state lock, applies any pending
# replan request (REPLAN, at the mode's code), then prints {generation,
# approved, commit (when approved)}: the open generation (1 with no
# state.json, else state.json's generation) and whether it is approved. The
# workflow passes this output as --approve's --generation-key, so an approval
# is only ever made for the generation the run routed on. It writes only to
# apply a replan (one atomic replacement of state.json, the request id in
# consumed); with one to apply under maintenance it defers (exit 3). It
# applies --approve's state checks and, for a committed generation, --cycle's
# approval checks with the epic branch bound to this run's target, and
# refuses a symlink anywhere on the epic's path.
#
# --cycle (Stage 5): one dispatcher cycle; epic-cycle.sh, sourced, has its
# contract. The rest of this header is about --approve and --critic-pack.
#
# --critic-pack (before Stage 3): the critic's input; it writes nothing and so
# runs under maintenance too. The plans exactly as
# the plan check read them: each plan's blob is read from the run's trusted
# repo (replacement objects off; a checkout's refs/replace, grafts and
# alternates are never consulted there), checked against the record's blob
# id and SHA-256 and against <commit>:<file>, and printed as
# {commit, plans: [{id, file, plan_sha256, text}]}. The critic's prompt embeds
# this output; it never reads plans from the checkout, where the same commit
# id could show other bytes. Over 512 KiB is a failure (exit 1). Read-only.
#
# --approve (Stage 3): records the critic's approval of a commit the plan
# check passed, as the epic's open plans generation g<n>:
#   1. The commit is pinned in the epic's trusted repo,
#      <trusted root>/epics/<epic>/repo, as refs/arb/plans/g<n>. It is
#      fetched from the run's trusted repo (<trusted root>/repos/<run_id>),
#      where epic-plans.sh's fetch put it; the work tree is never read, so a
#      missing or broken checkout cannot block an approval.
#   2. The approval, plans/g<n>.json: the commit, the run, base, epic branch
#      (init.target), epic scope, final target, the judge's family, and the
#      check record's slices (plan hashes, dependencies, contract flags,
#      statuses, halts).
#   3. state.json is replaced atomically, pointing at that approval. This is
#      the single commit point. Each slice starts pending, halted, blocked or
#      contract (a ready contract slice).
# A pin or approval file that state.json does not point at is an uncommitted
# leftover of a step that stopped part way (a crash, a signal, maintenance);
# a later approval of that generation replaces it (the pin by compare-and-
# swap). Once state.json points at g<n>, its pin and file are never changed:
# approving the same commit again adopts them, after checking the pin still
# holds the commit and the file still names it; any other commit is refused
# (a new approval needs a replan request first).
#
# GENERATION. The open generation is 1 with no state.json, else state.json's
# generation when it has no approval yet (a replan request moved it on). The
# value at --generation-key, the generation this run routed on, must equal it:
# an approval made before a replan never fills the generation the replan
# opened (generation_moved).
#
# REPLAN CARRY-OVER. Consumed request ids are kept. A slice merged under an
# earlier generation keeps its entry when the new plans list it again, and
# moves to `retired` when they do not; a retired id the plans list again gets
# its merged entry back (and leaves `retired`), so no merge is ever forgotten
# or redone. `attempts` keeps the attempt high-water mark of every attempt
# prefix ever used (the plan check's normalised "<epic>-<id>-a", so S01 and
# s01 share one), and a slice's entry starts at its prefix's mark, so an
# attempt slug is never reused.
#
# TRUSTED (trust.sh): the arguments; the init output at --init-key; the
# outputs of script nodes and of judge-verdict.sh at the keys the arguments
# name (node outputs live in the engine's variable store, which no process
# writes); and records under the trusted root. The check output names the
# commit; the approval also needs epic-plans.sh's pass record for it in this
# run, <trusted root>/epics/<epic>/checks/<run_id>/<commit>.json, which is
# copied once and only that copy is validated and used. The verdict must be
# exactly approve. The manifest pairs each check node with the critic that
# read its commit; DR-001's residual (a doer process rewriting the trusted
# root) is bounded by the record copy and the checks above, not closed.
#
# LOCK: flock on <trusted root>/epics/<epic>/state.lock, taken before any
# write, waiting ARB_STATE_LOCK_WAIT seconds (default 30); a lock still held
# is epic_busy (exit 1). Every writer of the epic's trusted repo holds it, so
# a git lockfile found there under the lock was left by a hard stop and is
# removed; the repo is created in a staging directory and renamed into place,
# so a stop during creation leaves only a staging directory, removed too.
# MAINTENANCE: while ~/.arbitron/maintenance exists nothing is written
# (exit 3, routed to a timer and back). Every write under the trusted root
# (a directory, the lock file, a staging file or repo, a copy, a rename, a
# removal, a git write) runs through w(), which checks the flag immediately
# before it; the lock wait is followed by a check whether or not it timed
# out. Once a check sees the flag the step exits 3, whatever the flag does
# next, and the exit handler removes this step's staging file or repo. A
# hard stop's staging leftovers (.repo.*, .state.*, plans/.g.*) and git
# lockfiles are swept under the lock. Only uncommitted leftovers can remain.
# DURABILITY: the epic's repo writes objects and refs with core.fsync=all;
# the approval file and its directory are synced after the rename, and the
# staged state.json is synced. Then a filesystem barrier (sync -f, syncfs)
# over the epic's repo and directory covers the pin, the pushed objects, the
# approval and every new directory entry. A failed sync stops the step before
# state.json is published, so state.json never points at an approval, pin or
# object a host crash could lose. The directory is synced again after the
# rename; when that fails, state.json is visible but not known durable, so
# adoption repeats the barrier and the directory sync and reports success
# only once both succeed.
# GIT MAINTENANCE: the epic's repo has gc.auto=0 and receive.autogc=false, so
# no detached git process ever writes it outside the lock; that is what makes
# a lockfile found under the lock crash debris.
#
# stdout: {approved: true, adopted, generation, commit, approval}.
# Exit 0 approved; 2 bad input (nothing printed); 3 deferred for
# maintenance; 1 refused or failed (a reason on stderr).
# shellcheck disable=SC2153 # INIT_*, TR and TREPO are set by trust.sh
set -eu

die() { echo "epic-dispatch: $*" >&2; exit 2; }
fail() { echo "epic-dispatch: $*" >&2; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

MODE="" INIT_KEY="" EPIC="" GEN_KEY="" CHECK_KEY="" VERDICT_KEY="" FAMILY="" MAXF="" MERGES=""
HAVE_IK="" HAVE_E="" HAVE_G="" HAVE_C="" HAVE_V="" HAVE_F="" HAVE_M="" HAVE_MG=""
once() { [ -z "$1" ] || die "$2 given twice"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --approve) once "$MODE" "$1"; MODE=approve ;;
    --critic-pack) once "$MODE" "$1"; MODE=pack ;;
    --cycle) once "$MODE" "$1"; MODE=cycle ;;
    --route) once "$MODE" "$1"; MODE=route ;;
    --merges) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_MG" "$1"; MERGES="$2"; HAVE_MG=1; shift ;;
    --max-in-flight) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_M" "$1"; MAXF="$2"; HAVE_M=1; shift ;;
    --init-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_IK" "$1"; INIT_KEY="$2"; HAVE_IK=1; shift ;;
    --epic) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_E" "$1"; EPIC="$2"; HAVE_E=1; shift ;;
    --generation-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_G" "$1"; GEN_KEY="$2"; HAVE_G=1; shift ;;
    --check-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_C" "$1"; CHECK_KEY="$2"; HAVE_C=1; shift ;;
    --verdict-key) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_V" "$1"; VERDICT_KEY="$2"; HAVE_V=1; shift ;;
    --judge-family) [ $# -ge 2 ] || die "$1 needs a value"; once "$HAVE_F" "$1"; FAMILY="$2"; HAVE_F=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$MODE" ] || die "a mode is required: --approve, --critic-pack or --cycle"
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$HAVE_E" ] || die "--epic not given"
case "$INIT_KEY" in *[!A-Za-z0-9_.-]*) die "a key must be [A-Za-z0-9_.-]: $INIT_KEY" ;; esac
case "$EPIC" in ''|*[!a-z0-9-]*) die "--epic must be [a-z0-9-]{1,30}" ;; esac
[ "${#EPIC}" -le 30 ] || die "--epic must be [a-z0-9-]{1,30}"
if [ "$MODE" = cycle ]; then
  [ -z "$HAVE_G$HAVE_C$HAVE_V$HAVE_F" ] || die "--cycle takes only --init-key, --epic, --max-in-flight and --merges"
  case "$MAXF" in 3|4|5|6) ;; *) die "--max-in-flight must be 3 to 6" ;; esac
  # Required, never defaulted: who sends merges is always stated by the
  # caller (decision 0009). owner: the dispatcher reports an eligible PR and
  # never merges it; the owner's merge is adopted by reconciliation.
  case "$MERGES" in owner|auto) ;; *) die "--merges must be owner or auto" ;; esac
  IN="$(tr '\000' '\001')"
  printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
    die "stdin is not exactly one JSON object"
  arb_trusted_root || fail "$ARB_ERR"
  arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
  # shellcheck source=SCRIPTDIR/epic-cycle.sh
  . "$HERE/epic-cycle.sh"
  # shellcheck disable=SC2317 # reached only if the cycle returns without its own exit
  exit 1
fi
# --- shared checks (route and approve) ---------------------------------------------
# isdir <path>: an existing directory, never a symlink; absent returns 1.
isdir() {
  [ ! -L "$1" ] || fail "$1 is a symlink"
  [ -e "$1" ] || return 1
  [ -d "$1" ] || fail "$1 is not a directory"
}
# apleaf <g>: plans/g<g>.json is absent or a regular file, never a link or a directory.
apleaf() {
  if [ -L "$ER/plans/g$1.json" ] || { [ -e "$ER/plans/g$1.json" ] && [ ! -f "$ER/plans/g$1.json" ]; }; then
    fail "plans/g$1.json is not a regular file"
  fi
}
# stok: the state on stdin passes the one shared validator (S9).
stok() {
  _sk="$(cat)" || return 1
  printf '%s' "$_sk" | arb_epic_state_ok /dev/stdin
}
# idok <state on stdin>: the epic's identity (repository and epic branch,
# recorded by the first approval and kept across generations) is this run's;
# only the first generation, never approved, has none yet.
idok() {
  jq -e --arg r "$INIT_REPO" --arg b "$INIT_TARGET" '.identity == {repo: $r, epic_branch: $b}
         or ((.identity // null) == null and .generation == 1 and .approval == null)' \
    >/dev/null 2>&1
}
# committed <state on stdin>: the committed generation's approval, checked
# as --cycle does (the epic branch bound to this run's target), and the
# state's unreachable count; prints the commit.
committed() {
  _cs="$(cat)"; _cg="$(printf '%s' "$_cs" | jq -r .generation)"
  printf '%s' "$_cs" | jq -e '(.unreachable // 0) | type == "number" and . >= 0 and . == floor and . < 1000000
                             and tostring == (floor | tostring)' >/dev/null 2>&1 || fail "state.json is unreadable"
  isdir "$ER/plans" || fail "the committed approval plans/g$_cg.json is missing"
  _ap="$ER/plans/g$_cg.json"
  arb_epic_approval_ok "$_ap" "$_cg" "$EPIC" "$INIT_REPO" "$INIT_TARGET" ||
    fail "the committed approval plans/g$_cg.json: $ARB_ERR"
  # S9: the same committed-state check as the cycle and publication.
  printf '%s' "$_cs" | arb_epic_committed_ok /dev/stdin "$_ap" "$INIT_REPO" "$INIT_TARGET" || fail "$ARB_ERR"
  jq -r .commit "$_ap"
}

# TMP and STAGE: this run's scratch directory, and a staging file or repo
# removed on any exit before it is renamed into place. The one EXIT cleanup
# and signal trap cover route mode and the approve and pack modes below.
TMP=""
STAGE=""
trap 'trap "" HUP INT TERM; [ -z "$TMP" ] || rm -rf "$TMP"; [ -z "$STAGE" ] || rm -rf "$STAGE"' EXIT
trap 'exit 1' HUP INT TERM

if [ "$MODE" = route ]; then
  [ -z "$HAVE_G$HAVE_C$HAVE_V$HAVE_F$HAVE_M$HAVE_MG" ] || die "--route takes only --init-key and --epic"
  IN="$(tr '\000' '\001')"
  printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
    die "stdin is not exactly one JSON object"
  arb_trusted_root || fail "$ARB_ERR"
  arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
  # gen1: generation 1 with no state yet; its approval path, if anything is
  # there, must be a regular file (an uncommitted leftover --approve replaces).
  gen1() { apleaf 1; jq -nc '{generation: 1, approved: false}'; exit 0; }
  ER="$TR/epics/$EPIC"
  isdir "$TR/epics" || gen1
  isdir "$ER" || gen1
  # plans/ is where --approve writes: never a symlink, whatever the state.
  isdir "$ER/plans" || :
  # Every writer opens (creating) the lock before it writes state.json, so a
  # state with no lock is not one a writer made. A first writer may create
  # both between the two probes: the lock is looked for again.
  if [ ! -e "$ER/state.lock" ] && [ ! -L "$ER/state.lock" ]; then
    if [ ! -e "$ER/state.json" ] && [ ! -L "$ER/state.json" ]; then gen1; fi
    [ -e "$ER/state.lock" ] || [ -L "$ER/state.lock" ] || fail "state.json exists without its state lock"
  fi
  [ -f "$ER/state.lock" ] && [ ! -L "$ER/state.lock" ] || fail "the state lock is not a regular file"
  # Exclusive: a pending replan is applied before anything is reported.
  command exec 7<"$ER/state.lock" || fail "cannot open the state lock"
  flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7 || fail "epic_busy: the state lock is held"
  isdir "$ER/plans" || :
  if [ ! -e "$ER/state.json" ] && [ ! -L "$ER/state.json" ]; then gen1; fi
  [ -f "$ER/state.json" ] && [ ! -L "$ER/state.json" ] || fail "state.json is not a regular file"
  arb_strict_json "$ER/state.json" || fail "state.json is malformed"
  stok < "$ER/state.json" || fail "state.json is unreadable"
  idok < "$ER/state.json" || fail "the epic belongs to another repository or epic branch"
  ST="$(cat "$ER/state.json")" || fail "cannot read state.json"
  # The committed state is checked before any replan can change it.
  if printf '%s' "$ST" | jq -e '.approval != null' >/dev/null; then printf '%s' "$ST" | committed > /dev/null; fi
  # REPLAN (design, "State model"): requests/<id>.json {action: replan,
  # generation: g}, read once, in id order, each id consumed once. One whose
  # g is the approved generation moves it to g+1 with no approval:
  # plans/g<g>.json stays, and so do the fences and leftovers. At the last
  # supported generation (999999) it is consumed generation_exhausted and the
  # approval kept. Any other replan is consumed stale; one with no integer g,
  # invalid. The open PRs and children of the settled slices are recorded in
  # leftovers (R3, R4) and printed. Route decides from state.json, the
  # approval and the requests alone (L3): never the admission record. Other
  # requests, bad ids and unreadable files are left for the cycle. The state
  # is fed to jq on stdin (it may exceed one argument's size limit).
  _changed=""
  if [ -e "$ER/requests" ] || [ -L "$ER/requests" ]; then
    isdir "$ER/requests" || :
    for _f in "$ER/requests"/*.json; do
      [ -f "$_f" ] && [ ! -L "$_f" ] || continue
      _id="${_f##*/}"; _id="${_id%.json}"
      arb_isx "$_id" '[a-z0-9][a-z0-9-]{0,63}' || continue
      printf '%s' "$ST" | jq -e --arg i "$_id" 'any(.consumed[]; (if type == "object" then .id else . end) == $i)' >/dev/null && continue
      # One read of the request: its classification, the drain decision and
      # the change all use this copy (the file may be replaced meanwhile).
      # A replan with a number that is not an integer literal (1e0, 3.0)
      # prints with a null generation from that same read: invalid here, and
      # never pending for the cycle or publication (trust.sh arb_req_print).
      _q="$(arb_req_print "$_f")" || continue
      printf '%s' "$_q" | jq -e 'type == "object" and .action == "replan"' >/dev/null 2>&1 || continue
      # Only the generation is used, reduced through stdin to a bounded value
      # (an integer, or null for anything else): a request of any size never
      # becomes an argument.
      _qg="$(printf '%s' "$_q" | jq -c '.generation | if type == "number" and (tostring == (floor | tostring)) then . else null end')" ||
        fail "cannot read request $_id"
      # Classified first, from this batch's value: a stale or invalid replan
      # is consumed at once, whatever the generation is doing. Only a valid
      # replan for the approved generation waits, unconsumed, while that
      # generation drains (trust.sh arb_epic_draining): a new approval keeps
      # only merged slices and would cut loose work in flight or a merge
      # intent. Never taken as clear when unreadable.
      _cls="$(printf '%s' "$ST" | jq -r --argjson g "$_qg" '
        if $g == null then "invalid"
          elif $g == .generation and .approval != null then "current"
          else "stale" end')" || fail "cannot read request $_id"
      if [ "$_cls" = current ]; then
        _rc=0; printf '%s' "$ST" | arb_epic_draining /dev/stdin || _rc=$?
        [ "$_rc" -ne 2 ] || fail "state.json has a malformed merge intent"
        [ "$_rc" -ne 0 ] || continue
      fi
      ST="$(printf '%s' "$ST" | jq -c --arg i "$_id" --argjson g "$_qg" '
        (if $g == null then "invalid"
           elif $g == .generation and .approval != null and .generation >= 999999 then "generation_exhausted"
           elif $g == .generation and .approval != null then "applied"
           else "stale" end) as $r
        | (if $r == "applied" then
             .generation as $g
             | .leftovers = ((.leftovers // []) + [.slices | to_entries[]
                 | select(.value.status != "merged" and ((.value.pr // .value.observed_pr // null) != null or (.value.child // null) != null))
                 | {generation: $g, slice: .key, status: .value.status, pr: (.value.pr // .value.observed_pr // null), child: (.value.child // null),
                    open_prs: (.value.open_prs // [])}]
                 )
             # Fences of any generation with more than one matching child
             # (ambiguous), one leftover each (by its token), tagged with the
             # generation of the fence: added once, then brought up to date
             # with the evidence of the fence (children, PRs) at every replan.
             | reduce ((.fences // [])[] | select(((.children // []) | length) > 1)) as $f (.;
                 {generation: $f.generation, slice: $f.slice, status: "fenced", pr: ($f.pr // null), child: null,
                  children: $f.children, prs: ($f.prs // []), open_prs: ($f.open_prs // []), token: $f.token} as $e
                 | ([.leftovers | to_entries[] | select(.value.status == "fenced" and .value.token == $f.token) | .key] | first) as $i
                 | if $i == null then .leftovers += [$e] else .leftovers[$i] = $e end)
             | .generation += 1 | .approval = null
           else . end)
        | .consumed += [{id: $i, result: $r}]')" || fail "cannot apply request $_id"
      _changed=1
    done
  fi
  _g="$(printf '%s' "$ST" | jq -r .generation)"
  if [ -n "$_changed" ]; then
    # The new state must be one route and --approve accept, its approval path
    # clear, before it replaces the old one.
    printf '%s' "$ST" | stok || fail "a replan would move the epic to a generation that cannot be approved"
    apleaf "$_g"
    MAINT="${HOME:-}/.arbitron/maintenance"
    [ ! -e "$MAINT" ] || { echo "epic-dispatch: maintenance: deferred" >&2; exit 3; }
    STAGE="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
    printf '%s\n' "$ST" > "$STAGE" && sync "$STAGE" || fail "cannot write state.json durably"
    [ ! -e "$MAINT" ] || { echo "epic-dispatch: maintenance: deferred" >&2; exit 3; }
    mv -fT -- "$STAGE" "$ER/state.json" || fail "cannot write state.json"
    STAGE=""
    sync "$ER" || fail "state.json was replaced but is not known durable"
  fi
  if printf '%s' "$ST" | jq -e '.approval == null' >/dev/null; then
    apleaf "$_g"
    printf '%s' "$ST" | jq -c '{generation: .generation, approved: false, leftovers: (.leftovers // [])}'; exit 0
  fi
  _c="$(printf '%s' "$ST" | committed)"
  printf '%s' "$ST" | jq -c --arg c "$_c" '{generation: .generation, approved: true, commit: $c, leftovers: (.leftovers // [])}'
  exit 0
fi
[ -z "$HAVE_M$HAVE_MG" ] || die "--max-in-flight and --merges are only for --cycle"
[ -n "$CHECK_KEY" ] || die "--check-key not given"
case "$EPIC" in ''|*[!a-z0-9-]*) die "--epic must be [a-z0-9-]{1,30}" ;; esac
[ "${#EPIC}" -le 30 ] || die "--epic must be [a-z0-9-]{1,30}"
if [ "$MODE" = pack ]; then
  [ -z "$HAVE_G$HAVE_V$HAVE_F" ] || die "--critic-pack takes only --init-key, --epic and --check-key"
  GEN_KEY=x VERDICT_KEY=x FAMILY=x
fi
[ -n "$GEN_KEY" ] || die "--generation-key not given"
[ -n "$VERDICT_KEY" ] || die "--verdict-key not given"
[ -n "$HAVE_F$FAMILY" ] || die "--judge-family not given"
case "$FAMILY" in ''|*[!a-z0-9-]*) die "--judge-family must be [a-z0-9-]{1,30}" ;; esac
[ "${#FAMILY}" -le 30 ] || die "--judge-family must be [a-z0-9-]{1,30}"
for _k in "$INIT_KEY" "$GEN_KEY" "$CHECK_KEY" "$VERDICT_KEY"; do
  case "$_k" in *[!A-Za-z0-9_.-]*) die "a key must be [A-Za-z0-9_.-]: $_k" ;; esac
done

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

# The critic's verdict: judge-verdict.sh's output, exactly an approval.
[ "$MODE" = pack ] || arb_getpath "$IN" "$VERDICT_KEY" | jq -e '.verdict == "approve" and .must_fix == []' >/dev/null 2>&1 ||
  die "the verdict at $VERDICT_KEY is not an approval"

MAINT="${HOME:-}/.arbitron/maintenance"
defer() { echo "epic-dispatch: maintenance: deferred" >&2; exit 3; }
maint() { [ ! -e "$MAINT" ] || defer; }
# w <command...>: a write, run only after a maintenance check.
w() { maint; "$@"; }
arb_trusted_root || fail "$ARB_ERR"
[ "$MODE" = pack ] || maint
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"

# The check output's commit, validated as a whole JSON string before it is
# ever used in a path.
COMMIT="$(arb_getpath "$IN" "$CHECK_KEY" |
  jq -r 'if type == "object" and .verdict == "pass" and (.commit | type) == "string"
           and (.commit | length) == 40 and (.commit | test("\\A[0-9a-f]{40}\\z")) then .commit else "" end' 2>/dev/null)" || COMMIT=""
[ -n "$COMMIT" ] || fail "the check at $CHECK_KEY did not pass"
ER="$TR/epics/$EPIC"
TREPO="$TR/repos/$INIT_RUN"

TMP="$(mktemp -d)"

# load_record: one private copy of the check record, validated, then used.
load_record() {
  cp "$ER/checks/$INIT_RUN/$COMMIT.json" "$TMP/rec.json" 2>/dev/null ||
    fail "no plan-check record for $COMMIT in this run"
  arb_strict_json "$TMP/rec.json" || fail "the plan-check record for $COMMIT is malformed"
  jq -e --arg e "$EPIC" --arg c "$COMMIT" --arg r "$INIT_RUN" \
    '.verdict == "pass" and .epic == $e and .commit == $c and .run_id == $r and (.slices | type) == "array" and (.slices | length) > 0' \
    "$TMP/rec.json" >/dev/null 2>&1 || fail "the plan-check record for $COMMIT is not a pass of this epic and run"
  # The record must say what the check node said: a record changed after the
  # check (by anything that can write the trusted root) is refused.
  arb_getpath "$IN" "$CHECK_KEY" > "$TMP/chk.json" 2>/dev/null || fail "cannot read the check at $CHECK_KEY"
  jq -e --slurpfile c "$TMP/chk.json" '.slices == $c[0].slices and .violations == $c[0].violations' "$TMP/rec.json" >/dev/null 2>&1 ||
    fail "the plan-check record for $COMMIT differs from the check node's output"
  [ -d "$TREPO/.git" ] || fail "the run's trusted repo is missing"
  GIT_NO_REPLACE_OBJECTS=1 tg cat-file -e "$COMMIT^{commit}" 2>/dev/null ||
    fail "the checked commit $COMMIT is not in the run's trusted repo"
}

if [ "$MODE" = pack ]; then
  load_record
  : > "$TMP/pack.jsonl"
  jq -c '.slices[] | {id, file, plan_sha256, plan_hash}' "$TMP/rec.json" > "$TMP/rows.jsonl" || fail "cannot read the record"
  while IFS= read -r _row; do
    _file="$(printf '%s' "$_row" | jq -r .file)"
    _blob="$(printf '%s' "$_row" | jq -r .plan_hash)"
    _at="$(GIT_NO_REPLACE_OBJECTS=1 tg rev-parse --verify -q "$COMMIT:$_file" 2>/dev/null)" || _at=""
    [ -n "$_at" ] && [ "$_at" = "$_blob" ] || fail "$_file at $COMMIT is not the blob the plan check read"
    GIT_NO_REPLACE_OBJECTS=1 tg cat-file blob "$_blob" > "$TMP/plan" 2>/dev/null || fail "cannot read $_file"
    _sha="$(sha256sum < "$TMP/plan" | cut -d' ' -f1)"
    [ "$_sha" = "$(printf '%s' "$_row" | jq -r .plan_sha256)" ] || fail "$_file does not match its recorded SHA-256"
    jq -Rsc --argjson r "$_row" '{id: $r.id, file: $r.file, plan_sha256: $r.plan_sha256, text: .}' < "$TMP/plan" \
      >> "$TMP/pack.jsonl" || fail "cannot pack $_file"
  done < "$TMP/rows.jsonl"
  jq -sc --arg c "$COMMIT" '{commit: $c, plans: .}' "$TMP/pack.jsonl" > "$TMP/pack.json" || fail "cannot build the pack"
  [ "$(wc -c < "$TMP/pack.json")" -le 524288 ] || fail "the plans are over 512 KiB, too large for the critic's prompt"
  cat "$TMP/pack.json"
  exit 0
fi

EXPECT="$(arb_getpath "$IN" "$GEN_KEY" |
  jq -r 'if type == "number" and . >= 1 and . == floor and . < 1000000 then tostring else "" end' 2>/dev/null)" || EXPECT=""
[ -n "$EXPECT" ] || fail "no generation at $GEN_KEY"

# Nothing on the epic's path is a symlink: what is written lands in the trusted root.
for _p in "$TR/epics" "$ER" "$ER/plans"; do [ ! -L "$_p" ] || fail "$_p is a symlink"; done
w mkdir -p "$ER" || fail "cannot create $ER"
maint
# The lock is a regular file or absent: a symlink (dangling or not) would
# have the open create or lock something outside the trusted root.
if [ -L "$ER/state.lock" ] || { [ -e "$ER/state.lock" ] && [ ! -f "$ER/state.lock" ]; }; then
  fail "the state lock is not a regular file"
fi
# command: a failed redirection on exec must not end the shell before fail.
command exec 7>>"$ER/state.lock" || fail "cannot open the state lock"
if ! flock -w "${ARB_STATE_LOCK_WAIT:-30}" 7; then
  maint
  fail "epic_busy: the state lock is held"
fi
maint

load_record

EREPO="$ER/repo"
er() {
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 GIT_ATTR_NOSYSTEM=1 \
    git -C "$EREPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false -c core.fsync=all -c core.fsyncMethod=fsync "$@"
}
# Leftovers of a hard stop: every writer of the epic's repo and directory
# holds the lock. One removal per maintenance check.
w rm -rf "$ER"/.repo.* 2>/dev/null || true
w rm -f "$ER"/.state.* 2>/dev/null || true
w rm -f "$ER"/plans/.g.* 2>/dev/null || true
if [ -d "$EREPO" ]; then
  w find "$EREPO" -maxdepth 1 -name '*.lock' -type f -exec rm -f {} + 2>/dev/null || true
  [ ! -d "$EREPO/refs" ] || w find "$EREPO/refs" -name '*.lock' -type f -exec rm -f {} + 2>/dev/null || true
fi
# drop_incoming: removes every ref in the private incoming namespace (a
# stopped step's, or this step's once the pin is set), one per check.
drop_incoming() {
  er for-each-ref --format='%(refname)' refs/arb/incoming/ > "$TMP/incoming" 2>/dev/null ||
    fail "cannot list the epic repo's incoming refs"
  while IFS= read -r _ref; do
    w er update-ref -d "$_ref" || fail "cannot remove $_ref"
  done < "$TMP/incoming"
}

# --- the current state ---------------------------------------------------------
STATE="$ER/state.json"
if [ -L "$STATE" ] || { [ -e "$STATE" ] && [ ! -f "$STATE" ]; }; then fail "state.json is not a regular file"; fi
if [ -e "$STATE" ]; then
  cp "$STATE" "$TMP/old.json" 2>/dev/null || fail "cannot read state.json"
  arb_strict_json "$TMP/old.json" || fail "state.json is malformed; it is never replaced blind"
  stok < "$TMP/old.json" || fail "state.json is unreadable; it is never replaced blind"
  idok < "$TMP/old.json" || fail "the epic belongs to another repository or epic branch"
  GEN="$(jq -r .generation "$TMP/old.json")"
  if [ "$(jq -r '.approval // ""' "$TMP/old.json")" != "" ]; then
    # Adopted only from a committed state and approval route would accept.
    _prev="$(committed < "$TMP/old.json")" || exit 1
    [ "$_prev" = "$COMMIT" ] || fail "generation $GEN is already approved at $_prev; a new approval needs a replan request"
    [ "$GEN" = "$EXPECT" ] || fail "generation_moved: this run routed on generation $EXPECT, the state is at $GEN"
    _pin="$(er rev-parse --verify -q "refs/arb/plans/g$GEN" 2>/dev/null)" || _pin=""
    [ "$_pin" = "$COMMIT" ] || fail "the pin refs/arb/plans/g$GEN does not hold $COMMIT"
    er cat-file -e "$COMMIT^{commit}" 2>/dev/null || fail "the pinned commit $COMMIT is missing from the epic's trusted repo"
    sync -f "$EREPO" "$ER" && sync "$ER" || fail "cannot confirm the approval is durable"
    jq -nc --argjson g "$GEN" --arg c "$COMMIT" \
      '{approved: true, adopted: true, generation: $g, commit: $c, approval: "plans/g\($g).json"}'
    exit 0
  fi
else
  printf '{"slices": {}, "consumed": []}' > "$TMP/old.json"
  GEN=1
fi
[ "$GEN" = "$EXPECT" ] || fail "generation_moved: this run routed on generation $EXPECT, the open generation is $GEN"
# The approval's destination, before the repo or the pin is touched.
isdir "$ER/plans" || :
apleaf "$GEN"
# A merged slice keeps its id only with the plan it was built against (new
# work is a new slice id); the plan check says so first, this is the backstop.
_chg="$(jq -r --slurpfile o "$TMP/old.json" '
  ((($o[0].retired // {}) + ($o[0].slices // {})) | with_entries(select(.value.status == "merged"))) as $m
  | [.slices[] | select($m[.id] != null and ($m[.id].plan_sha256 != .plan_sha256 or $m[.id].file != .file)) | .id] | join(" ")' \
  "$TMP/rec.json")" || fail "cannot compare the merged slices' plans"
[ -z "$_chg" ] || fail "slice(s) $_chg were merged against another plan; keep their plans or use a new slice id"

# --- 1. the pin ------------------------------------------------------------------
# Every field from a trusted input; only the slices come from the record, and
# load_record has bound them to the check node's output.
jq --argjson g "$GEN" --arg t "$INIT_TARGET" --arg f "$FAMILY" --arg rec "checks/$INIT_RUN/$COMMIT.json" \
   --arg e "$EPIC" --arg c "$COMMIT" --arg r "$INIT_RUN" --arg b "$INIT_BASE" --arg repo "$INIT_REPO" \
  '{generation: $g, epic: $e, commit: $c, run_id: $r, base_sha: $b, epic_branch: $t, repo: $repo,
    judge_family: $f, check_record: $rec, slices}' "$TMP/rec.json" > "$TMP/g.json" || fail "cannot build the approval"
# The approval route, the cycle and publication will read must pass their
# one shared check before anything is installed (S9): a record a later run
# would refuse never becomes the committed generation.
arb_epic_approval_ok "$TMP/g.json" "$GEN" "$EPIC" "$INIT_REPO" "$INIT_TARGET" ||
  fail "the generated approval would not be valid: $ARB_ERR"

if [ ! -d "$EREPO" ]; then
  maint
  STAGE="$(mktemp -d "$ER/.repo.XXXXXX")" || fail "cannot create the epic's trusted repo"
  # Its settings are written by the guarded loop below, before any push.
  w env GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git init -q --bare "$STAGE" >/dev/null 2>&1 ||
    fail "cannot create the epic's trusted repo"
  # Durable before it is installed: a crash never leaves a half-made repo/.
  sync -f "$STAGE" || fail "cannot make the epic's trusted repo durable"
  w mv -T "$STAGE" "$EREPO" || fail "cannot create the epic's trusted repo"
  STAGE=""
fi
er rev-parse --is-bare-repository >/dev/null 2>&1 || fail "the epic's trusted repo is unreadable"
# The receiving side of the push below reads the repo's own config; a repo
# that predates these settings gets them, one write per maintenance check.
for _kv in core.fsync=all core.fsyncMethod=fsync gc.auto=0 receive.autogc=false; do
  # The file itself: er's own -c settings would mask a missing entry.
  if [ "$(GIT_CONFIG_NOSYSTEM=1 git config -f "$EREPO/config" --get "${_kv%%=*}" 2>/dev/null)" != "${_kv#*=}" ]; then
    w env GIT_CONFIG_NOSYSTEM=1 git config -f "$EREPO/config" "${_kv%%=*}" "${_kv#*=}" ||
      fail "cannot configure the epic's trusted repo"
  fi
done
PIN="refs/arb/plans/g$GEN"
_have="$(er rev-parse --verify -q "$PIN" 2>/dev/null)" || _have=""
if [ "$_have" != "$COMMIT" ]; then
  # Pushed by path (never a file:// URL, which git percent-decodes); only the
  # epic's repo is written.
  w tg push --quiet --no-verify "$EREPO" "+$COMMIT:refs/arb/incoming/$COMMIT" >/dev/null 2>&1 ||
    fail "cannot copy the commit into the epic's trusted repo"
  # Compare-and-swap: create, or replace exactly the leftover seen above.
  w er update-ref "$PIN" "$COMMIT" "${_have:-}" || fail "cannot set the pin $PIN"
  [ -z "$_have" ] || echo "epic-dispatch: replaced the uncommitted pin $PIN ($_have)" >&2
fi

drop_incoming

# --- 2. the approval file (uncommitted until step 3) -----------------------------
w mkdir -p "$ER/plans" || fail "cannot create $ER/plans"
GFILE="$ER/plans/g$GEN.json"
if [ -L "$GFILE" ] || { [ -e "$GFILE" ] && [ ! -f "$GFILE" ]; }; then fail "plans/g$GEN.json is not a regular file"; fi
if ! { arb_strict_json "$GFILE" && jq -e --slurpfile n "$TMP/g.json" '. == $n[0]' "$GFILE" >/dev/null 2>&1; }; then
  [ ! -e "$GFILE" ] || echo "epic-dispatch: replaced the uncommitted plans/g$GEN.json" >&2
  maint
  STAGE="$(mktemp "$ER/plans/.g.XXXXXX")" || fail "cannot write the approval"
  w cp "$TMP/g.json" "$STAGE" || fail "cannot write the approval"
  w mv -fT -- "$STAGE" "$GFILE" || fail "cannot write the approval"
  STAGE=""
fi
# Also when an equal leftover was kept: it may predate a crash.
sync "$GFILE" "$ER/plans" || fail "cannot make the approval durable; state.json is not published"

# --- 3. state.json, atomically: the commit point --------------------------------
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
jq --arg e "$EPIC" --argjson g "$GEN" --arg now "$NOW" --slurpfile a "$TMP/g.json" \
   --arg repo "$INIT_REPO" --arg t "$INIT_TARGET" '
  . as $old
  | ($a[0].slices | map(.id)) as $ids
  | (reduce ((($old.slices // {}) + ($old.retired // {})) | to_entries[] | .value
             | select((.attempt_prefix | type) == "string")) as $x (($old.attempts // {});
       .[$x.attempt_prefix] = ([.[$x.attempt_prefix] // 0, ($x.attempt // 0)] | max))) as $hw
  | (($old.retired // {}) + (($old.slices // {}) | with_entries(select(.value.status == "merged")))) as $merged
  | {epic: $e, generation: $g, approval: "plans/g\($g).json",
     slices: ($a[0].slices | map(. as $s | {key: .id, value:
       (if $merged[$s.id] then $merged[$s.id]
        else {status: (if $s.status == "halted" then "halted" elif $s.status == "blocked" then "blocked"
                       elif $s.contract then "contract" else "pending" end),
              attempt_prefix: $s.attempt_prefix, file: $s.file, plan_sha256: $s.plan_sha256,
              attempt: ($hw[$s.attempt_prefix] // 0), child: null, pr: null, head: null, outcome: null, changed_at: $now} end)})
       | from_entries),
     attempts: $hw,
     retired: ($merged | with_entries(select(.key as $k | $ids | index($k) | not))),
     consumed: $old.consumed,
     fences: ($old.fences // []), leftovers: ($old.leftovers // []), merge_history: ($old.merge_history // []),
     discovery: ($old.discovery // []),
     identity: ($old.identity // {repo: $repo, epic_branch: $t})}' "$TMP/old.json" > "$TMP/state.json" || fail "cannot build state.json"
arb_epic_state_ok "$TMP/state.json" || fail "the new state.json would not be valid: $ARB_ERR"
maint
STAGE="$(mktemp "$ER/.state.XXXXXX")" || fail "cannot write state.json"
w cp "$TMP/state.json" "$STAGE" && sync "$STAGE" || fail "cannot write state.json durably"
sync -f "$EREPO" "$ER" || fail "cannot make the pin and approval durable; state.json is not published"
w mv -fT -- "$STAGE" "$STATE" || fail "cannot write state.json"
STAGE=""
sync "$ER" || fail "cannot make state.json durable"

jq -nc --argjson g "$GEN" --arg c "$COMMIT" \
  '{approved: true, adopted: false, generation: $g, commit: $c, approval: "plans/g\($g).json"}'
