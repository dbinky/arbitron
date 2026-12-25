#!/bin/sh
# shellcheck disable=SC2016 # jq programs use $variables
# arb-admission.sh: the one shared admission record for every ARB-* run
# (docs/designs/2026-12-03-arb-epic.md, "Capacity"). Every ARB-* start is
# admitted here, so capacity never depends on a server count being exact.
#
#   arb-admission.sh --reserve --workflow <ARB-x> --token <t> --limit <n>
#                    [--parent <instance uuid>] [--with-review]
#   arb-admission.sh --sweep
#   arb-admission.sh --restore --workflow <ARB-x> --token <t> --run <uuid>
#                    --limit <n> [--with-review]
#   arb-admission.sh --release --token <t> --gen <n>
#
# THE RECORD. <trusted root>/arb-admission.json, changed only under flock on
# arb-admission.lock, staged in the trusted root, synced, renamed over the
# record, and the directory synced. Its exact shape:
#   {"version": 1, "reservations": [R...], "spent": [{token, run, gen}...]}
# Each R has exactly these keys:
#   token          [A-Za-z0-9._:/-]{1,200}, unique; the run carries it as its
#                  arb_launch input
#   workflow       ARB-<name>
#   parent         the spawning instance (a spawn), else null
#   parent_token   for a review: the reservation token of the run that spawns
#                  it, else null (never with parent)
#   parent_run     for a review: that run's id once known, else null
#   run            the run's id once bound, else null
#   written_at     when the reservation's coverage was last established (a
#                  reserve, a restore, or a retry seen active); binding a run
#                  or a parent_run does not move it
#   retry_pending  null, or when a restore marked it (only with a run)
#   gen            a positive integer, raised whenever the reservation's
#                  coverage is re-established (a restore, a retry seen
#                  active); a manual --release must name the generation it
#                  checked
# A token ending in "/review" is only ever the review reservation of the
# token before it (workflow ARB-review, parent_token that token), so a
# review's provenance follows from its name, held or spent; --reserve and
# --restore refuse such a token as their own.
# Timestamps are canonical UTC (YYYY-MM-DDTHH:MM:SSZ, a real calendar time);
# ids are lowercase UUIDs. "spent" holds every token ever released, with the
# run it was bound to (null when released by hand with no run found): a spent
# or held token never authorizes a new launch. The record must be strict JSON
# (no duplicate keys) before it is read at all. A record not exactly this shape
# fails every mode and is never replaced. A failed directory sync after the
# rename exits 1 as an uncertain commit: the change may stand; re-read it
# (--sweep) before acting on it.
#
# --reserve: a token already held or spent is a replay. When every token is
# held with the same workflow and parents, it prints {admitted: false,
# already: true}, which never authorizes a launch; any other overlap is bad
# input. Otherwise the release rule runs, then count = the larger of the live
# reservations and the ARB-* runs the server lists as queued, running,
# waiting or paused (best effort: a read error counts that list as 0, so the
# record's count always binds). It admits only when count + new <=
# min(ceiling, --limit) (see THE CEILING), then writes the reservations: the run's, and with
# --with-review one for its future ARB-review, token "<token>/review" (the
# base token is then at most 193 characters). Prints {admitted, already,
# count, limit, tokens}.
#
# THE ONE AUTOMATIC RELEASE RULE (--sweep, and inside --reserve and
# --restore). A reservation is released only when its bound run, read by a
# single-row GET of its id that names that id and workflow, is completed,
# failed or cancelled with updatedAt strictly after written_at, and it has no
# retry_pending marker. A run is bound only when exactly one run is found:
# among the children of its parent (a spawn) or parent_run (a review), or,
# for a hand trigger, among its workflow's runs, each list read whole
# (includeDismissed; fewer than 500 rows), every candidate of that workflow
# read, exactly one carrying the token as arb_launch, and that run's own GET
# naming it and its workflow. Anything else holds the reservation: no_run,
# ambiguous, truncated, read_error, parent_unbound. A review's parent_run is
# copied from the parent reservation as soon as that one is bound, so it
# survives the parent's release (a sweep binds twice, so a slice and its
# review can both be bound, and released, in one sweep). A retry_pending marker clears, with
# written_at moved to the time it was seen, only when the run is seen queued,
# running or waiting with updatedAt after the marker. --sweep prints
# {released, held: [{token, workflow, run, reason, age_s}], stale (held over
# an hour), errors}.
#
# --restore (the orchestrator, under the admission lock, BEFORE it calls
# instance_retry): verifies --run is that workflow's run carrying the token
# and is failed NOW (an active run could still release its slot before the
# retry lands), then marks the reservation retry_pending and bound to that
# run, adding it if it is gone; with --with-review it also adds the review's
# reservation unless the review's token is held or was spent on a found run
# (a review spent by hand with no run found never ran, so it is restored); a
# review held and not yet bound is renewed (new generation, written_at now), so
# a manual release checked before the restore is stale.
# The count after the sweep (which never binds or releases the token being
# restored) plus the new entries must fit min(ceiling, --limit), even when nothing
# is added. A token held unbound must be found, by its own scoped lookup, as
# exactly this run; bound or spent on another run is bad input; already
# pending for this run is a replay. Prints
# {restored, already, admitted, count, limit, tokens}; only restored: true
# authorizes the retry.
#
# --release (the orchestrator, manual, after the design's two checks; journal
# it): removes exactly that reservation, only while it is still at --gen (the
# generation --sweep showed when the checks began; anything else exits 1 as
# stale), adds its token to spent, prints it.
#
# THE CEILING (--reserve and --restore) is 8 (decision 0137) unless the host
# allocator's <trusted root>/shares.json gives ARB's current total (decisions
# 0188, 0191). Its arb_total is used only when the file is a regular file, not
# a symlink, holding one JSON object in which arb_total is an integer number
# from 1 to 20 and computed_at is a canonical UTC timestamp within the
# preceding 12 hours (never in the future). Anything else, a read error
# included, means 8 and never fails the command. A lower ceiling only stops
# new admissions.
#
# No maintenance check: admission starts nothing; its callers check the flag.
# Engine reads go only to the trusted api-url (trust.sh arb_api_get). Without
# a usable api-url, --reserve and --sweep work from the record alone (nothing
# is bound or released, errors counted); --restore fails.
#
# Exit 0: done (also when not admitted). 1: lock, record, IO or engine
# failure. 2: bad input.
set -u

