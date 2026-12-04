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
#   arb-admission.sh --release --token <t>
#
# THE RECORD. <trusted root>/arb-admission.json, {"version": 1,
# "reservations": [...]}, changed only under flock on arb-admission.lock and
# replaced atomically (staged beside it, synced, renamed). A record that is
# not exactly that shape fails every mode and is never replaced. Each
# reservation covers one run for its whole life:
#   token          unique; the run carries it as its arb_launch input
#   workflow       ARB-*
#   parent         the spawning instance (a spawn), else null (a hand trigger)
#   parent_token   for a review: the slice reservation's token; its run is the
#                  review's parent once found
#   run            the run's id once found by its token, else null
#   written_at     when the reservation was last written (UTC, seconds)
#   retry_pending  null, or when an orchestrator retry restored it
#
# --reserve: the release rule below first, then count = the larger of the
# live reservations and the ARB-* runs the server lists as queued, running,
# waiting or paused (best effort: a read error counts as 0, so it can only
# over-count). Admits only when count + new <= min(6, --limit), then writes
# the new reservations: one, or with --with-review a second one for the
# future ARB-review, token "<token>/review". Prints {admitted, already,
# count, limit, tokens}. A reserve whose tokens are all already held with the
# same workflow and parent is idempotent (admitted, already: true); a token
# held otherwise is bad input.
#
# THE ONE AUTOMATIC RELEASE RULE (--sweep, and the start of --reserve). A
# reservation is released only when its exact run, found by its token, is
# seen terminal (completed, failed, cancelled) by a single-row GET of its id,
# with updatedAt strictly after written_at, and no retry_pending marker. A
# run is found only through the engine's parent links (a spawn: children of
# the recorded parent; a review: children of its slice's run) or, for a hand
# trigger, the runs of its workflow, each list read with includeDismissed and
# the run matched by workflow name AND its arb_launch variable. No run found,
# a read error, or a list at its 500 limit never releases anything. A
# retry_pending marker clears (and written_at moves to now) only when the run
# is seen queued, running or waiting with updatedAt after the marker.
# --sweep prints {released, held, stale, errors}: stale are reservations
# older than an hour the rule cannot release, for the hourly watch.
#
# --restore (orchestrator, before instance_retry): the reservation for that
# token gets run and retry_pending = now, added if absent. --release
# (orchestrator, manual, after the design's two checks; journal it): removes
# exactly that reservation and prints it.
#
# No maintenance check: admission starts nothing; its callers check the flag.
# Engine reads go only to the trusted api-url (trust.sh arb_api_get).
#
# Exit 0: done (also when not admitted). 1: lock, record, IO or engine-url
# failure. 2: bad input.
set -u

die() { echo "arb-admission: $*" >&2; exit 2; }
fail() { echo "arb-admission: $*" >&2; exit 1; }

# shellcheck source=SCRIPTDIR/trust.sh
. "$(cd "$(dirname "$0")" && pwd)/trust.sh"

MODE=""; WF=""; TOKEN=""; LIMIT=""; PARENT=""; REVIEW=false; RUN=""
while [ $# -gt 0 ]; do
  case "$1" in
    --reserve|--sweep|--restore|--release) [ -z "$MODE" ] || die "one mode only"; MODE="${1#--}" ;;
    --workflow) [ $# -ge 2 ] || die "--workflow needs a value"; WF="$2"; shift ;;
    --token) [ $# -ge 2 ] || die "--token needs a value"; TOKEN="$2"; shift ;;
    --limit) [ $# -ge 2 ] || die "--limit needs a value"; LIMIT="$2"; shift ;;
    --parent) [ $# -ge 2 ] || die "--parent needs a value"; PARENT="$2"; shift ;;
    --run) [ $# -ge 2 ] || die "--run needs a value"; RUN="$2"; shift ;;
    --with-review) REVIEW=true ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done

