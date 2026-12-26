#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# arb-admission.sh: the shared admission record. The stub curl plays the
# server: GET <path> answers from $T/srv/<key>.json (key: the path after
# /api/v1 with / ? = & as _), 404 when absent, 500 for a key listed in
# $T/srv/FAIL. Helpers below build instances, children and variables.
setup() {
  arb_setup
  PY3="$(command -v python3)"; SYNC="$(command -v sync)"
  isolate_path
  ln -sf "$PY3" "$T/bin/python3"
  ln -sf "$SYNC" "$T/bin/sync"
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
[ -x "$STUB_T/onget" ] && "$STUB_T/onget" "$k"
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
# clock <iso>: the script's `date` answers as of that moment.
clock() {
  printf '%s\n' "$1" > "$T/now"
  printf '#!/bin/sh\nexec %s -d "$(cat "%s/now")" "$@"\n' "$(readlink -f "$T/bin/date")" "$T" > "$T/stubs/date"
  chmod +x "$T/stubs/date"
}

# inst <id> <workflow> <state> <updatedAt>: GET /instances/<id>.
inst() { jq -nc --arg i "$1" --arg w "$2" --arg s "$3" --arg u "$4" '{id:$i, workflowName:$w, state:$s, updatedAt:$u}' > "$T/srv/_instances_$1.json"; }
# vars <id> <token>: GET /instances/<id>/variables carrying arb_launch.
vars() { jq -nc --arg t "$2" '{arb_launch:$t, slug:"x"}' > "$T/srv/_instances_$1_variables.json"; }
# children <parent> <id>...: GET /instances?parent=<parent>&limit=500&includeDismissed=true
children() {
  local p="$1"; shift
  printf '%s\n' "$@" | jq -R . | jq -sc --arg p "$p" 'map({id: ., workflowName: "ARB-slice", state: "running", parentInstanceId: $p})' \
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

@test "the limit is min(8, --limit) without a shares file" {
  reserve_slice ep/s1/a1 3
  [ "$(j .admitted)" = true ]
  [ "$(j .limit)" = 3 ]
  reserve_slice ep/s2/a1 3
  [ "$(j .admitted)" = false ]
  reserve_slice ep/s2/a1 9
  [ "$(j .limit)" = 8 ]
}

@test "eight ARB runs fit and a ninth is refused (decision 0137)" {
  for t in a b c d e f g h; do
    adm --reserve --workflow ARB-fix --token "h-$t" --limit 8
    [ "$(j .admitted)" = true ]
  done
  adm --reserve --workflow ARB-fix --token h-i --limit 8
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 8 ]
  [ "$(j .limit)" = 8 ]
}

# shares <arb_total as JSON> <computed_at>: the host allocator's shares file.
shares() { printf '{"arb_total": %s, "computed_at": "%s"}\n' "$1" "$2" > "$ARB_TRUSTED_ROOT/shares.json"; }
utc() { date -u "$@" +%Y-%m-%dT%H:%M:%SZ; }

@test "the ceiling is the shares file arb_total when fresh and 8 otherwise" {
  TR="$ARB_TRUSTED_ROOT"
  shares 12 "$(utc)"
  for n in 1 2 3 4 5 6 7 8 9 10 11; do
    adm --reserve --workflow ARB-fix --token "h-$n" --limit 12
    [ "$status" -eq 0 ]
    [ "$(j .admitted)" = true ]
    if [ "$n" = 10 ]; then
      reserve_slice ep/s1/a1 10
      [ "$status" -eq 0 ]
      [ "$(j .admitted)" = false ]
      [ "$(j .count)" = 10 ]
      [ "$(j .limit)" = 10 ]
    fi
  done
  run --separate-stderr sh "$BATS_TEST_DIRNAME/../../scripts/arb/lib/arb-admission.sh" --reserve --workflow ARB-fix --token h-12 --limit 12
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 11 ]
  [ "$(j .limit)" = 12 ]
  adm --reserve --workflow ARB-fix --token h-13 --limit 12
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 12 ]
  [ "$(j .limit)" = 12 ]
  adm --reserve --workflow ARB-fix --token h-14 --limit 10
  [ "$(j .admitted)" = false ]
  [ "$(j .limit)" = 10 ]
  shares 12 "$(utc -d '13 hours ago')"
  [ -f "$TR/shares.json" ]
  adm --reserve --workflow ARB-fix --token h-15 --limit 12
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 12 ]
  [ "$(j .limit)" = 8 ]
  [ "$(jq '.reservations | length' "$REC")" = 12 ]

  # The retry path uses the current file too.
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-fix failed 2026-12-04T10:00:00Z; vars "$C" retry-1
  shares 20 "$(utc)"
  adm --restore --workflow ARB-fix --token retry-1 --run "$C" --limit 20
  [ "$status" -eq 0 ]
  [ "$(j .restored)" = true ]
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 12 ]
  [ "$(j .limit)" = 20 ]
}

@test "a missing or unreadable or out of range shares file falls back to 8" {
  f="$ARB_TRUSTED_ROOT/shares.json"
  now_s="$(date -u +%s)"
  now="$(utc -d "@$now_s")"
  edge="$(utc -d "@$((now_s - 43200))")"
  old="$(utc -d "@$((now_s - 43201))")"
  clock "$now"
  n=0
  # falls_back: one reservation asking for 12 is held to 8.
  falls_back() {
    n=$((n + 1))
    adm --reserve --workflow ARB-fix --token "h-$n" --limit 12
    [ "$status" -eq 0 ]
    [ "$(j '.limit == 8')" = true ]
  }

  falls_back
  echo 'not json' > "$f"; falls_back
  shares 12 "$now"; cp "$f" "$T/one"; cat "$T/one" >> "$f"
  [ "$(jq -s length "$f")" = 2 ]
  falls_back
  rm "$f"; mkdir "$f"; falls_back
  rmdir "$f"; shares 12 "$now"; mv "$f" "$T/valid.json"; ln -s "$T/valid.json" "$f"; falls_back
  rm "$f"
  for total in '"12"' 0 21 12.5; do shares "$total" "$now"; falls_back; done
  echo '{"arb_total": 12}' > "$f"; falls_back
  for at in yesterday 2026-02-30T10:00:00Z "$old"; do shares 12 "$at"; falls_back; done

  # A read that prints a usable total but exits nonzero is a failed read.
  shares 12 "$now"
  real="$(readlink -f "$T/bin/jq")"
  stub jq 'case "$*" in *shares.json*) echo 12; exit 1 ;; esac
exec "'"$real"'" "$@"'
  falls_back
  rm "$T/stubs/jq"

  shares 12 "$edge"
  adm --reserve --workflow ARB-fix --token h-edge --limit 12
  [ "$status" -eq 0 ]
  [ "$(j .limit)" = 12 ]

  shares 1 "$now"
  adm --reserve --workflow ARB-fix --token h-low --limit 12
  [ "$status" -eq 0 ]
  [ "$(j .limit)" = 1 ]
  [ "$(j .admitted)" = false ]
  # The read-error case above did reach the failing stub.
  grep -q 'shares.json' "$T/stub.log"
}