die() { echo "arb-admission: $*" >&2; exit 2; }
fail() { echo "arb-admission: $*" >&2; exit 1; }

# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$(cd "$(dirname "$0")" && pwd)/trust.sh"

MODE=""; WF=""; TOKEN=""; LIMIT=""; PARENT=""; REVIEW=false; RUN=""; GEN=""
SEEN=" "
# optval <option> <count left> <value>: each value option at most once, and
# never empty.
optval() {
  case "$SEEN" in *" $1 "*) die "$1 given twice" ;; esac
  SEEN="$SEEN$1 "
  [ "$2" -ge 2 ] || die "$1 needs a value"
  [ -n "$3" ] || die "$1 must not be empty"
}
while [ $# -gt 0 ]; do
  case "$1" in
    --reserve|--sweep|--restore|--release) [ -z "$MODE" ] || die "one mode only"; MODE="${1#--}" ;;
    --workflow) optval "$1" $# "${2-}"; WF="$2"; shift ;;
    --token) optval "$1" $# "${2-}"; TOKEN="$2"; shift ;;
    --limit) optval "$1" $# "${2-}"; LIMIT="$2"; shift ;;
    --parent) optval "$1" $# "${2-}"; PARENT="$2"; shift ;;
    --run) optval "$1" $# "${2-}"; RUN="$2"; shift ;;
    --gen) optval "$1" $# "${2-}"; GEN="$2"; shift ;;
    --with-review) case "$SEEN" in *" --with-review "*) die "--with-review given twice" ;; esac
                   SEEN="$SEEN--with-review "; REVIEW=true ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done

UUID_ERE='[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'
# whole <value> <ERE>: the entire value (one line) matches.
whole() { case "$1" in *'
'*|'') return 1 ;; esac; printf '%s' "$1" | grep -qxE "$2"; }
tok_max=200; [ "$REVIEW" = true ] && tok_max=193
case "$MODE" in
  reserve|restore)
    whole "$WF" 'ARB-[A-Za-z0-9-]{1,40}' || die "--workflow must be ARB-<name>"
    whole "$TOKEN" "[A-Za-z0-9._:/-]{1,$tok_max}" || die "--token must be 1-$tok_max of [A-Za-z0-9._:/-]"
    whole "$LIMIT" '[1-9][0-9]{0,2}' || die "--limit must be a positive integer"
    case "$TOKEN" in */review) die "a /review token is reserved for a run's own review (--with-review)" ;; esac
    [ -z "$GEN" ] || die "--gen is for --release"
    if [ "$MODE" = reserve ]; then
      [ -z "$PARENT" ] || whole "$PARENT" "$UUID_ERE" || die "--parent must be an instance UUID"
      [ -z "$RUN" ] || die "--run is for --restore"
    else
      whole "$RUN" "$UUID_ERE" || die "--run must be an instance UUID"
      [ -z "$PARENT" ] || die "--parent is for --reserve"
    fi ;;
  release)
    whole "$TOKEN" '[A-Za-z0-9._:/-]{1,200}' || die "--token must be 1-200 of [A-Za-z0-9._:/-]"
    whole "$GEN" '[1-9][0-9]{0,8}' || die "--release needs --gen <the generation checked>"
    [ -z "$WF$LIMIT$PARENT$RUN" ] && [ "$REVIEW" = false ] || die "--release takes only --token and --gen" ;;
  sweep) [ -z "$WF$TOKEN$LIMIT$PARENT$RUN$GEN" ] && [ "$REVIEW" = false ] || die "--sweep takes no options" ;;
  *) die "a mode is required: --reserve, --sweep, --restore or --release" ;;
esac