UUID_RE='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
tok_ok() { printf '%s' "$1" | grep -qxE '[A-Za-z0-9._:/-]{1,200}' && case "$1" in *'
'*) false ;; esac; }
case "$MODE" in
  reserve)
    printf '%s' "$WF" | grep -qxE 'ARB-[A-Za-z0-9-]{1,40}' || die "--workflow must be ARB-<name>"
    tok_ok "$TOKEN" || die "--token must be 1-200 of [A-Za-z0-9._:/-]"
    printf '%s' "$LIMIT" | grep -qxE '[1-9][0-9]{0,2}' || die "--limit must be a positive integer"
    [ -z "$PARENT" ] || printf '%s' "$PARENT" | grep -qE "$UUID_RE" || die "--parent must be an instance UUID"
    [ "$REVIEW" = false ] || [ -n "$PARENT" ] || die "--with-review needs --parent" ;;
  restore)
    printf '%s' "$WF" | grep -qxE 'ARB-[A-Za-z0-9-]{1,40}' || die "--workflow must be ARB-<name>"
    tok_ok "$TOKEN" || die "--token must be 1-200 of [A-Za-z0-9._:/-]"
    printf '%s' "$RUN" | grep -qE "$UUID_RE" || die "--run must be an instance UUID" ;;
  release) tok_ok "$TOKEN" || die "--token must be 1-200 of [A-Za-z0-9._:/-]" ;;
  sweep) ;;
  *) die "a mode is required: --reserve, --sweep, --restore or --release" ;;
esac

arb_trusted_root || die "$ARB_ERR"
mkdir -p "$TR" || fail "cannot create the trusted root"
REC="$TR/arb-admission.json"
TMP="$(mktemp -d "$TR/.arb-admission.XXXXXX")" || fail "cannot create a staging directory"
trap 'rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

command exec 8>>"$TR/arb-admission.lock" || fail "cannot open the admission lock"
flock -w "${ARB_ADMISSION_LOCK_WAIT:-30}" 8 || fail "the admission lock is held"

# --- the record --------------------------------------------------------------------
if [ -e "$REC" ] || [ -L "$REC" ]; then
  [ -f "$REC" ] && [ ! -L "$REC" ] || fail "arb-admission.json is not a regular file"
  cp "$REC" "$TMP/rec.json" || fail "cannot read arb-admission.json"
  jq -se 'length == 1 and (.[0] | type == "object" and .version == 1 and (.reservations | type) == "array"
          and all(.reservations[]; type == "object"
                  and (.token | type) == "string" and (.workflow | type) == "string"
                  and (.written_at | type) == "string"
                  and (.parent == null or (.parent | type) == "string")
                  and (.parent_token == null or (.parent_token | type) == "string")
                  and (.run == null or (.run | type) == "string")
                  and (.retry_pending == null or (.retry_pending | type) == "string"))
          and ([.reservations[].token] | length == (unique | length)))' "$TMP/rec.json" >/dev/null 2>&1 ||
    fail "arb-admission.json is malformed"
  jq '.[0]' -s "$TMP/rec.json" > "$TMP/r.json" || fail "cannot read arb-admission.json"
else
  echo '{"version": 1, "reservations": []}' > "$TMP/r.json"
fi
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
NOW_S="$(date -u +%s)"
CHANGED=false

save() {
  cp "$TMP/r.json" "$TR/.arb-admission.json.new" || fail "cannot stage the record"
  sync "$TR/.arb-admission.json.new" 2>/dev/null || true
  mv -fT "$TR/.arb-admission.json.new" "$REC" || { rm -f "$TR/.arb-admission.json.new"; fail "cannot write the record"; }
  sync "$TR" 2>/dev/null || true
}
# upd [jq options...] <jq program>: rewrites $TMP/r.json.
upd() { jq "$@" "$TMP/r.json" > "$TMP/r.next" && mv "$TMP/r.next" "$TMP/r.json" || fail "cannot update the record"; CHANGED=true; }
# after <a> <b>: 0 when UTC timestamp a (YYYY-MM-DDTHH:MM:SSZ) is strictly later than b.
after() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | LC_ALL=C sort | tail -n 1)" = "$1" ]; }

ERRORS=0
URL_OK=true
arb_api_url >/dev/null 2>&1 || URL_OK=false

# get <path> <out>: an engine read; 0 ok, 4 not found, else counted as an error.
get() {
  $URL_OK || { ERRORS=$((ERRORS + 1)); return 1; }
  arb_api_get "$1" "$2"; _rc=$?
  [ "$_rc" -eq 0 ] && return 0
  [ "$_rc" -eq 4 ] && return 4
  ERRORS=$((ERRORS + 1)); return 1
}

