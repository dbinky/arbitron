#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# arb-admission.sh: the shared admission record. The stub curl plays the
# server: GET <path> answers from $T/srv/<key>.json (key: the path after
# /api/v1 with / ? = & as _), 404 when absent, 500 for a key listed in
# $T/srv/FAIL. Helpers below build instances, children and variables.
setup() {
  arb_setup
  PY3="$(command -v python3)"
  isolate_path
  ln -sf "$PY3" "$T/bin/python3"
  export ARB_TRUSTED_ROOT="$T/trusted"
  mkdir -p "$ARB_TRUSTED_ROOT" "$T/srv"
  printf 'http://127.0.0.1:8080/api/v1\n' > "$ARB_TRUSTED_ROOT/api-url"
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
  : > "$T/srv/FAIL"
  # No active ARB runs on the server unless a test says so.
  for s in queued running waiting paused; do
    echo '[]' > "$T/srv/_instances_state_${s}_limit_500_includeDismissed_true.json"
  done
  REC="$ARB_TRUSTED_ROOT/arb-admission.json"
  P=11111111-1111-4111-8111-111111111111
}

adm() { run --separate-stderr sh "$LIB/arb-admission.sh" "$@"; }

# inst <id> <workflow> <state> <updatedAt>: GET /instances/<id>.
inst() { jq -nc --arg i "$1" --arg w "$2" --arg s "$3" --arg u "$4" '{id:$i, workflowName:$w, state:$s, updatedAt:$u}' > "$T/srv/_instances_$1.json"; }
# vars <id> <token>: GET /instances/<id>/variables carrying arb_launch.
vars() { jq -nc --arg t "$2" '{arb_launch:$t, slug:"x"}' > "$T/srv/_instances_$1_variables.json"; }
# children <parent> <id>...: GET /instances?parent=<parent>&limit=500&includeDismissed=true
children() {
  local p="$1"; shift
  printf '%s\n' "$@" | jq -R . | jq -sc 'map({id: ., workflowName: "ARB-slice", state: "running"})' \
    > "$T/srv/_instances_parent_${p}_limit_500_includeDismissed_true.json"
}
# active <state> <workflow>...: the server's per-state list.
active() {
  local s="$1"; shift
  printf '%s\n' "$@" | jq -R . | jq -sc 'to_entries | map({id: ("a\(.key)"), workflowName: .value, state: "'"$s"'"})' \
    > "$T/srv/_instances_state_${s}_limit_500_includeDismissed_true.json"
}
# age <token> <written_at>: backdates a reservation.
age() { jq --arg t "$1" --arg w "$2" '(.reservations[] | select(.token == $t) | .written_at) = $w' "$REC" > "$T/r" && mv "$T/r" "$REC"; }
toks() { jq -r '[.reservations[].token] | join(",")' "$REC"; }

reserve_slice() { adm --reserve --workflow ARB-slice --token "$1" --parent "$P" --with-review --limit "${2:-6}"; }

# --- reserve

@test "a slice start reserves the slice and its review, written atomically" {
  reserve_slice ep/s1/a1
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 0 ]
  [ "$(j .limit)" = 6 ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
  [ "$(jq -r '.reservations[0] | [.workflow, .parent, .run // "null", .retry_pending // "null"] | join(" ")' "$REC")" = "ARB-slice $P null null" ]
  [ "$(jq -r '.reservations[1] | [.workflow, .parent_token] | join(" ")' "$REC")" = "ARB-review ep/s1/a1" ]
  [ -z "$(find "$ARB_TRUSTED_ROOT" -name '.arb-admission.*')" ]
}

@test "the last slot: 4 held plus 2 fits 6, then nothing more; 5 held leaves no room for 2" {
  adm --reserve --workflow ARB-epic --token epic-1 --limit 6
  reserve_slice ep/s1/a1
  [ "$(j .count)" = 1 ]
  reserve_slice ep/s2/a1
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 3 ]
  reserve_slice ep/s3/a1
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 5 ]
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  [ "$(j .admitted)" = true ]
  adm --reserve --workflow ARB-fix --token hand-2 --limit 6
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 6 ]
  [ "$(toks)" = "epic-1,ep/s1/a1,ep/s1/a1/review,ep/s2/a1,ep/s2/a1/review,hand-1" ]
}