arb_trusted_root || die "$ARB_ERR"
mkdir -p "$TR" || fail "cannot create the trusted root"
REC="$TR/arb-admission.json"
TMP="$(mktemp -d "$TR/.arb-admission.XXXXXX")" || fail "cannot create a staging directory"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

command exec 8>>"$TR/arb-admission.lock" || fail "cannot open the admission lock"
flock -w "${ARB_ADMISSION_LOCK_WAIT:-30}" 8 || fail "the admission lock is held"

# The root's own directory entries must be durable before anything is
# acknowledged, whoever created them: under the lock, until a marker says it
# was done, every ancestor of the root is synced, then the marker is written
# and synced. A failure leaves no marker, so the next call does it again.
if [ ! -f "$TR/.arb-root-durable" ] || [ -L "$TR/.arb-root-durable" ]; then
  _d="$TR"
  while :; do
    _p="$(dirname "$_d")" || fail "cannot make the trusted root durable"
    sync "$_p" || fail "cannot make the trusted root durable"
    [ "$_p" != "$_d" ] || break
    _d="$_p"
  done
  # The marker is staged and synced, then published; if publishing or the
  # root's sync fails, it is removed, so the next call starts over.
  rm -f "$TR/.arb-root-durable" "$TR/.arb-root-durable.new" &&
    : > "$TR/.arb-root-durable.new" && sync "$TR/.arb-root-durable.new" ||
    fail "cannot make the trusted root durable"
  if ! { mv -fT "$TR/.arb-root-durable.new" "$TR/.arb-root-durable" && sync "$TR"; }; then
    rm -f "$TR/.arb-root-durable" "$TR/.arb-root-durable.new"
    fail "cannot make the trusted root durable"
  fi
fi

# stamp: NOW_TS, the current time, canonical, or returns 1.
stamp() {
  NOW_TS="$(date -u +%Y-%m-%dT%H:%M:%SZ)" && whole "$NOW_TS" '[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z' &&
    _cal="$(jq -rn --arg n "$NOW_TS" '$n | (try (fromdateiso8601 | todate) catch "") == $n')" && [ "$_cal" = true ]
}
# result <jq -nc args...>: prints the outcome. After a save, a failure here
# means the change is committed but unreported: the caller must treat it as
# uncertain and look with --sweep.
result() { jq -nc "$@" || fail "uncertain: the record may be committed, but the result could not be printed; run --sweep"; }
# jget <var> <jq args...>: the jq -r result into <var>; a jq failure fails the
# command. jtest <jq args...>: 0 for true, 1 for false, anything else fails.
jget() { _jv="$1"; shift; _jo="$(jq -r "$@")" || fail "cannot read the record"; eval "$_jv=\$_jo"; }
jtest() {
  _jo="$(jq -r "$@")" || fail "cannot read the record"
  case "$_jo" in true) return 0 ;; false) return 1 ;; *) fail "cannot read the record" ;; esac
}

# --- the record --------------------------------------------------------------------
JQDEFS='
def ts: type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z\\z")
        and ((try (fromdateiso8601 | todate) catch "") == .);
def uuid: type == "string" and test("\\A[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\\z");
def tok: type == "string" and test("\\A[A-Za-z0-9._:/-]{1,200}\\z");
def nul(f): . == null or f;
def res: type == "object"
  and (keys == ["gen", "parent", "parent_run", "parent_token", "retry_pending", "run", "token", "workflow", "written_at"])
  and (.gen | type == "number" and . >= 1 and . == floor and . < 1000000000)
  and ((.token | endswith("/review")) == (.parent_token != null))
  and (.parent_token == null or (.workflow == "ARB-review" and .token == .parent_token + "/review"))
  and (.token | tok) and (.workflow | type == "string" and test("\\AARB-[A-Za-z0-9-]{1,40}\\z"))
  and (.parent | nul(uuid)) and (.parent_token | nul(tok and (endswith("/review") | not))) and (.parent_run | nul(uuid))
  and (.run | nul(uuid)) and (.written_at | ts) and (.retry_pending | nul(ts))
  and (.retry_pending == null or .run != null)
  and (.parent == null or .parent_token == null)
  and (.parent_run == null or .parent_token != null);
def record: type == "object" and (keys == ["reservations", "spent", "version"]) and .version == 1
  and (.reservations | type == "array" and all(.[]; res))
  and (.spent | type == "array" and all(.[]; type == "object" and (keys == ["gen", "run", "token"])
                                             and (.token | tok) and (.run | nul(uuid))
                                             and (.gen | type == "number" and . >= 1 and . == floor and . < 1000000000)))
  and ([.reservations[].token] | length == (unique | length))
  and ([.spent[].token] | length == (unique | length))
  and ([.reservations[].token] as $h | all(.spent[]; .token as $s | ($h | index([$s])) == null))
  and (([.reservations[], .spent[] | select(.run != null) | {key: .token, value: .run}] | from_entries) as $runs
       | all(.reservations[]; .parent_run == null or ($runs[.parent_token] == .parent_run))
         and all(.reservations[] | select(.run != null and .parent_token != null);
                 .parent_run != null and $runs[.parent_token] == .parent_run))
  and ([.reservations[].run, .spent[].run | select(. != null)] | length == (unique | length))
  and ([.reservations[], .spent[] | select(.run != null) | .token] as $bound
       | all(.spent[] | select((.token | endswith("/review")) and .run != null);
             (.token | rtrimstr("/review")) as $b | ($bound | index([$b])) != null))
  and ([.reservations[].token, .spent[].token] as $all
       | all(.reservations[] | select(.parent_token != null); .parent_token as $pt | ($all | index([$pt])) != null)
         and all(.spent[] | select(.token | endswith("/review"));
                 (.token | rtrimstr("/review")) as $b
                 | ($b | endswith("/review") | not) and ($all | index([$b])) != null));