# ceiling_is <n> <token>: a reservation asking for 999 reports limit <n>, quietly.
ceiling_is() {
  adm --reserve --workflow ARB-fix --token "$2" --limit 999
  [ "$status" -eq 0 ]
  [ "$(j .limit)" = "$1" ]
  [ -z "$stderr" ]
}

@test "malformed shares content falls back to 8 without failing or printing" {
  f="$ARB_TRUSTED_ROOT/shares.json"
  at="$(utc)"
  n=0
  for body in '' '   ' 'null' '12' "[{\"arb_total\": 12, \"computed_at\": \"$at\"}]" \
    '{"arb_total": 12,' "{\"arb_total\": 12, \"computed_at\": \"$at\"} trailing"; do
    n=$((n + 1)); printf '%s\n' "$body" > "$f"; ceiling_is 8 "bad-$n"
  done
  for total in null true -12 1e100 20.5 '[12]' '{}'; do
    n=$((n + 1)); shares "$total" "$at"; ceiling_is 8 "bad-$n"
  done
  # computed_at must be the canonical UTC string, nothing near it.
  for bad in "${at%Z}+00:00" "${at%Z}.5Z" "${at%Z}" "${at/T/ }" "$at\\n" ''; do
    n=$((n + 1)); shares 12 "$bad"; ceiling_is 8 "bad-$n"
  done
  n=$((n + 1)); echo '{"arb_total": 12, "computed_at": 1766000000}' > "$f"; ceiling_is 8 "bad-$n"
}

@test "the shares total is accepted at 20 and as any integer-valued number" {
  shares 20 "$(utc)"; ceiling_is 20 top
  shares 12.0 "$(utc)"; ceiling_is 12 point
  shares 1.1e1 "$(utc)"; ceiling_is 11 exponent
}

@test "non-standard JSON numbers and a fractional total too small for a double fall back to 8" {
  at="$(utc)"
  n=0
  for total in +12 012 12. 12.0000000000000000001 120000000000000000001e-19 NaN; do
    n=$((n + 1)); shares "$total" "$at"; ceiling_is 8 "num-$n"
  done
  shares 12.0000000000000000000 "$at"; ceiling_is 12 zeros
}

@test "a shares timestamp in the future falls back to 8" {
  now_s="$(date -u +%s)"
  clock "$(utc -d "@$now_s")"
  shares 12 "$(utc -d "@$((now_s + 1))")"; ceiling_is 8 next-second
  shares 12 2099-01-01T00:00:00Z; ceiling_is 8 years-ahead
  shares 12 "$(utc -d "@$now_s")"; ceiling_is 12 exactly-now
}

@test "an unopenable shares path falls back to 8 without hanging" {
  f="$ARB_TRUSTED_ROOT/shares.json"
  ln -s "$T/nowhere" "$f"; ceiling_is 8 dangling
  rm "$f"; mkfifo "$f"
  run --separate-stderr timeout 20 sh "$LIB/arb-admission.sh" --reserve --workflow ARB-fix --token fifo --limit 999
  [ "$status" -eq 0 ]
  [ "$(j .limit)" = 8 ]
  rm "$f"; shares 12 "$(utc)"; chmod 000 "$f"
  # Root reads through mode 000, so the denial only shows for other users.
  [ -r "$f" ] || ceiling_is 8 denied
  chmod 600 "$f"
  ceiling_is 12 readable
}

@test "a slice and its review need two slots under the shares ceiling" {
  shares 9 "$(utc)"
  for n in 1 2 3 4 5 6 7 8; do adm --reserve --workflow ARB-fix --token "h-$n" --limit 12; done
  reserve_slice ep/s1/a1 12
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 8 ]
  [ "$(j .limit)" = 9 ]
  [ "$(jq '.reservations | length' "$REC")" = 8 ]
  shares 10 "$(utc)"
  reserve_slice ep/s1/a1 12
  [ "$(j .admitted)" = true ]
  [ "$(jq '.reservations | length' "$REC")" = 10 ]
}

@test "a restore is refused under a lowered or unusable ceiling and releases nothing" {
  shares 12 "$(utc)"
  for n in 1 2 3 4 5 6 7 8 9; do adm --reserve --workflow ARB-fix --token "h-$n" --limit 12; done
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-fix failed 2026-12-04T10:00:00Z; vars "$C" retry-1
  before="$(cat "$REC")"
  for case in '3 3' 'broken 8'; do
    read -r total limit <<< "$case"
    shares "$total" "$(utc)"
    adm --restore --workflow ARB-fix --token retry-1 --run "$C" --limit 12
    [ "$status" -eq 0 ]
    [ "$(j .restored)" = false ]
    [ "$(j .admitted)" = false ]
    [ "$(j .count)" = 9 ]
    [ "$(j .limit)" = "$limit" ]
    [ "$(cat "$REC")" = "$before" ]
  done
}

@test "sweep and release ignore a broken shares file" {
  adm --reserve --workflow ARB-fix --token h-1 --limit 12
  echo 'not json' > "$ARB_TRUSTED_ROOT/shares.json"
  adm --sweep
  [ "$status" -eq 0 ]
  adm --release --token h-1 --gen 1
  [ "$status" -eq 0 ]
  [ "$(jq '.reservations | length' "$REC")" = 0 ]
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

@test "with the server unreadable a full record still refuses" {
  for t in a b c d e; do adm --reserve --workflow ARB-fix --token "h-$t" --limit 6; done
  echo _instances_state_running_limit_500_includeDismissed_true > "$T/srv/FAIL"
  reserve_slice ep/s1/a1
  [ "$(j .admitted)" = false ]
  [ "$(j .count)" = 5 ]
  rm "$ARB_TRUSTED_ROOT/api-url"
  reserve_slice ep/s1/a1
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = false ]
}

@test "a server read error falls back to the record's count" {
  active running ARB-a ARB-b ARB-c ARB-d ARB-e
  echo _instances_state_running_limit_500_includeDismissed_true > "$T/srv/FAIL"
  reserve_slice ep/s1/a1
  [ "$(j .admitted)" = true ]
  [ "$(j .count)" = 0 ]
}