@test "the limit is min(6, --limit)" {
  reserve_slice ep/s1/a1 3
  [ "$(j .admitted)" = true ]
  [ "$(j .limit)" = 3 ]
  reserve_slice ep/s2/a1 3
  [ "$(j .admitted)" = false ]
  reserve_slice ep/s2/a1 9
  [ "$(j .limit)" = 6 ]
}

@test "active ARB runs on the server count when they outnumber the record (never fewer)" {
  active running ARB-epic ARB-fix ARB-slice OTHER-thing
  active waiting ARB-review
  active paused ARB-docfix
  reserve_slice ep/s1/a1
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 5 ]
  [ ! -e "$REC" ] || [ "$(toks)" = "" ]
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 5 ]
}

@test "a server read error falls back to the record's count" {
  active running ARB-a ARB-b ARB-c ARB-d ARB-e
  echo _instances_state_running_limit_500_includeDismissed_true > "$T/srv/FAIL"
  reserve_slice ep/s1/a1
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 0 ]
}

@test "a repeated reserve of the same tokens is idempotent" {
  reserve_slice ep/s1/a1
  reserve_slice ep/s1/a1
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = true ]
  [ "$(j .already)" = true ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
}

@test "a token held for another workflow or parent is refused" {
  reserve_slice ep/s1/a1
  adm --reserve --workflow ARB-fix --token ep/s1/a1 --limit 6
  [ "$status" -eq 2 ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
}

@test "bad input exits 2 and writes nothing" {
  for a in "--reserve --workflow ARB-slice --token t --limit 0" \
           "--reserve --workflow ARB-slice --token t --limit x" \
           "--reserve --workflow slice --token t --limit 6" \
           "--reserve --workflow ARB-slice --token 'a b' --limit 6" \
           "--reserve --workflow ARB-slice --token t --parent nope --limit 6" \
           "--reserve --workflow ARB-slice --limit 6" \
           "--bogus"; do
    eval "adm $a"
    [ "$status" -eq 2 ]
  done
  [ ! -e "$REC" ]
}

@test "a malformed record fails and is never replaced" {
  for c in 'garbage' '{"version":1,"reservations":{}}' '[]' '{"version":1,"reservations":[]} {}' \
           '{"version":2,"reservations":[]}' '{"version":1,"reservations":[{"token":"t"}]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","written_at":"x"},{"token":"t","workflow":"ARB-b","written_at":"x"}]}'; do
    printf '%s' "$c" > "$REC"
    reserve_slice ep/s1/a1
    [ "$status" -eq 1 ]
    [ "$(cat "$REC")" = "$c" ]
  done
}

@test "a record that is a symlink or a directory fails and is never replaced" {
  printf '{"version":1,"reservations":[]}' > "$T/elsewhere"
  ln -s "$T/elsewhere" "$REC"
  reserve_slice ep/s1/a1
  [ "$status" -eq 1 ]
  [ -L "$REC" ]
  [ "$(cat "$T/elsewhere")" = '{"version":1,"reservations":[]}' ]
  rm "$REC"; mkdir "$REC"
  reserve_slice ep/s1/a1
  [ "$status" -eq 1 ]
  [ -z "$(ls -A "$REC")" ]
}

@test "an instance reply naming another id is never taken as the run's state" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  jq -nc '{id:"99999999-9999-4999-8999-999999999999", workflowName:"ARB-slice", state:"completed", updatedAt:"2099-01-01T00:00:00Z"}' \
    > "$T/srv/_instances_$C.json"
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j .errors)" -ge 1 ]
}

@test "a held lock is a failure after the wait" {
  reserve_slice ep/s1/a1
  ( flock 8; sleep 5 ) 8>>"$ARB_TRUSTED_ROOT/arb-admission.lock" &
  sleep 0.5
  ARB_ADMISSION_LOCK_WAIT=1 run --separate-stderr sh "$LIB/arb-admission.sh" --reserve --workflow ARB-fix --token h --limit 6
  [ "$status" -eq 1 ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
  wait
}

# --- the release rule

@test "a slice run found by its token under the parent and seen terminal after the write is released" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  children "$P" 33333333-3333-4333-8333-333333333333 "$C"
  vars 33333333-3333-4333-8333-333333333333 ep/other/a1
  vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:01Z
  adm --sweep
  [ "$status" -eq 0 ]
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1 ]
  [ "$(toks)" = ep/s1/a1/review ]
}