'
if [ -e "$REC" ] || [ -L "$REC" ]; then
  [ -f "$REC" ] && [ ! -L "$REC" ] || fail "arb-admission.json is not a regular file"
  cp "$REC" "$TMP/rec.json" || fail "cannot read arb-admission.json"
  arb_strict_json "$TMP/rec.json" || fail "arb-admission.json is malformed"
  jq -se "$JQDEFS"' length == 1 and (.[0] | record)' "$TMP/rec.json" >/dev/null 2>&1 ||
    fail "arb-admission.json is malformed"
  jq -s '.[0]' "$TMP/rec.json" > "$TMP/r.json" || fail "cannot read arb-admission.json"
else
  echo '{"version": 1, "reservations": [], "spent": []}' > "$TMP/r.json"
fi
CHANGED=false

save() {
  jq -e "$JQDEFS"' record' "$TMP/r.json" >/dev/null 2>&1 || fail "internal: the record would be malformed"
  cp "$TMP/r.json" "$TMP/stage.json" || fail "cannot stage the record"
  sync "$TMP/stage.json" || fail "cannot sync the staged record"
  mv -fT "$TMP/stage.json" "$REC" || fail "cannot write the record"
  sync "$TR" || fail "uncertain commit: the record was renamed but its directory sync failed; re-read it with --sweep"
}
# upd [jq options...] <jq program>: rewrites $TMP/r.json.
upd() { jq "$@" "$TMP/r.json" > "$TMP/r.next" && mv "$TMP/r.next" "$TMP/r.json" || fail "cannot update the record"; CHANGED=true; }

ERRORS=0
URL_OK=true
arb_api_url >/dev/null 2>&1 || URL_OK=false

# get <path> <out>: 0 on a 200 (strict JSON), else 1 and an error counted.
get() {
  if $URL_OK && arb_api_get "$1" "$2"; then return 0; fi
  ERRORS=$((ERRORS + 1)); return 1
}

# inst_ok <id> <workflow> <file>: the file is <id>'s own single-row reply.
inst_ok() {
  jq -e "$JQDEFS"' type == "object" and .id == $id and .workflowName == $w
         and (.state | IN("queued", "running", "waiting", "paused", "completed", "failed", "cancelled"))
         and (.updatedAt | ts)' --arg id "$1" --arg w "$2" "$3" >/dev/null 2>&1
}

# discover <list path> <workflow> <token> <parent>: sets DISC (the one run's id) or
# DISC_REASON. Runs in this shell, so its errors are counted. Every row must
# carry a string id and workflowName; a row of the workflow must have a UUID
# id; every such candidate's variables must read as an object. Matches are
# collected in memory (no file writes). With a parent, every row of the
# workflow must name that parent (parentInstanceId) or the list is unusable;
# without one (a hand trigger), only root rows of the workflow are candidates.
discover() {
  DISC=""; DISC_REASON=""
  get "$1" "$TMP/list.json" || { DISC_REASON=read_error; return; }
  if ! jq -e "$JQDEFS"' type == "array" and ([.[].id] | length == (unique | length))
                and all(.[]; type == "object" and (.id | type) == "string"
                and (.workflowName | type) == "string" and (.workflowName != $w or (.id | uuid))
                and (.workflowName != $w or $p == "" or .parentInstanceId == $p)
                and ((has("parentInstanceId") | not) or (.parentInstanceId | uuid)))' \
       --arg w "$2" --arg p "$4" "$TMP/list.json" >/dev/null 2>&1; then
    ERRORS=$((ERRORS + 1)); DISC_REASON=read_error; return
  fi
  _len="$(jq 'length' "$TMP/list.json")" || { ERRORS=$((ERRORS + 1)); DISC_REASON=read_error; return; }
  [ "$_len" -lt 500 ] || { DISC_REASON=truncated; return; }
  _cands="$(jq -r --arg w "$2" --arg p "$4" '.[] | select(.workflowName == $w and ($p != "" or (has("parentInstanceId") | not))) | .id' "$TMP/list.json")" ||
    { ERRORS=$((ERRORS + 1)); DISC_REASON=read_error; return; }
  _matches=" "; _nm=0; _bad=false; _one=""
  for _c in $_cands; do
    whole "$_c" "$UUID_ERE" || { _bad=true; continue; }
    get "/instances/$_c/variables" "$TMP/vars.json" || { _bad=true; continue; }
    jq -e 'type == "object"' "$TMP/vars.json" >/dev/null 2>&1 || { ERRORS=$((ERRORS + 1)); _bad=true; continue; }
    _is="$(jq -r --arg t "$3" '.arb_launch == $t' "$TMP/vars.json" 2>/dev/null)" || { ERRORS=$((ERRORS + 1)); _bad=true; continue; }
    case "$_is" in true|false) ;; *) ERRORS=$((ERRORS + 1)); _bad=true; continue ;; esac
    if [ "$_is" = true ]; then
      case "$_matches" in *" $_c "*) ;; *) _matches="$_matches$_c "; _nm=$((_nm + 1)); _one="$_c" ;; esac
    fi
  done
  [ "$_bad" = false ] || { DISC_REASON=read_error; return; }
  [ "$_nm" -ne 0 ] || { DISC_REASON=no_run; return; }
  [ "$_nm" -eq 1 ] || { DISC_REASON=ambiguous; return; }
  get "/instances/$_one" "$TMP/inst.json" || { DISC_REASON=read_error; return; }
  inst_ok "$_one" "$2" "$TMP/inst.json" || { ERRORS=$((ERRORS + 1)); DISC_REASON=read_error; return; }
  DISC="$_one"
}