@test "a replayed reserve is acknowledged but never authorizes a launch" {
  reserve_slice ep/s1/a1
  reserve_slice ep/s1/a1
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = false ]
  [ "$(j .already)" = true ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
}

@test "a replay after the run finished and was released is refused, never re-admitted" {
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  age hand-1 2026-12-04T10:00:00Z
  H=55555555-5555-4555-8555-555555555555
  jq -nc --arg h "$H" '[{id:$h, workflowName:"ARB-fix", state:"completed"}]' \
    > "$T/srv/_instances_workflowName_ARB-fix_limit_500_includeDismissed_true.json"
  vars "$H" hand-1
  inst "$H" ARB-fix completed 2026-12-04T10:00:01Z
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  [ "$status" -eq 0 ]
  [ "$(j .admitted)" = false ]
  [ "$(j .already)" = true ]
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = hand-1 ]
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  [ "$status" -eq 2 ]
  [ "$(jq -r '.spent | map(.token + "=" + (.run // "none")) | join(",")' "$REC")" = "hand-1=$H" ]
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
           "--reserve --workflow \"\$(printf 'ARB-x\nzz')\" --token t --limit 6" \
           "--reserve --workflow ARB-x --token t --limit \"\$(printf '6\n7')\"" \
           "--reserve --workflow ARB-x --token \"\$(printf 't\nu')\" --limit 6" \
           "--reserve --workflow ARB-x --token $(printf 'a%.0s' $(seq 194)) --with-review --limit 6" \
           "--sweep --token t" \
           "--bogus"; do
    eval "adm $a"
    [ "$status" -eq 2 ]
  done
  [ ! -e "$REC" ]
}

@test "a malformed record fails and is never replaced" {
  for c in 'garbage' '{"version":1,"reservations":{}}' '[]' '{"version":1,"reservations":[]} {}' \
           '{"version":2,"reservations":[]}' '{"version":1,"reservations":[{"token":"t"}]}' \
           '{"version":1,"reservations":[],"spent":[],"x":1}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1},{"token":"t","workflow":"ARB-b","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2099-99-99T99:99:99Z","retry_pending":null,"gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":"","gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":"2026-12-04T10:00:00Z","gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z"}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":"NOTUUID","written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[{"token":"t","run":null,"gen":1}]}' \
           '{"version":1,"reservations":[{"token":"t\n","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"reservations":[],"spent":[]}' \
           '{"version":+1,"reservations":[],"spent":[]}' \
           '{"version":1,"reservations":[],"spent":["t"]}' \
           '{"version":1,"reservations":[],"spent":[{"token":"t","run":null}]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":0}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t/review","workflow":"ARB-a","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"u/review","workflow":"ARB-review","parent":null,"parent_token":"t","parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t/review/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t/review","parent_run":null,"run":null}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-slice","parent":null,"parent_token":null,"parent_run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"run":"22222222-2222-4222-8222-222222222222"},{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":"33333333-3333-4333-8333-333333333333","run":null}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":"33333333-3333-4333-8333-333333333333","run":null}],"spent":[{"token":"t","run":"22222222-2222-4222-8222-222222222222","gen":1}]}' \
           '{"version":1,"reservations":[{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":null,"run":null}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-slice","parent":null,"parent_token":null,"parent_run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"run":null},{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":null,"run":"22222222-2222-4222-8222-222222222222"}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-slice","parent":null,"parent_token":null,"parent_run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"run":null},{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":"22222222-2222-4222-8222-222222222222","run":"22222222-2222-4222-8222-222222222222"}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-slice","parent":null,"parent_token":null,"parent_run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"run":null},{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":"22222222-2222-4222-8222-222222222222","run":null}],"spent":[]}' \
           '{"version":1,"reservations":[{"token":"t/review","workflow":"ARB-review","parent":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"parent_token":"t","parent_run":"22222222-2222-4222-8222-222222222222","run":null}],"spent":[{"token":"t","run":null,"gen":1}]}' \
           '{"version":1,"reservations":[],"spent":[{"token":"t/review","run":"22222222-2222-4222-8222-222222222222","gen":1}]}' \
           '{"version":1,"reservations":[],"spent":[{"token":"t","run":null,"gen":1},{"token":"t/review","run":null,"gen":1},{"token":"t/review/review","run":null,"gen":1}]}' \
           '{"version":1,"reservations":[{"token":"t","workflow":"ARB-slice","parent":null,"parent_token":null,"parent_run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1,"run":null}],"spent":[{"token":"t/review","run":"22222222-2222-4222-8222-222222222222","gen":1}]}' \
           '{"version":1,"reservations":[],"spent":[{"token":"t","run":null,"gen":1},{"token":"t/review","run":"22222222-2222-4222-8222-222222222222","gen":1}]}'; do
    printf '%s' "$c" > "$REC"
    reserve_slice ep/s1/a1
    [ "$status" -eq 1 ]
    [ "$(cat "$REC")" = "$c" ]
  done
}

@test "a record that is a symlink or a directory fails and is never replaced" {
  printf '{"version":1,"reservations":[],"spent":[]}' > "$T/elsewhere"
  ln -s "$T/elsewhere" "$REC"
  reserve_slice ep/s1/a1
  [ "$status" -eq 1 ]
  [ -L "$REC" ]
  [ "$(cat "$T/elsewhere")" = '{"version":1,"reservations":[],"spent":[]}' ]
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
  jq -nc --arg c "$C" --arg p "$P" '[{id:$c, workflowName:"ARB-fix", state:"completed", parentInstanceId:$p}]' \
    > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
  vars "$C" ep/s1/a1
  inst "$C" ARB-fix completed 2099-01-01T00:00:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(jq -r '.reservations[0].run // "none"' "$REC")" = none ]
}

@test "a child list at its limit binds nothing, even with a matching terminal run in it" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  jq -nc --arg c "$C" --arg p "$P" '[{id:$c, workflowName:"ARB-slice", state:"completed", parentInstanceId:$p}] + [range(499) | {id: "x\(.)", workflowName: "ARB-other", state: "running"}]' \
    > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
  vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:05Z
  adm --sweep
  [ "$status" -eq 0 ]
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = truncated ]
  [ "$(jq -r '.reservations[0].run // "none"' "$REC")" = none ]
}