@test "a terminal state recorded at or before the write never releases" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(jq -r '.reservations[0].run' "$REC")" = "$C" ]
}

@test "a running run, an unfound run and any read error keep the reservation" {
  reserve_slice ep/s1/a1
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice running 2026-12-04T23:00:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  inst "$C" ARB-slice completed 2099-01-01T00:00:00Z
  echo "_instances_$C" > "$T/srv/FAIL"
  adm --sweep
  [ "$status" -eq 0 ]
  [ "$(j '.released | length')" = 0 ]
  [ "$(j .errors)" -ge 1 ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
}

@test "a child of another workflow carrying the token is never the run" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  jq -nc --arg c "$C" '[{id:$c, workflowName:"ARB-fix", state:"completed"}]' \
    > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
  vars "$C" ep/s1/a1
  inst "$C" ARB-fix completed 2099-01-01T00:00:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(jq -r '.reservations[0].run // "none"' "$REC")" = none ]
}

@test "a child list at its limit cannot prove anything and an absent child is just held" {
  reserve_slice ep/s1/a1
  jq -nc '[range(500) | {id: "x\(.)", workflowName: "ARB-slice", state: "running"}]' \
    > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
  adm --sweep
  [ "$status" -eq 0 ]
  [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = no_run ]
}

@test "the review reservation is resolved under the slice run once the slice run is known" {
  reserve_slice ep/s1/a1
  age ep/s1/a1/review 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  R=44444444-4444-4444-8444-444444444444
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice running 2026-12-04T10:00:05Z
  jq -nc --arg r "$R" '[{id:$r, workflowName:"ARB-review", state:"completed"}]' \
    > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  vars "$R" ep/s1/a1/review
  inst "$R" ARB-review completed 2026-12-04T10:00:09Z
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1/review ]
  [ "$(toks)" = ep/s1/a1 ]
}

@test "a hand trigger's run is found by workflow name and token" {
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  age hand-1 2026-12-04T10:00:00Z
  H=55555555-5555-4555-8555-555555555555
  jq -nc --arg h "$H" '[{id:$h, workflowName:"ARB-fix", state:"completed"}]' \
    > "$T/srv/_instances_workflowName_ARB-fix_limit_500_includeDismissed_true.json"
  vars "$H" hand-1
  inst "$H" ARB-fix completed 2026-12-04T10:00:01Z
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = hand-1 ]
  [ ! -s "$REC" ] || [ "$(toks)" = "" ]
}

@test "the sweep reports reservations held over an hour that the rule cannot release" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2000-01-01T00:00:00Z
  adm --sweep
  [ "$(j '.stale | map(.token) | join(",")')" = ep/s1/a1 ]
  [ "$(j '.stale[0].reason')" = no_run ]
}

# --- retries and manual release

@test "a restored reservation ignores terminal states until the retry is seen active" {
  C=22222222-2222-4222-8222-222222222222
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C"
  [ "$status" -eq 0 ]
  inst "$C" ARB-slice failed 2099-01-01T00:00:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held[0].reason')" = retry_pending ]
  inst "$C" ARB-slice running 2099-01-01T00:00:00Z
  adm --sweep
  [ "$(jq -r '.reservations[0].retry_pending // "cleared"' "$REC")" = cleared ]
  inst "$C" ARB-slice completed 2099-01-01T00:00:01Z
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1 ]
}

@test "a restore of a held reservation marks it retry_pending and keeps its run" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.reservations[0] | [.run, (.retry_pending != null)] | join(" ")' "$REC")" = "$C true" ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
}

@test "--release removes exactly one reservation and prints it" {
  reserve_slice ep/s1/a1
  adm --release --token ep/s1/a1/review
  [ "$status" -eq 0 ]
  [ "$(j .released.token)" = ep/s1/a1/review ]
  [ "$(toks)" = ep/s1/a1 ]
  adm --release --token nope
  [ "$status" -eq 1 ]
}