# reason <token> <reason>: why a reservation is still held, for the report.
echo '{}' > "$TMP/reasons.json"
reason() {
  jq --arg t "$1" --arg r "$2" '.[$t] = $r' "$TMP/reasons.json" > "$TMP/rs" && mv "$TMP/rs" "$TMP/reasons.json" ||
    fail "cannot record a reason"
}

# propagate: each review whose parent reservation is bound gets its parent_run.
propagate() {
  _p="$(jq -c '[.reservations[] | {token, run}] as $all
               | [.reservations[] | select(.parent_token != null and .parent_run == null)
                  | .token as $t | .parent_token as $pt
                  | ($all[] | select(.token == $pt and .run != null) | .run) as $r | {t: $t, r: $r}]' "$TMP/r.json")" ||
    fail "cannot read the record"
  [ "$_p" = '[]' ] || upd --argjson p "$_p" 'reduce $p[] as $x (.; (.reservations[] | select(.token == $x.t)).parent_run = $x.r)'
}

# scope <token>: SC_WF, SC_KIND (parent | root | unbound) and SC_PAR from the
# held reservation, every extraction checked.
scope() {
  SC_WF=""; SC_PAR=""; SC_PTOK=""
  jget SC_WF --arg t "$1" '[.reservations[] | select(.token == $t)] | if length == 1 then .[0].workflow else error("none") end' "$TMP/r.json"
  jget SC_PAR --arg t "$1" '.reservations[] | select(.token == $t) | .parent // .parent_run // ""' "$TMP/r.json"
  jget SC_PTOK --arg t "$1" '.reservations[] | select(.token == $t) | .parent_token // ""' "$TMP/r.json"
  if [ -n "$SC_PAR" ]; then
    whole "$SC_PAR" "$UUID_ERE" || fail "cannot read the record"; SC_KIND=parent
  elif [ -n "$SC_PTOK" ]; then SC_KIND=unbound
  else SC_KIND=root
  fi
}
# lookup <token> <workflow>: discover in the scope last set by scope.
lookup() {
  if [ "$SC_KIND" = parent ]; then
    discover "/instances?parent=$SC_PAR&limit=500&includeDismissed=true" "$2" "$1" "$SC_PAR"
  else
    discover "/instances?workflowName=$2&limit=500&includeDismissed=true" "$2" "$1" ""
  fi
}

RELEASED='[]'
SKIP=""   # --restore: its own token is never bound or released by the sweep
# bind: every unbound reservation whose scope is known.
bind() {
  echo '{}' > "$TMP/reasons.json"
  jq -r --arg s "$SKIP" '.reservations[] | select(.run == null and .token != $s) | .token' "$TMP/r.json" > "$TMP/unbound" || fail "cannot read the record"
  while IFS= read -r _tok; do
    scope "$_tok"
    [ "$SC_KIND" != unbound ] || { reason "$_tok" parent_unbound; continue; }
    lookup "$_tok" "$SC_WF"
    if [ -n "$DISC" ]; then
      upd --arg t "$_tok" --arg r "$DISC" '(.reservations[] | select(.token == $t)).run = $r'
    else
      reason "$_tok" "$DISC_REASON"
    fi
  done < "$TMP/unbound"
}