@test "two runs carrying the token, or a candidate that cannot be read, bind nothing" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222; D=33333333-3333-4333-8333-333333333333
  children "$P" "$C" "$D"
  vars "$C" ep/s1/a1; vars "$D" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:05Z
  adm --sweep
  [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = ambiguous ]
  vars "$D" ep/other
  echo "_instances_${D}_variables" > "$T/srv/FAIL"
  adm --sweep
  [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
  [ "$(j .errors)" -ge 1 ]
  [ "$(jq -r '.reservations[0].run // "none"' "$REC")" = none ]
  : > "$T/srv/FAIL"
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1 ]
}

@test "a found run whose own row does not name it and its workflow is never bound" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-review completed 2099-01-01T00:00:00Z
  adm --sweep
  [ "$(jq -r '.reservations[0].run // "none"' "$REC")" = none ]
  [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
}

@test "an impossible timestamp or unknown state in the run's row never releases" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice running 2026-12-04T10:00:01Z
  adm --sweep
  [ "$(jq -r '.reservations[0].run' "$REC")" = "$C" ]
  for row in '{"state":"completed","updatedAt":"2099-99-99T99:99:99Z"}' '{"state":"done","updatedAt":"2099-01-01T00:00:00Z"}' \
             '{"state":"completed","updatedAt":"2099-01-01T00:00:00Z\n"}' '{"state":"completed","updatedAt":"2099-01-01 00:00:00"}'; do
    printf '%s' "$row" | jq -c --arg c "$C" '. + {id:$c, workflowName:"ARB-slice"}' > "$T/srv/_instances_$C.json"
    adm --sweep
    [ "$(j '.released | length')" = 0 ]
    [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
  done
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
}

@test "the review reservation is resolved under the slice run once the slice run is known" {
  reserve_slice ep/s1/a1
  age ep/s1/a1/review 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  R=44444444-4444-4444-8444-444444444444
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice running 2026-12-04T10:00:05Z
  jq -nc --arg r "$R" --arg p "$C" '[{id:$r, workflowName:"ARB-review", state:"completed", parentInstanceId:$p}]' \
    > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  vars "$R" ep/s1/a1/review
  inst "$R" ARB-review completed 2026-12-04T10:00:09Z
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1/review ]
  [ "$(toks)" = ep/s1/a1 ]
}

@test "slice and review both terminal at the first sweep: both are released" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z; age ep/s1/a1/review 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  R=44444444-4444-4444-8444-444444444444
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:09Z
  jq -nc --arg r "$R" --arg p "$C" '[{id:$r, workflowName:"ARB-review", state:"completed", parentInstanceId:$p}]' \
    > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  vars "$R" ep/s1/a1/review
  inst "$R" ARB-review completed 2026-12-04T10:00:08Z
  adm --sweep
  [ "$(j '.released | map(.token) | sort | join(",")')" = "ep/s1/a1,ep/s1/a1/review" ]
  [ "$(toks)" = "" ]
}

@test "a hand trigger may reserve its review; the review is found under the hand run" {
  adm --reserve --workflow ARB-fix --token hand-1 --with-review --limit 6
  [ "$(j .admitted)" = true ]
  [ "$(toks)" = "hand-1,hand-1/review" ]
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
  [ "$(toks)" = "" ]
}

@test "the sweep reports reservations held over an hour that the rule cannot release" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2000-01-01T00:00:00Z
  echo '[]' > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
  adm --sweep
  [ "$(j '.stale | map(.token) | join(",")')" = ep/s1/a1 ]
  [ "$(j '.stale[0].reason')" = no_run ]
}

# --- retries and manual release

@test "a restored reservation ignores terminal states until the retry is seen active" {
  clock 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$status" -eq 0 ]
  [ "$(j .restored)" = true ]
  [ "$(jq -r '.reservations[0] | [.retry_pending, .written_at, .gen] | join(" ")' "$REC")" = "2026-12-04T10:00:00Z 2026-12-04T10:00:00Z 1" ]
  inst "$C" ARB-slice failed 2099-01-01T00:00:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held[0].reason')" = retry_pending ]
  # Active, but not after the marker: the marker stays.
  inst "$C" ARB-slice running 2026-12-04T10:00:00Z
  adm --sweep
  [ "$(jq -r '.reservations[0].retry_pending' "$REC")" = 2026-12-04T10:00:00Z ]
  # Active after the marker, observed at 10:05: cleared, written_at moves to
  # the observation, the generation rises.
  clock 2026-12-04T10:05:00Z
  inst "$C" ARB-slice running 2026-12-04T10:01:00Z
  adm --sweep
  [ "$(jq -r '.reservations[0] | [(.retry_pending // "cleared"), .written_at, .gen] | join(" ")' "$REC")" = "cleared 2026-12-04T10:05:00Z 2" ]
  inst "$C" ARB-slice completed 2026-12-04T10:05:00Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held[0].reason')" = terminal_before_write ]
  inst "$C" ARB-slice completed 2026-12-04T10:05:01Z
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1 ]
}

@test "a restore verifies the run's workflow and token, and never rebinds" {
  C=22222222-2222-4222-8222-222222222222; D=33333333-3333-4333-8333-333333333333
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/other
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$status" -eq 1 ]
  inst "$C" ARB-fix failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$status" -eq 1 ]
  [ ! -e "$REC" ]
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(j .restored)" = true ]
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(j .restored)" = false ]
  [ "$(j .already)" = true ]
  inst "$D" ARB-slice failed 2026-12-04T10:00:00Z; vars "$D" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$D" --limit 6
  [ "$status" -eq 2 ]
  [ "$(jq -r '.reservations[0].run' "$REC")" = "$C" ]
}

@test "a restore with its review restores both, capacity-checked; a review that already ran is not restored" {
  for t in a b; do adm --reserve --workflow ARB-fix --token "h-$t" --limit 6; done
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --with-review --limit 3
  [ "$(j .restored)" = false ]
  [ "$(j .admitted)" = false ]
  [ "$(toks)" = "h-a,h-b" ]
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --with-review --limit 6
  [ "$(j .restored)" = true ]
  [ "$(toks)" = "h-a,h-b,ep/s1/a1,ep/s1/a1/review" ]
  [ "$(jq -r '.reservations[3] | [.parent_token, .parent_run] | join(" ")' "$REC")" = "ep/s1/a1 $C" ]
  D=33333333-3333-4333-8333-333333333333
  jq --arg d "$D" '.spent += [{token: "ep/s2/a1", run: $d, gen: 1}, {token: "ep/s2/a1/review", run: "66666666-6666-4666-8666-666666666666", gen: 1}]' "$REC" > "$T/r" && mv "$T/r" "$REC"
  inst "$D" ARB-slice failed 2026-12-04T10:00:00Z; vars "$D" ep/s2/a1
  adm --restore --workflow ARB-slice --token ep/s2/a1 --run "$D" --with-review --limit 6
  [ "$(j .restored)" = true ]
  [ "$(j '.tokens | join(",")')" = ep/s2/a1 ]
}