# find_run <list path> <workflow> <token>: prints the id of the one listed run
# of that workflow whose arb_launch is the token; nothing when none is found.
find_run() {
  get "$1" "$TMP/list.json" || return 0
  jq -e 'type == "array"' "$TMP/list.json" >/dev/null 2>&1 || { ERRORS=$((ERRORS + 1)); return 0; }
  jq -r --arg w "$2" '.[] | select(type == "object" and .workflowName == $w) | .id | select(type == "string")' \
    "$TMP/list.json" > "$TMP/cands" || return 0
  while IFS= read -r _c; do
    printf '%s' "$_c" | grep -qE "$UUID_RE" || continue
    get "/instances/$_c/variables" "$TMP/vars.json" || continue
    if jq -e --arg t "$3" 'type == "object" and .arb_launch == $t' "$TMP/vars.json" >/dev/null 2>&1; then
      printf '%s' "$_c"; return 0
    fi
  done < "$TMP/cands"
}

# --- the release rule --------------------------------------------------------------
RELEASED='[]'
sweep() {
  _n="$(jq '.reservations | length' "$TMP/r.json")"
  _i=0
  while [ "$_i" -lt "$_n" ]; do
    _r="$(jq -c --argjson i "$_i" '.reservations[$i]' "$TMP/r.json")"
    _tok="$(printf '%s' "$_r" | jq -r .token)"
    _wf="$(printf '%s' "$_r" | jq -r .workflow)"
    _run="$(printf '%s' "$_r" | jq -r '.run // ""')"
    if [ -z "$_run" ]; then
      _par="$(printf '%s' "$_r" | jq -r '.parent // ""')"
      _pt="$(printf '%s' "$_r" | jq -r '.parent_token // ""')"
      if [ -z "$_par" ] && [ -n "$_pt" ]; then
        _par="$(jq -r --arg t "$_pt" '.reservations[] | select(.token == $t) | .run // ""' "$TMP/r.json")"
        [ -n "$_par" ] || { _i=$((_i + 1)); continue; }
      fi
      if [ -n "$_par" ]; then
        printf '%s' "$_par" | grep -qE "$UUID_RE" || { _i=$((_i + 1)); continue; }
        _run="$(find_run "/instances?parent=$_par&limit=500&includeDismissed=true" "$_wf" "$_tok")"
      else
        _run="$(find_run "/instances?workflowName=$_wf&limit=500&includeDismissed=true" "$_wf" "$_tok")"
      fi
      [ -n "$_run" ] || { _i=$((_i + 1)); continue; }
      upd --argjson i "$_i" --arg r "$_run" '.reservations[$i].run = $r'
    fi
    get "/instances/$_run" "$TMP/inst.json" || { _i=$((_i + 1)); continue; }
    _st="$(jq -r 'if type == "object" and .id == $id and (.state | type) == "string" and (.updatedAt | type) == "string"
                  then .state + " " + .updatedAt else "" end' --arg id "$_run" "$TMP/inst.json")"
    [ -n "$_st" ] || { ERRORS=$((ERRORS + 1)); _i=$((_i + 1)); continue; }
    _state="${_st%% *}"; _upd="${_st#* }"
    printf '%s' "$_upd" | grep -qxE '[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z' ||
      { ERRORS=$((ERRORS + 1)); _i=$((_i + 1)); continue; }
    _rp="$(jq -r --argjson i "$_i" '.reservations[$i].retry_pending // ""' "$TMP/r.json")"
    _wa="$(jq -r --argjson i "$_i" '.reservations[$i].written_at' "$TMP/r.json")"
    if [ -n "$_rp" ]; then
      case "$_state" in
        queued|running|waiting)
          if after "$_upd" "$_rp"; then
            upd --argjson i "$_i" --arg now "$NOW" '.reservations[$i].retry_pending = null | .reservations[$i].written_at = $now'
          fi ;;
      esac
      _i=$((_i + 1)); continue
    fi
    case "$_state" in
      completed|failed|cancelled)
        if after "$_upd" "$_wa"; then
          RELEASED="$(printf '%s' "$RELEASED" | jq -c --arg t "$_tok" --arg r "$_run" --arg s "$_state" '. + [{token: $t, run: $r, state: $s}]')"
          upd --argjson i "$_i" 'del(.reservations[$i])'
          _n=$((_n - 1)); continue
        fi ;;
    esac
    _i=$((_i + 1))
  done
}