sweep() {
  # Twice: a review becomes bindable once its parent run is bound.
  propagate; bind; propagate; bind; propagate
  # Release: every bound reservation, by its run's own row.
  jq -r --arg s "$SKIP" '.reservations[] | select(.run != null and .token != $s) | .token' "$TMP/r.json" > "$TMP/bound" || fail "cannot read the record"
  while IFS= read -r _tok; do
    _r=""; _wf=""; _run=""
    jget _r -c --arg t "$_tok" '.reservations[] | select(.token == $t)' "$TMP/r.json"
    jget _wf --arg t "$_tok" '.reservations[] | select(.token == $t) | .workflow' "$TMP/r.json"
    jget _run --arg t "$_tok" '.reservations[] | select(.token == $t) | .run' "$TMP/r.json"
    whole "$_run" "$UUID_ERE" || fail "cannot read the record"
    if ! get "/instances/$_run" "$TMP/inst.json"; then reason "$_tok" read_error; continue; fi
    if ! inst_ok "$_run" "$_wf" "$TMP/inst.json"; then ERRORS=$((ERRORS + 1)); reason "$_tok" read_error; continue; fi
    # release | clear | hold:<reason>, from the run's row and the reservation.
    _v="$(jq -r --argjson r "$_r" '
      (.updatedAt | fromdateiso8601) as $u
      | .state as $s
      | if $r.retry_pending != null then
          (if (.state | IN("queued", "running", "waiting")) and $u > ($r.retry_pending | fromdateiso8601)
           then "clear" else "hold:retry_pending" end)
        elif (.state | IN("completed", "failed", "cancelled")) then
          (if $u > ($r.written_at | fromdateiso8601) then "release:" + $s else "hold:terminal_before_write" end)
        else "hold:not_terminal" end' "$TMP/inst.json")" || { ERRORS=$((ERRORS + 1)); reason "$_tok" read_error; continue; }
    case "$_v" in
      release:completed|release:failed|release:cancelled)
        _st="${_v#release:}"
        RELEASED="$(printf '%s' "$RELEASED" | jq -c --arg t "$_tok" --arg r "$_run" --arg s "$_st" '. + [{token: $t, run: $r, state: $s}]')" || fail "cannot record a release"
        upd --arg t "$_tok" --arg r "$_run" '(.reservations[] | select(.token == $t) | .gen) as $g
                                             | .reservations |= map(select(.token != $t)) | .spent += [{token: $t, run: $r, gen: $g}]' ;;
      clear)
        if ! stamp; then ERRORS=$((ERRORS + 1)); reason "$_tok" read_error; continue; fi
        _n="$NOW_TS"
        upd --arg t "$_tok" --arg n "$_n" \
          '(.reservations[] | select(.token == $t)) |= (.retry_pending = null | .written_at = ([.written_at, $n] | max) | .gen += 1)'
        reason "$_tok" not_terminal ;;
      hold:retry_pending|hold:terminal_before_write|hold:not_terminal) reason "$_tok" "${_v#hold:}" ;;
      *) ERRORS=$((ERRORS + 1)); reason "$_tok" read_error ;;
    esac
  done < "$TMP/bound"
}

# count_server: ARB-* runs the server lists as active (best effort).
count_server() {
  SERVER=0
  for _s in queued running waiting paused; do
    if get "/instances?state=$_s&limit=500&includeDismissed=true" "$TMP/s.json" &&
       _c="$(jq -e '[.[] | select(type == "object" and (.workflowName | type) == "string"
                                and (.workflowName | startswith("ARB-")))] | length' "$TMP/s.json" 2>/dev/null)"; then
      SERVER=$((SERVER + _c))
    fi
  done
}

# ceiling: CEIL, from a fresh shares.json, else 8. Never fails the command.
ceiling() {
  CEIL=8
  [ -f "$TR/shares.json" ] && [ ! -L "$TR/shares.json" ] || return 0
  # One snapshot, so both checks see the same bytes; the clock is read after it.
  cp "$TR/shares.json" "$TMP/shares.json" 2>/dev/null || return 0
  _now="$(date -u +%s)" && whole "$_now" '[0-9]{1,12}' || return 0
  # jq reads +12 and 012 and compares as doubles: check the syntax, and that
  # arb_total's literal is exactly an integer, with python3.
  python3 -I -c '
import decimal, json, sys
def bad(x): raise ValueError(x)
with open(sys.argv[1], "rb") as f: d = json.loads(f.read().decode("utf-8"), parse_float=decimal.Decimal, parse_constant=bad)
v = d["arb_total"]
sys.exit(v != int(v) if 1 <= v <= 20 else 1)
' "$TMP/shares.json" 2>/dev/null || return 0
  _c="$(jq -rs --argjson now "$_now" "$JQDEFS"'
    if length == 1 and (.[0] | type == "object"
         and (.arb_total | type == "number" and . >= 1 and . <= 20)
         and (.computed_at | ts) and ($now - (.computed_at | fromdateiso8601) | . >= 0 and . <= 43200))
    then .[0].arb_total | floor else 8 end' "$TMP/shares.json" 2>/dev/null)" &&
    whole "$_c" '[0-9]{1,2}' && CEIL="$_c"
  return 0
}
ceiling
LIM="$CEIL"; [ -n "$LIMIT" ] && [ "$LIMIT" -lt "$CEIL" ] && LIM="$LIMIT"