@test "--release removes exactly one reservation, spends its token and prints it" {
  reserve_slice ep/s1/a1
  adm --release --token ep/s1/a1/review
  [ "$status" -eq 2 ]
  adm --release --token ep/s1/a1/review --gen 1
  [ "$status" -eq 0 ]
  [ "$(j .released.token)" = ep/s1/a1/review ]
  [ "$(toks)" = ep/s1/a1 ]
  [ "$(jq -r '.spent | map(.token + "=" + (.run // "none")) | join(",")' "$REC")" = "ep/s1/a1/review=none" ]
  adm --release --token nope --gen 1
  [ "$status" -eq 1 ]
}

@test "racing reserves for the last slot: exactly one is admitted" {
  for t in a b c d e; do adm --reserve --workflow ARB-fix --token "h-$t" --limit 6; done
  exec 9>>"$ARB_TRUSTED_ROOT/arb-admission.lock"; flock 9
  for t in x y; do
    ( sh "$LIB/arb-admission.sh" --reserve --workflow ARB-fix --token "r-$t" --limit 6 > "$T/out.$t" 2>&1 ) &
  done
  sleep 1
  flock -u 9; exec 9>&-
  wait
  [ "$(cat "$T/out.x" "$T/out.y" | jq -s 'map(select(.admitted)) | length')" = 1 ]
  [ "$(jq '.reservations | length' "$REC")" = 6 ]
}

@test "the record is synced before and after the rename; a failed sync fails, the staged file never stays" {
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "%s/sync.log"\nexec "%s" "$@"\n' "$T" "$SYNC" > "$T/stubs/sync"
  chmod +x "$T/stubs/sync"
  reserve_slice ep/s1/a1
  [ "$status" -eq 0 ]
  grep -q 'stage.json$' "$T/sync.log"
  grep -qx "$ARB_TRUSTED_ROOT" "$T/sync.log"
  printf '#!/bin/sh\ncase "$*" in *stage.json) exit 1 ;; esac\nexec "%s" "$@"\n' "$SYNC" > "$T/stubs/sync"
  reserve_slice ep/s2/a1
  [ "$status" -eq 1 ]
  [ "$(toks)" = "ep/s1/a1,ep/s1/a1/review" ]
  printf '#!/bin/sh\ncase "$*" in "%s") exit 1 ;; esac\nexec "%s" "$@"\n' "$ARB_TRUSTED_ROOT" "$SYNC" > "$T/stubs/sync"
  reserve_slice ep/s2/a1
  [ "$status" -eq 1 ]
  [[ "$stderr" == *"uncertain commit"* ]]
  [ -z "$(find "$ARB_TRUSTED_ROOT" -name '.arb-admission.*')" ]
}

@test "a review appearing after its slice was released is still found under the slice run" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z; age ep/s1/a1/review 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  R=44444444-4444-4444-8444-444444444444
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:09Z
  echo '[]' > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1 ]
  [ "$(jq -r '.reservations[0] | [.token, .parent_run] | join(" ")' "$REC")" = "ep/s1/a1/review $C" ]
  jq -nc --arg r "$R" --arg p "$C" '[{id:$r, workflowName:"ARB-review", state:"completed", parentInstanceId:$p}]' \
    > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  vars "$R" ep/s1/a1/review
  inst "$R" ARB-review completed 2026-12-04T10:00:20Z
  adm --sweep
  [ "$(j '.released | map(.token) | join(",")')" = ep/s1/a1/review ]
}

@test "restoring an unbound token whose own lookup finds another run is refused, even when that run is terminal" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  A=22222222-2222-4222-8222-222222222222; B=33333333-3333-4333-8333-333333333333
  children "$P" "$A"; vars "$A" ep/s1/a1
  inst "$A" ARB-slice completed 2026-12-04T10:00:05Z
  inst "$B" ARB-slice failed 2026-12-04T10:00:05Z; vars "$B" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$B" --limit 6
  [ "$status" -eq 2 ]
  [ "$(jq -r '.reservations[0] | [.token, (.run // "none")] | join(" ")' "$REC")" = "ep/s1/a1 none" ]
  inst "$A" ARB-slice failed 2026-12-04T10:00:05Z
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$A" --limit 6
  [ "$(j .restored)" = true ]
  [ "$(jq -r '.reservations[0] | [.run, (.retry_pending != null)] | join(" ")' "$REC")" = "$A true" ]
}

@test "a restore needs the run failed now; an active run gets no authorization" {
  C=22222222-2222-4222-8222-222222222222
  vars "$C" ep/s1/a1
  for st in running queued waiting paused completed cancelled; do
    inst "$C" ARB-slice "$st" 2026-12-04T10:00:00Z
    adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
    [ "$status" -eq 1 ]
  done
  [ ! -e "$REC" ]
}

@test "a restore that adds nothing still needs the count within a lowered limit" {
  for t in a b c; do adm --reserve --workflow ARB-fix --token "h-$t" --limit 6; done
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(j .restored)" = true ]
  jq '.reservations[3].retry_pending = null' "$REC" > "$T/r" && mv "$T/r" "$REC"
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 3
  [ "$(j .restored)" = false ]
  [ "$(j .count)" = 4 ]
}

@test "a review released by hand with no run is restored with its slice, only with room for both" {
  reserve_slice ep/s1/a1
  adm --release --token ep/s1/a1/review --gen 1
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  children "$P" "$C"
  for t in a b c d e; do adm --reserve --workflow ARB-fix --token "h-$t" --limit 6; done
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --with-review --limit 6
  [ "$(j .restored)" = false ]
  adm --release --token h-e --gen 1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --with-review --limit 6
  [ "$(j .restored)" = true ]
  [ "$(j '.tokens | join(",")')" = "ep/s1/a1,ep/s1/a1/review" ]
  [ "$(jq -r '[.spent[].token] | index("ep/s1/a1/review") // "gone"' "$REC")" = gone ]
}

@test "malformed list rows (a newline in an id, a row without workflowName) bind nothing" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:05Z
  for extra in '{"id":"22222222-2222-4222-8222-222222222222\n","workflowName":"ARB-slice","parentInstanceId":"11111111-1111-4111-8111-111111111111"}' '{"id":"x"}'; do
    jq -nc --arg c "$C" --arg p "$P" --argjson e "$extra" '[{id:$c, workflowName:"ARB-slice", parentInstanceId:$p}, $e]' \
      > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
    adm --sweep
    [ "$(j '.released | length')" = 0 ]
    [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
    [ "$(j .errors)" -ge 1 ]
  done
}