case "$MODE" in
  release)
    _r="$(jq -c --arg t "$TOKEN" '.reservations[] | select(.token == $t)' "$TMP/r.json")"
    [ -n "$_r" ] || fail "no reservation holds token $TOKEN"
    upd --arg t "$TOKEN" '.reservations |= map(select(.token != $t))'
    save
    jq -nc --argjson r "$_r" '{released: $r}'
    exit 0 ;;
  restore)
    if jq -e --arg t "$TOKEN" 'any(.reservations[]; .token == $t)' "$TMP/r.json" >/dev/null; then
      jq -e --arg t "$TOKEN" --arg w "$WF" 'any(.reservations[]; .token == $t and .workflow == $w)' "$TMP/r.json" >/dev/null ||
        die "token $TOKEN is held for another workflow"
      upd --arg t "$TOKEN" --arg r "$RUN" --arg now "$NOW" \
        '(.reservations[] | select(.token == $t)) |= (.run = $r | .retry_pending = $now | .written_at = $now)'
    else
      upd --arg t "$TOKEN" --arg w "$WF" --arg r "$RUN" --arg now "$NOW" \
        '.reservations += [{token: $t, workflow: $w, parent: null, parent_token: null, run: $r, written_at: $now, retry_pending: $now}]'
    fi
    save
    jq -nc --arg t "$TOKEN" --arg r "$RUN" '{restored: $t, run: $r}'
    exit 0 ;;
esac

sweep

if [ "$MODE" = sweep ]; then
  [ "$CHANGED" = false ] || save
  # held: every reservation left, with why the rule did not release it.
  jq -c --argjson rel "$RELEASED" --argjson e "$ERRORS" --argjson now "$NOW_S" '
    [.reservations[] | {token, workflow, run,
       reason: (if .retry_pending != null then "retry_pending" elif .run == null then "no_run" else "not_terminal" end),
       age_s: ($now - (.written_at | fromdateiso8601))}] as $held
    | {released: $rel, held: $held, stale: [$held[] | select(.age_s > 3600)], errors: $e}' "$TMP/r.json" ||
    fail "cannot report"
  exit 0
fi

# --- reserve -----------------------------------------------------------------------
NEW="$(jq -nc --arg t "$TOKEN" --arg w "$WF" --arg p "$PARENT" --arg now "$NOW" --argjson rv "$REVIEW" '
  [{token: $t, workflow: $w, parent: (if $p == "" then null else $p end), parent_token: null,
    run: null, written_at: $now, retry_pending: null}]
  + (if $rv then [{token: ($t + "/review"), workflow: "ARB-review", parent: null, parent_token: $t,
                   run: null, written_at: $now, retry_pending: null}] else [] end)')"
# Already held? All with the same workflow and parent: idempotent. Any other
# overlap: bad input.
_held="$(jq -c --argjson new "$NEW" '[$new[] as $n | .reservations[] | select(.token == $n.token)
          | {same: (.workflow == $n.workflow and .parent == $n.parent and .parent_token == $n.parent_token)}]' "$TMP/r.json")"
_nh="$(printf '%s' "$_held" | jq 'length')"
_nn="$(printf '%s' "$NEW" | jq 'length')"
if [ "$_nh" -gt 0 ]; then
  [ "$_nh" -eq "$_nn" ] && printf '%s' "$_held" | jq -e 'all(.same)' >/dev/null ||
    die "token $TOKEN is already held for another run"
  [ "$CHANGED" = false ] || save
  _l=6; [ "$LIMIT" -lt 6 ] && _l="$LIMIT"
  jq -nc --argjson c "$(jq '.reservations | length' "$TMP/r.json")" --argjson l "$_l" --argjson new "$NEW" \
    '{admitted: true, already: true, count: $c, limit: $l, tokens: [$new[].token]}'
  exit 0
fi

LIVE="$(jq '.reservations | length' "$TMP/r.json")"
SERVER=0
for _s in queued running waiting paused; do
  if get "/instances?state=$_s&limit=500&includeDismissed=true" "$TMP/s.json" &&
     _c="$(jq -e '[.[] | select(type == "object" and (.workflowName | type) == "string" and (.workflowName | startswith("ARB-")))] | length' "$TMP/s.json" 2>/dev/null)"; then
    SERVER=$((SERVER + _c))
  fi
done
COUNT="$LIVE"; [ "$SERVER" -gt "$COUNT" ] && COUNT="$SERVER"
LIM=6; [ "$LIMIT" -lt 6 ] && LIM="$LIMIT"
if [ $((COUNT + _nn)) -le "$LIM" ]; then
  upd --argjson new "$NEW" '.reservations += $new'
  save
  jq -nc --argjson c "$COUNT" --argjson l "$LIM" --argjson new "$NEW" '{admitted: true, already: false, count: $c, limit: $l, tokens: [$new[].token]}'
else
  [ "$CHANGED" = false ] || save
  jq -nc --argjson c "$COUNT" --argjson l "$LIM" '{admitted: false, already: false, count: $c, limit: $l, tokens: []}'
fi
exit 0