case "$MODE" in
  release)
    _r="$(jq -c --arg t "$TOKEN" '.reservations[] | select(.token == $t)' "$TMP/r.json")" || fail "cannot read the record"
    [ -n "$_r" ] || fail "no reservation holds token $TOKEN"
    printf '%s' "$_r" | jq -e --argjson g "$GEN" '.gen == $g' >/dev/null ||
      fail "stale: token $TOKEN is no longer at generation $GEN; re-check it"
    upd --arg t "$TOKEN" '(.reservations[] | select(.token == $t)) as $x
                          | .reservations |= map(select(.token != $t)) | .spent += [{token: $t, run: $x.run, gen: $x.gen}]'
    save
    result --argjson r "$_r" '{released: $r}'
    exit 0 ;;

  sweep)
    sweep
    _now="$(date -u +%s)" && whole "$_now" '[0-9]{1,12}' || fail "cannot read the clock"
    [ "$CHANGED" = false ] || save
    jq -c --argjson rel "$RELEASED" --argjson e "$ERRORS" --argjson now "$_now" --slurpfile rs "$TMP/reasons.json" '
      [.reservations[] | {token, workflow, run, gen, reason: ($rs[0][.token] // "not_terminal"),
                          age_s: ($now - (.written_at | fromdateiso8601))}] as $held
      | {released: $rel, held: $held, stale: [$held[] | select(.age_s > 3600)], errors: $e}' "$TMP/r.json" ||
      fail "uncertain: the record may be committed, but the report could not be printed; run --sweep again"
    exit 0 ;;

  restore)
    $URL_OK || fail "--restore needs the trusted api-url"
    arb_api_get "/instances/$RUN" "$TMP/rinst.json" || fail "cannot read run $RUN"
    inst_ok "$RUN" "$WF" "$TMP/rinst.json" || fail "run $RUN is not a $WF run"
    arb_api_get "/instances/$RUN/variables" "$TMP/rvars.json" || fail "cannot read run $RUN's variables"
    jq -e --arg t "$TOKEN" 'type == "object" and .arb_launch == $t' "$TMP/rvars.json" >/dev/null 2>&1 ||
      fail "run $RUN does not carry token $TOKEN"
    # A replay of a restore still pending for this run is acknowledged
    # whatever the run's state now (the retry may already be running).
    if jtest --arg t "$TOKEN" --arg r "$RUN" 'any(.reservations[]; .token == $t and .run == $r and .retry_pending != null)' \
         "$TMP/r.json"; then
      result --arg t "$TOKEN" '{restored: false, already: true, admitted: false, tokens: [$t]}'
      exit 0
    fi
    # Only a failed run is retried: an active one could still release its
    # slot before the retry lands.
    jq -e '.state == "failed"' "$TMP/rinst.json" >/dev/null || fail "run $RUN is not failed; nothing to retry"
    if jtest --arg t "$TOKEN" 'any(.reservations[]; .token == $t)' "$TMP/r.json"; then
      scope "$TOKEN"
      [ "$SC_WF" = "$WF" ] || die "token $TOKEN is held for another workflow"
      _crun=""; jget _crun --arg t "$TOKEN" '.reservations[] | select(.token == $t) | .run // ""' "$TMP/r.json"
      if [ -z "$_crun" ]; then
        # Unbound: its own scoped lookup must find exactly this run.
        if [ "$SC_KIND" = unbound ]; then DISC=""; DISC_REASON=parent_unbound; else lookup "$TOKEN" "$WF"; fi
        [ -n "$DISC" ] || fail "cannot confirm run $RUN for token $TOKEN ($DISC_REASON)"
        [ "$DISC" = "$RUN" ] || die "token $TOKEN belongs to another run"
      elif [ "$_crun" != "$RUN" ]; then
        die "token $TOKEN is bound to another run"
      fi
    elif jtest --arg t "$TOKEN" 'any(.spent[]; .token == $t)' "$TMP/r.json"; then
      _srun=""; jget _srun --arg t "$TOKEN" '.spent[] | select(.token == $t) | .run // ""' "$TMP/r.json"
      [ -z "$_srun" ] || [ "$_srun" = "$RUN" ] || die "token $TOKEN was spent on another run"
    fi
    SKIP="$TOKEN"
    sweep
    # New entries: the run's, if it is gone; the review's, unless it is held
    # or its spent token shows a review run.
    _rt="$TOKEN/review"
    _addrun=true; jtest --arg t "$TOKEN" 'any(.reservations[]; .token == $t)' "$TMP/r.json" && _addrun=false
    _addrev=false; _renewrev=false
    if [ "$REVIEW" = true ]; then
      if jtest --arg t "$_rt" 'any(.reservations[]; .token == $t and .run == null)' "$TMP/r.json"; then
        _renewrev=true   # held for a review not yet spawned: it now covers the retry's review
      elif ! jtest --arg t "$_rt" 'any(.reservations[]; .token == $t) or any(.spent[]; .token == $t and .run != null)' "$TMP/r.json"; then
        _addrev=true
      fi
    fi
    _net=0; [ "$_addrun" = true ] && _net=$((_net + 1)); [ "$_addrev" = true ] && _net=$((_net + 1))
    LIVE="$(jq '.reservations | length' "$TMP/r.json")" && whole "$LIVE" '[0-9]{1,4}' || fail "cannot count the record"
    count_server
    COUNT="$LIVE"; [ "$SERVER" -gt "$COUNT" ] && COUNT="$SERVER"
    if [ $((COUNT + _net)) -gt "$LIM" ]; then
      [ "$CHANGED" = false ] || save
      result --argjson c "$COUNT" --argjson l "$LIM" '{restored: false, already: false, admitted: false, count: $c, limit: $l, tokens: []}'
      exit 0
    fi
    stamp || fail "cannot read the clock"; _n="$NOW_TS"
    if [ "$_addrun" = true ]; then
      upd --arg t "$TOKEN" --arg w "$WF" --arg r "$RUN" --arg n "$_n" \
        '((.spent[] | select(.token == $t) | .gen) // 0) as $g
         | .spent |= map(select(.token != $t))
         | .reservations += [{token: $t, workflow: $w, parent: null, parent_token: null, parent_run: null,
                              run: $r, written_at: $n, retry_pending: $n, gen: ($g + 1)}]'
    else
      upd --arg t "$TOKEN" --arg r "$RUN" --arg n "$_n" \
        '(.reservations[] | select(.token == $t)) |= (.run = $r | .retry_pending = $n | .written_at = ([.written_at, $n] | max) | .gen += 1)'
    fi
    if [ "$_renewrev" = true ]; then
      upd --arg t "$_rt" --arg n "$_n" \
        '(.reservations[] | select(.token == $t)) |= (.written_at = ([.written_at, $n] | max) | .gen += 1)'
    fi
    if [ "$_addrev" = true ]; then
      upd --arg t "$_rt" --arg p "$TOKEN" --arg r "$RUN" --arg n "$_n" \
        '((.spent[] | select(.token == $t) | .gen) // 0) as $g
         | .spent |= map(select(.token != $t))
         | .reservations += [{token: $t, workflow: "ARB-review", parent: null, parent_token: $p, parent_run: $r,
                              run: null, written_at: $n, retry_pending: null, gen: ($g + 1)}]'
    fi
    propagate
    save
    result --argjson c "$COUNT" --argjson l "$LIM" --arg t "$TOKEN" --arg rt "$_rt" --argjson rv "$_addrev" \
      '{restored: true, already: false, admitted: true, count: $c, limit: $l, tokens: ([$t] + (if $rv then [$rt] else [] end))}'
    exit 0 ;;