@test "a run row with a duplicated state key never releases" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice running 2026-12-04T10:00:01Z
  adm --sweep
  [ "$(jq -r '.reservations[0].run' "$REC")" = "$C" ]
  printf '{"id":"%s","workflowName":"ARB-slice","state":"running","state":"completed","updatedAt":"2099-01-01T00:00:00Z"}' "$C" \
    > "$T/srv/_instances_$C.json"
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
}

@test "a token spent on one run is never restored for another" {
  A=22222222-2222-4222-8222-222222222222; B=33333333-3333-4333-8333-333333333333
  printf '{"version":1,"reservations":[],"spent":[{"token":"ep/s1/a1","run":"%s","gen":1}]}' "$A" > "$REC"
  inst "$B" ARB-slice failed 2026-12-04T10:00:00Z; vars "$B" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$B" --limit 6
  [ "$status" -eq 2 ]
  inst "$A" ARB-slice failed 2026-12-04T10:00:00Z; vars "$A" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$A" --limit 6
  [ "$(j .restored)" = true ]
  [ "$(jq -r '.spent | length' "$REC")" = 0 ]
}

@test "a manual release names the generation it checked; a stale one changes nothing" {
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(jq -r '.reservations[0].gen' "$REC")" = 1 ]
  # Checker A reads gen 1; meanwhile B releases and restores the token.
  adm --release --token ep/s1/a1 --gen 1
  [ "$status" -eq 0 ]
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(j .restored)" = true ]
  [ "$(jq -r '.reservations[0].gen' "$REC")" = 2 ]
  cp "$REC" "$T/before"
  adm --release --token ep/s1/a1 --gen 1
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
  adm --sweep
  [ "$(j '.held[0].gen')" = 2 ]
}

@test "a /review token is only ever a run's own review: reserve and restore refuse it" {
  adm --reserve --workflow ARB-fix --token t/review --limit 6
  [ "$status" -eq 2 ]
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-review failed 2026-12-04T10:00:00Z; vars "$C" t/review
  adm --restore --workflow ARB-review --token t/review --run "$C" --limit 6
  [ "$status" -eq 2 ]
  [ ! -e "$REC" ]
}

@test "a pending restore replayed after the retry started is still acknowledged" {
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(j .restored)" = true ]
  cp "$REC" "$T/before"
  for st in queued running waiting; do
    inst "$C" ARB-slice "$st" 2099-01-01T00:00:00Z
    adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
    [ "$status" -eq 0 ]
    [ "$(j '[.restored, .already] | map(tostring) | join(" ")')" = "false true" ]
  done
  cmp "$REC" "$T/before"
}

@test "a failing local count authorizes nothing and changes nothing" {
  for t in a b c d e f; do adm --reserve --workflow ARB-fix --token "h-$t" --limit 6; done
  cp "$REC" "$T/before"
  REALJQ="$(readlink -f "$T/bin/jq")"
  for prog in '.reservations | length' 'length'; do
    printf '#!/bin/sh\nfor a; do [ "$a" = "%s" ] && exit 3; done\nexec %s "$@"\n' "$prog" "$REALJQ" > "$T/stubs/jq"
    chmod +x "$T/stubs/jq"
    adm --reserve --workflow ARB-fix --token h-g --limit 6
    [ "$status" -eq 1 ]
  done
  printf '#!/bin/sh\nfor a; do [ "$a" = ".reservations | length" ] && exit 3; done\nexec %s "$@"\n' "$REALJQ" > "$T/stubs/jq"
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$status" -eq 1 ]
  rm "$T/stubs/jq"
  cmp "$REC" "$T/before"
}

@test "a failing token comparison in discovery binds nothing" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2026-12-04T10:00:05Z
  REALJQ="$(readlink -f "$T/bin/jq")"
  # A failing comparison that still prints "true", and one that prints junk.
  for fault in 'echo true; exit 3' 'echo null; exit 0'; do
    printf '#!/bin/sh\nfor a; do [ "$a" = ".arb_launch == \\$t" ] && { %s; }; done\nexec %s "$@"\n' "$fault" "$REALJQ" > "$T/stubs/jq"
    chmod +x "$T/stubs/jq"
    adm --sweep
    rm "$T/stubs/jq"
    [ "$(j '.released | length')" = 0 ]
    [ "$(jq -r '.reservations[0].run // "unbound"' "$REC")" = unbound ]
    [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
    [ "$(j .errors)" -ge 1 ]
  done
}

@test "a restore renews a held, unbound review: a release checked before it is stale" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z
  adm --sweep
  [ "$(j '.held | map(select(.token == "ep/s1/a1/review")) | .[0].gen')" = 1 ]
  # The checker proved no review exists at gen 1; the restore lands first.
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --with-review --limit 6
  [ "$(j .restored)" = true ]
  [ "$(jq -r '.reservations[] | select(.token == "ep/s1/a1/review") | .gen' "$REC")" = 2 ]
  cp "$REC" "$T/before"
  adm --release --token ep/s1/a1/review --gen 1
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
}