esac

# --- reserve -----------------------------------------------------------------------
# written_at is stamped just before the reservations are staged (below).
NEW="$(jq -nc --arg t "$TOKEN" --arg w "$WF" --arg p "$PARENT" --argjson rv "$REVIEW" '
  [{token: $t, workflow: $w, parent: (if $p == "" then null else $p end), parent_token: null,
    parent_run: null, run: null, written_at: null, retry_pending: null, gen: 1}]
  + (if $rv then [{token: ($t + "/review"), workflow: "ARB-review", parent: null, parent_token: $t,
                   parent_run: null, run: null, written_at: null, retry_pending: null, gen: 1}] else [] end)')" ||
  fail "cannot build the reservations"
# A replay, classified before any sweep: all held alike is a non-launchable
# acknowledgement; any other use of a held or spent token is bad input.
_cls="$(jq -r --argjson new "$NEW" '
  [$new[] as $x | if any(.reservations[]; .token == $x.token and .workflow == $x.workflow
                          and .parent == $x.parent and .parent_token == $x.parent_token) then "same"
                  elif any(.reservations[]; .token == $x.token) or any(.spent[]; .token == $x.token) then "other"
                  else "new" end] | unique | join(",")' "$TMP/r.json")" || fail "cannot read the record"
case "$_cls" in
  new) ;;
  same)
    _held="$(jq '.reservations | length' "$TMP/r.json")" && whole "$_held" '[0-9]{1,4}' || fail "cannot count the record"
    result --argjson c "$_held" --argjson l "$LIM" --argjson new "$NEW" \
      '{admitted: false, already: true, count: $c, limit: $l, tokens: [$new[].token]}'
    exit 0 ;;
  *) die "token $TOKEN is already used (held for another run, or spent)" ;;
esac

sweep
LIVE="$(jq '.reservations | length' "$TMP/r.json")" && whole "$LIVE" '[0-9]{1,4}' || fail "cannot count the record"
count_server
COUNT="$LIVE"; [ "$SERVER" -gt "$COUNT" ] && COUNT="$SERVER"
_nn="$(printf '%s' "$NEW" | jq 'length')" && whole "$_nn" '[12]' || fail "cannot count the new reservations"
if [ $((COUNT + _nn)) -le "$LIM" ]; then
  stamp || fail "cannot read the clock"
  upd --argjson new "$NEW" --arg n "$NOW_TS" '.reservations += ($new | map(.written_at = $n))'
  save
  result --argjson c "$COUNT" --argjson l "$LIM" --argjson new "$NEW" '{admitted: true, already: false, count: $c, limit: $l, tokens: [$new[].token]}'
else
  [ "$CHANGED" = false ] || save
  result --argjson c "$COUNT" --argjson l "$LIM" '{admitted: false, already: false, count: $c, limit: $l, tokens: []}'
fi
exit 0