@test "a parent-scoped row naming another parent makes the list unusable" {
  reserve_slice ep/s1/a1
  age ep/s1/a1 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  vars "$C" ep/s1/a1; inst "$C" ARB-slice completed 2026-12-04T10:00:05Z
  for row in '{"parentInstanceId":"99999999-9999-4999-8999-999999999999"}' '{}'; do
    jq -nc --arg c "$C" --argjson r "$row" '[{id:$c, workflowName:"ARB-slice", state:"completed"} + $r]' \
      > "$T/srv/_instances_parent_${P}_limit_500_includeDismissed_true.json"
    adm --sweep
    [ "$(j '.released | length')" = 0 ]
    [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
    [ "$(j .errors)" -ge 1 ]
  done
}

@test "a hand reservation binds only a root run of its workflow" {
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  age hand-1 2026-12-04T10:00:00Z
  H=33333333-3333-4333-8333-333333333333
  jq -nc --arg h "$H" '[{id:$h, workflowName:"ARB-fix", state:"completed", parentInstanceId:"99999999-9999-4999-8999-999999999999"}]' \
    > "$T/srv/_instances_workflowName_ARB-fix_limit_500_includeDismissed_true.json"
  vars "$H" hand-1; inst "$H" ARB-fix completed 2026-12-04T10:00:01Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held[0].reason')" = no_run ]
}

@test "a failing scope or spent lookup fails the command and changes nothing" {
  reserve_slice ep/s1/a1
  REALJQ="$(readlink -f "$T/bin/jq")"
  cp "$REC" "$T/before"
  printf '#!/bin/sh\nfor a; do case "$a" in *".parent_token // \\"\\""*) exit 3 ;; esac; done\nexec %s "$@"\n' "$REALJQ" > "$T/stubs/jq"
  chmod +x "$T/stubs/jq"
  adm --sweep
  [ "$status" -eq 1 ]
  rm "$T/stubs/jq"
  cmp "$REC" "$T/before"
  A=22222222-2222-4222-8222-222222222222; B=33333333-3333-4333-8333-333333333333
  printf '{"version":1,"reservations":[],"spent":[{"token":"ep/s9/a1","run":"%s","gen":1}]}' "$A" > "$REC"
  cp "$REC" "$T/before"
  inst "$B" ARB-slice failed 2026-12-04T10:00:00Z; vars "$B" ep/s9/a1
  # A lookup that fails while printing "false", and one that prints junk.
  for fault in 'echo false; exit 3' 'echo null; exit 0'; do
    printf '#!/bin/sh\nfor a; do [ "$a" = "any(.spent[]; .token == \\$t)" ] && { %s; }; done\nexec %s "$@"\n' "$fault" "$REALJQ" > "$T/stubs/jq"
    chmod +x "$T/stubs/jq"
    adm --restore --workflow ARB-slice --token ep/s9/a1 --run "$B" --limit 6
    [ "$status" -eq 1 ]
    rm "$T/stubs/jq"
    cmp "$REC" "$T/before"
  done
}

@test "a failed clock never clears a retry marker, and never admits" {
  clock 2026-12-04T10:00:00Z
  C=22222222-2222-4222-8222-222222222222
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z; vars "$C" ep/s1/a1
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --limit 6
  [ "$(j .restored)" = true ]
  cp "$REC" "$T/before"
  printf '#!/bin/sh\nexit 1\n' > "$T/stubs/date"
  inst "$C" ARB-slice running 2026-12-04T10:01:00Z
  adm --sweep
  cmp "$REC" "$T/before"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
}

@test "a trusted root this call creates is made durable before admission" {
  export ARB_TRUSTED_ROOT="$T/new/deeper/trusted"
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "%s/sync.log"\nexec "%s" "$@"\n' "$T" "$SYNC" > "$T/stubs/sync"
  chmod +x "$T/stubs/sync"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 0 ]
  grep -qx "$T/new/deeper" "$T/sync.log"
  grep -qx "$T/new/deeper/trusted" "$T/sync.log"
  export ARB_TRUSTED_ROOT="$T/other/trusted"
  printf '#!/bin/sh\ncase "$*" in "%s") exit 1 ;; esac\nexec "%s" "$@"\n' "$T/other" "$SYNC" > "$T/stubs/sync"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 1 ]
  [ ! -e "$ARB_TRUSTED_ROOT/arb-admission.json" ]
}

@test "the root is made durable under the lock, whoever created it, until it is marked" {
  export ARB_TRUSTED_ROOT="$T/pre made/trusted root"
  mkdir -p "$ARB_TRUSTED_ROOT"   # created by another caller that never synced
  printf '#!/bin/sh\ncase "$*" in "%s") exit 1 ;; esac\nprintf "%%s\\n" "$*" >> "%s/sync.log"\nexec "%s" "$@"\n' "$T/pre made" "$T" "$SYNC" > "$T/stubs/sync"
  chmod +x "$T/stubs/sync"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 1 ]
  [ ! -e "$ARB_TRUSTED_ROOT/.arb-root-durable" ]
  [ ! -e "$ARB_TRUSTED_ROOT/arb-admission.json" ]
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "%s/sync.log"\nexec "%s" "$@"\n' "$T" "$SYNC" > "$T/stubs/sync"
  : > "$T/sync.log"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$(j .admitted)" = true ]
  grep -qx "$T/pre made" "$T/sync.log"
  grep -qx "$T" "$T/sync.log"
  grep -qx "$ARB_TRUSTED_ROOT" "$T/sync.log"
  [ -f "$ARB_TRUSTED_ROOT/.arb-root-durable" ]
  : > "$T/sync.log"
  adm --reserve --workflow ARB-fix --token h-2 --limit 6
  ! grep -qx "$T/pre made" "$T/sync.log"
}

@test "a list naming one id twice is unusable" {
  adm --reserve --workflow ARB-fix --token hand-1 --limit 6
  H=33333333-3333-4333-8333-333333333333
  jq -nc --arg h "$H" '[{id:$h, workflowName:"ARB-fix", state:"completed"},
                        {id:$h, workflowName:"ARB-fix", state:"completed", parentInstanceId:"99999999-9999-4999-8999-999999999999"}]' \
    > "$T/srv/_instances_workflowName_ARB-fix_limit_500_includeDismissed_true.json"
  vars "$H" hand-1; inst "$H" ARB-fix completed 2099-01-01T00:00:01Z
  adm --sweep
  [ "$(j '.released | length')" = 0 ]
  [ "$(j '.held[0].reason')" = read_error ]
}

@test "a reservation is stamped after the admission reads, not before" {
  clock 2026-12-04T10:00:00Z
  printf '#!/bin/sh\ncase "$1" in _instances_state_paused*) echo 2026-12-04T10:07:00Z > "%s/now" ;; esac\n' "$T" > "$T/onget"
  chmod +x "$T/onget"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$(j .admitted)" = true ]
  [ "$(jq -r '.reservations[0].written_at' "$REC")" = 2026-12-04T10:07:00Z ]
}

@test "failing sweep bookkeeping fails before saving; a failing result after a save is reported as uncertain" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2099-01-01T00:00:01Z
  cp "$REC" "$T/before"
  REALJQ="$(readlink -f "$T/bin/jq")"
  for prog in '.reservations[] | select(.run == null and .token != $s) | .token' \
              '.[$t] = $r' \
              '. + [{token: $t, run: $r, state: $s}]'; do
    printf '%s' "$prog" > "$T/badprog"
    printf '#!/bin/sh\nfor a; do [ "$a" = "$(cat "%s/badprog")" ] && exit 3; done\nexec %s "$@"\n' "$T" "$REALJQ" > "$T/stubs/jq"
    chmod +x "$T/stubs/jq"
    adm --sweep
    [ "$status" -eq 1 ]
    rm "$T/stubs/jq"
    cmp "$REC" "$T/before"
  done
  printf '%s' 'admitted: true, already: false' > "$T/badprog"
  printf '#!/bin/sh\nfor a; do case "$a" in *"$(cat "%s/badprog")"*) exit 3 ;; esac; done\nexec %s "$@"\n' "$T" "$REALJQ" > "$T/stubs/jq"
  chmod +x "$T/stubs/jq"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  rm "$T/stubs/jq"
  [ "$status" -eq 1 ]
  [[ "$stderr" == *uncertain* ]]
  jq -e 'any(.reservations[]; .token == "h-1")' "$REC"
}

@test "a restore before any sweep bound the slice gives its held review the parent run at once" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice failed 2026-12-04T10:00:00Z
  adm --restore --workflow ARB-slice --token ep/s1/a1 --run "$C" --with-review --limit 6
  [ "$(j .restored)" = true ]
  [ "$(jq -r '.reservations[] | select(.token == "ep/s1/a1/review") | .parent_run' "$REC")" = "$C" ]
}

@test "a review under an unproven parent run is malformed and never released" {
  C=22222222-2222-4222-8222-222222222222; R=44444444-4444-4444-8444-444444444444
  printf '{"version":1,"reservations":[{"token":"t","workflow":"ARB-slice","parent":null,"parent_token":null,"parent_run":null,"run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1},{"token":"t/review","workflow":"ARB-review","parent":null,"parent_token":"t","parent_run":"%s","run":null,"written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' "$C" > "$REC"
  jq -nc --arg r "$R" --arg p "$C" '[{id:$r, workflowName:"ARB-review", state:"completed", parentInstanceId:$p}]' \
    > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  vars "$R" t/review; inst "$R" ARB-review completed 2099-01-01T00:00:00Z
  cp "$REC" "$T/before"
  adm --sweep
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
}

@test "an orphan spent review cannot suppress a restored review's slot" {
  D=33333333-3333-4333-8333-333333333333
  printf '{"version":1,"reservations":[],"spent":[{"token":"ep/s2/a1/review","run":"66666666-6666-4666-8666-666666666666","gen":1}]}' > "$REC"
  inst "$D" ARB-slice failed 2026-12-04T10:00:00Z; vars "$D" ep/s2/a1
  cp "$REC" "$T/before"
  adm --restore --workflow ARB-slice --token ep/s2/a1 --run "$D" --with-review --limit 6
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
}

@test "the durability marker never survives a failed sync" {
  printf '#!/bin/sh\ncase "$*" in *.arb-root-durable.new) exit 1 ;; esac\nexec "%s" "$@"\n' "$SYNC" > "$T/stubs/sync"
  chmod +x "$T/stubs/sync"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 1 ]
  [ ! -e "$ARB_TRUSTED_ROOT/.arb-root-durable" ]
  printf '#!/bin/sh\ncase "$*" in "%s") exit 1 ;; esac\nexec "%s" "$@"\n' "$ARB_TRUSTED_ROOT" "$SYNC" > "$T/stubs/sync"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 1 ]
  [ ! -e "$ARB_TRUSTED_ROOT/.arb-root-durable" ]
  [ ! -e "$REC" ]
}

@test "a failing report clock fails the sweep before its release is saved" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2099-01-01T00:00:01Z
  cp "$REC" "$T/before"
  REALDATE="$(readlink -f "$T/bin/date")"
  printf '#!/bin/sh\n[ "$*" = "-u +%%s" ] && exit 1\nexec %s "$@"\n' "$REALDATE" > "$T/stubs/date"
  chmod +x "$T/stubs/date"
  adm --sweep
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
  rm "$T/stubs/date"
  adm --sweep
  [ "$(j '.released | length')" = 1 ]
}

@test "value options are given once and never empty" {
  for args in "--parent ''" "--parent $P --parent $P" "--token a --token b" "--workflow ''" "--with-review --with-review"; do
    eval "adm --reserve --workflow ARB-fix --token h-1 --limit 6 $args"
    [ "$status" -eq 2 ]
  done
  [ ! -e "$REC" ]
}

@test "two tokens bound to one run are malformed; nothing is released" {
  C=22222222-2222-4222-8222-222222222222
  printf '{"version":1,"reservations":[{"token":"a","workflow":"ARB-fix","parent":null,"parent_token":null,"parent_run":null,"run":"%s","written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1},{"token":"b","workflow":"ARB-fix","parent":null,"parent_token":null,"parent_run":null,"run":"%s","written_at":"2026-12-04T10:00:00Z","retry_pending":null,"gen":1}],"spent":[]}' "$C" "$C" > "$REC"
  inst "$C" ARB-fix completed 2099-01-01T00:00:00Z
  cp "$REC" "$T/before"
  adm --sweep
  [ "$status" -eq 1 ]
  cmp "$REC" "$T/before"
}

@test "a calendar check that fails while printing true stamps nothing" {
  REALJQ="$(readlink -f "$T/bin/jq")"
  printf '%s' '$n | (try (fromdateiso8601 | todate) catch "") == $n' > "$T/badprog"
  printf '#!/bin/sh\nfor a; do [ "$a" = "$(cat "%s/badprog")" ] && { echo true; exit 3; }; done\nexec %s "$@"\n' "$T" "$REALJQ" > "$T/stubs/jq"
  chmod +x "$T/stubs/jq"
  adm --reserve --workflow ARB-fix --token h-1 --limit 6
  [ "$status" -eq 1 ]
  [ ! -e "$REC" ]
}

@test "a release decision that fails or is unknown releases nothing and is counted" {
  reserve_slice ep/s1/a1
  C=22222222-2222-4222-8222-222222222222
  children "$P" "$C"; vars "$C" ep/s1/a1
  inst "$C" ARB-slice completed 2099-01-01T00:00:01Z
  echo '[]' > "$T/srv/_instances_parent_${C}_limit_500_includeDismissed_true.json"
  REALJQ="$(readlink -f "$T/bin/jq")"
  for fault in 'echo release:completed; exit 3' 'echo release:bogus; exit 0' 'echo hold:bogus; exit 0'; do
    printf '#!/bin/sh\nfor a; do case "$a" in *"release:"*) { %s; } ;; esac; done\nexec %s "$@"\n' "$fault" "$REALJQ" > "$T/stubs/jq"
    chmod +x "$T/stubs/jq"
    adm --sweep
    rm "$T/stubs/jq"
    [ "$status" -eq 0 ]
    [ "$(j '.released | length')" = 0 ]
    [ "$(j '.held | map(select(.token == "ep/s1/a1")) | .[0].reason')" = read_error ]
    [ "$(j .errors)" = 1 ]
  done
  adm --sweep
  [ "$(j '.released[0] | [.token, .state] | join(" ")')" = "ep/s1/a1 completed" ]
}
