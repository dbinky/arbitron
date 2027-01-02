#!/usr/bin/env bats
# Tests for scripts/ops/promote-prod.sh, the first version (build-only, never
# acts on prod). Design: docs/designs/2026-12-09-promote-prod.md.

load ../arb/clean-tmp

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  export PROMOTE_ROOT="$BATS_TEST_TMPDIR/promotions"
  mkdir -p "$PROMOTE_ROOT"
  D="$BATS_TEST_TMPDIR/disposable"
  mkdir -p "$D"
  unset INVOCATION_ID
}

no_journal() { ! compgen -G "$PROMOTE_ROOT/*/state.json" >/dev/null; }

# --- target and refusals ------------------------------------------------------

@test "run against prod refuses, naming the change-set rehearsal and the exclusive-window decision" {
  run "$SCRIPT" run --target prod --approve "$(printf 'a%.0s' {1..64})"
  [ "$status" -ne 0 ]
  [[ "$output" == *"change-set rehearsal"* ]]
  [[ "$output" == *"exclusive-window"* ]]
  no_journal
}

@test "recover against prod refuses before reading any journal" {
  mkdir -p "$PROMOTE_ROOT/p1"
  printf 'not json' > "$PROMOTE_ROOT/p1/state.json"
  chmod 000 "$PROMOTE_ROOT/p1/state.json"
  run "$SCRIPT" recover --target prod
  chmod 600 "$PROMOTE_ROOT/p1/state.json"
  [ "$status" -ne 0 ]
  [[ "$output" == *"change-set rehearsal"* ]]
  [[ "$output" != *"state.json"* ]]
}

@test "a change set is refused" {
  run "$SCRIPT" run --target "disposable:$D" --foreground --change-set "$BATS_TEST_TMPDIR/cs"
  [ "$status" -ne 0 ]
  [[ "$output" == *"change set"* ]]
  no_journal
}

@test "a competing run is refused" {
  exec 8> "$PROMOTE_ROOT/.promote.lock"
  flock -n 8
  run "$SCRIPT" run --target "disposable:$D" --foreground
  exec 8>&-
  [ "$status" -ne 0 ]
  [[ "$output" == *"another promotion"* ]]
  no_journal
}

@test "the promotion lock leaves descriptors 9 and 7, which a dev rehearsal passes in, open" {
  lib
  exec 9> "$BATS_TEST_TMPDIR/dev.lock" 7> "$BATS_TEST_TMPDIR/container.lock"
  take_lock
  [ "$(readlink /proc/self/fd/9)" = "$BATS_TEST_TMPDIR/dev.lock" ]
  [ "$(readlink /proc/self/fd/7)" = "$BATS_TEST_TMPDIR/container.lock" ]
  exec 9>&- 7>&-
}

@test "run outside the transient unit is refused without --foreground" {
  run "$SCRIPT" run --target "disposable:$D"
  [ "$status" -ne 0 ]
  [[ "$output" == *"systemd-run"* ]]
  no_journal
}

@test "an unknown subcommand or target is refused" {
  run "$SCRIPT" frobnicate --target prod
  [ "$status" -ne 0 ]
  [[ "$output" == *"usage"* ]]
  run "$SCRIPT" run --target staging --foreground
  [ "$status" -ne 0 ]
  [[ "$output" == *"target"* ]]
}

# --- the journal --------------------------------------------------------------

# lib: source the script's functions into the test shell, with a promotion
# directory and a stub bin directory first on PATH.
lib() {
  export PROMOTE_DIR="$PROMOTE_ROOT/p1"
  mkdir -p "$PROMOTE_DIR"
  STUB="$BATS_TEST_TMPDIR/stub"
  mkdir -p "$STUB"
  PATH="$STUB:$PATH"
  PROMOTE_SOURCE_ONLY=1 source "$SCRIPT"
}

@test "a journal write merges into state.json and names the phase" {
  lib
  journal_set hold '{"flag":{"path":"/x"}}'
  journal_set pause '{"owned":["a"]}'
  [ "$(journal_get .phase)" = pause ]
  [ "$(journal_get .flag.path)" = /x ]
  [ "$(journal_get '.owned[0]')" = a ]
}

@test "a journal write killed before its rename leaves the previous state whole" {
  lib
  journal_set hold '{"n":1}'
  printf '#!/bin/sh\nkill -9 $PPID\n' > "$STUB/mv"; chmod +x "$STUB/mv"; hash -r
  ( journal_set pause '{"n":2}' ) || true
  rm "$STUB/mv"
  jq -e '.n == 1 and .phase == "hold"' "$PROMOTE_DIR/state.json"
}

@test "a journal write killed after its rename leaves the new state whole" {
  lib
  journal_set hold '{"n":1}'
  printf '#!/bin/sh\n/bin/mv "$@"; kill -9 $PPID\n' > "$STUB/mv"; chmod +x "$STUB/mv"; hash -r
  ( journal_set pause '{"n":2}' ) || true
  rm "$STUB/mv"
  jq -e '.n == 2 and .phase == "pause"' "$PROMOTE_DIR/state.json"
}

@test "a journal write syncs the new file, renames it, then syncs the directory" {
  lib
  for t in sync mv; do
    printf '#!/bin/sh\necho "%s $*" >> "%s/calls"\nexec /bin/%s "$@"\n' "$t" "$BATS_TEST_TMPDIR" "$t" > "$STUB/$t"; chmod +x "$STUB/$t"
  done
  journal_set hold '{}'
  run cat "$BATS_TEST_TMPDIR/calls"
  [ "${lines[0]}" = "sync $PROMOTE_DIR/state.json.tmp" ]
  [ "${lines[1]}" = "mv -f $PROMOTE_DIR/state.json.tmp $PROMOTE_DIR/state.json" ]
  [ "${lines[2]}" = "sync $PROMOTE_DIR" ]
  [ "${#lines[@]}" -eq 3 ]
}

@test "a journal patch that is not a JSON object is refused and changes nothing" {
  lib
  journal_set hold '{"n":1}'
  run journal_set pause 'not json'
  [ "$status" -ne 0 ]
  jq -e '.n == 1 and .phase == "hold"' "$PROMOTE_DIR/state.json"
  run journal_set pause '[1]'
  [ "$status" -ne 0 ]
}

@test "intents and answers are appended in order and kept across phases" {
  lib
  intent pause i1
  answer pause i1 200 abc
  intent resume i1
  journal_set drain '{}'
  [ "$(journal_get '.intents | length')" = 3 ]
  [ "$(journal_get '.intents[0] | "\(.kind) \(.op) \(.instance)"')" = "intent pause i1" ]
  [ "$(journal_get '.intents[1] | "\(.kind) \(.code) \(.body)"')" = "answer 200 abc" ]
  [ "$(journal_get '.intents[2].op')" = resume ]
}

# --- the artifact -------------------------------------------------------------

# mkbuild <builds-dir> <sha>: a staged build whose kept SHA256SUMS lists its
# binaries, as arbdev.sh keeps them. Prints the server binary's digest.
mkbuild() {
  local d="$1/$2"
  mkdir -p "$d"
  printf 'server %s\n' "$2" > "$d/arbitron"; printf 'cli %s\n' "$2" > "$d/arb"
  chmod +x "$d/arbitron" "$d/arb"
  ( cd "$d" && sha256sum arbitron arb > SHA256SUMS )
  sha256sum < "$d/arbitron" | cut -d' ' -f1
}

@test "an artifact matching its checksums and the approval binds, printing its digest" {
  lib
  dg="$(mkbuild "$BATS_TEST_TMPDIR/builds" s1)"
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 "$dg"
  [ "$status" -eq 0 ]
  [ "$output" = "$dg" ]
}

@test "an artifact whose binary differs from its kept SHA256SUMS is refused" {
  lib
  dg="$(mkbuild "$BATS_TEST_TMPDIR/builds" s1)"
  printf 'tampered\n' >> "$BATS_TEST_TMPDIR/builds/s1/arbitron"
  dg2="$(sha256sum < "$BATS_TEST_TMPDIR/builds/s1/arbitron" | cut -d' ' -f1)"
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 "$dg2"
  [ "$status" -ne 0 ]
  [[ "$output" == *"SHA256SUMS"* ]]
}

@test "an artifact not matching --approve is refused" {
  lib
  mkbuild "$BATS_TEST_TMPDIR/builds" s1 >/dev/null
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 "$(printf 'b%.0s' {1..64})"
  [ "$status" -ne 0 ]
  [[ "$output" == *"approved"* ]]
}

@test "an approval that is not a lowercase sha256 is refused" {
  lib
  dg="$(mkbuild "$BATS_TEST_TMPDIR/builds" s1)"
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 "${dg^^}"
  [ "$status" -ne 0 ]
  [[ "$output" == *"lowercase sha256"* ]]
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 ""
  [ "$status" -ne 0 ]
  [[ "$output" == *"lowercase sha256"* ]]
}

@test "an artifact with no kept SHA256SUMS is refused" {
  lib
  dg="$(mkbuild "$BATS_TEST_TMPDIR/builds" s1)"
  rm "$BATS_TEST_TMPDIR/builds/s1/SHA256SUMS"
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 "$dg"
  [ "$status" -ne 0 ]
  [[ "$output" == *"no kept SHA256SUMS"* ]]
}

@test "a SHA256SUMS listing the binary twice is refused" {
  lib
  dg="$(mkbuild "$BATS_TEST_TMPDIR/builds" s1)"
  printf '%s  arbitron\n' "$(printf 'c%.0s' {1..64})" >> "$BATS_TEST_TMPDIR/builds/s1/SHA256SUMS"
  run bind_artifact "$BATS_TEST_TMPDIR/builds" s1 "$dg"
  [ "$status" -ne 0 ]
}

@test "the tools check passes with real sqlite3" {
  lib
  run bind_tools
  [ "$status" -eq 0 ]
}

@test "no sqlite3 on PATH refuses before any hold" {
  lib
  for t in jq curl flock sha256sum; do ln -s "$(command -v $t)" "$STUB/$t"; done
  PATH="$STUB" run bind_tools
  [ "$status" -ne 0 ]
  [[ "$output" == *"sqlite3"* ]]
  no_journal
}

@test "a sqlite3 that cannot back up a read-only URI is refused" {
  lib
  printf '#!/bin/sh\nexit 1\n' > "$STUB/sqlite3"; chmod +x "$STUB/sqlite3"; hash -r
  run bind_tools
  [ "$status" -ne 0 ]
  [[ "$output" == *"sqlite3"* ]]
}

@test "a missing tool other than sqlite3 is refused by name" {
  lib
  for t in jq curl sqlite3 sha256sum mktemp rm tr; do ln -s "$(command -v $t)" "$STUB/$t"; done
  PATH="$STUB" run bind_tools
  [ "$status" -ne 0 ]
  [[ "$output" == *"flock is not on PATH"* ]]
}

# --- the canaries -------------------------------------------------------------

# activate <builds-dir> <sha> <activation>: builds/active.json as arbdev.sh
# writes it after a healthy deploy.
activate() {
  local b="$1" sha="$2"
  [ -f "$b/$sha/BUILD.json" ] || printf '{"source":"ci"}\n' > "$b/$sha/BUILD.json"
  jq -n --arg sha "$sha" --arg b "$(sha256sum < "$b/$sha/BUILD.json" | cut -d' ' -f1)" --arg act "$3" --arg at "${4:-2026-12-09T09:00:00Z}" \
    '{sha: $sha, build: $b, activation: $act, activated_at: $at}' > "$b/active.json"
}

# report <builds-dir> <sha> <stamp> <started_by> [pass] [activation] [sha-field] [build-field]:
# one canary report as run_canary keeps it.
report() {
  local b="$1" sha="$2" act
  act="${6:-$(jq -r .activation "$b/active.json")}"
  mkdir -p "$b/$sha/canary"
  jq -n --arg sha "${7:-$sha}" --arg b "${8:-$(sha256sum < "$b/$sha/BUILD.json" | cut -d' ' -f1)}" --arg act "$act" \
    --arg by "$4" --argjson pass "${5:-true}" \
    '{pass: $pass, sha: $sha, build: $b, activation: $act, started_by: $by}' > "$b/$sha/canary/$3-1-1.json"
}

A1=11111111-1111-1111-1111-111111111111
A2=22222222-2222-2222-2222-222222222222

canaried() { # canaried: build s1, active as A1, both canaries passing
  B="$BATS_TEST_TMPDIR/builds"
  mkbuild "$B" s1 >/dev/null
  activate "$B" s1 "$A1"
  report "$B" s1 20261209T100000Z post-deploy
  report "$B" s1 20261209T160000Z timer
}

@test "a post-deploy canary and a later timer canary of the current activation bind" {
  lib; canaried
  run bind_canaries "$B" s1
  [ "$status" -eq 0 ]
}

@test "one canary report is not enough" {
  lib; canaried
  rm "$B/s1/canary/20261209T160000Z-1-1.json"
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"timer"* ]]
}

@test "a manual canary does not count" {
  lib; canaried
  rm "$B/s1/canary/20261209T160000Z-1-1.json"
  report "$B" s1 20261209T170000Z manual
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

@test "a failing canary does not count" {
  lib; canaried
  report "$B" s1 20261209T160000Z timer false
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

@test "another build's report does not count" {
  lib; canaried
  report "$B" s1 20261209T160000Z timer true "" s2
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

@test "a redeploy of identical bytes: the old activation's canaries no longer count" {
  lib; canaried
  activate "$B" s1 "$A2"
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
  report "$B" s1 20261209T180000Z post-deploy
  report "$B" s1 20261209T190000Z timer
  run bind_canaries "$B" s1
  [ "$status" -eq 0 ]
}

@test "a timer report older than the post-deploy one does not count" {
  lib; canaried
  rm "$B"/s1/canary/*.json
  report "$B" s1 20261209T090000Z timer
  report "$B" s1 20261209T100000Z post-deploy
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

@test "a timer report in the same second as the post-deploy one does not count" {
  lib; canaried
  rm "$B"/s1/canary/*.json
  report "$B" s1 20261209T100000Z post-deploy
  report "$B" s1 20261209T100000Z-9 timer
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

@test "canaries of a build that is not the active one do not bind" {
  lib; canaried
  mkbuild "$B" s2 >/dev/null
  activate "$B" s2 "$A1"
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"active"* ]]
}

@test "a BUILD.json changed since activation does not bind" {
  lib; canaried
  printf '{"source":"other"}\n' > "$B/s1/BUILD.json"
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

# one_bad <post-deploy args...> -- <timer args...>: only these two reports
# exist (args after <started_by> as for report); binding must refuse.
one_bad() {
  rm -f "$B"/s1/canary/*.json
  local post=() tim=()
  while [ "$1" != -- ]; do post+=("$1"); shift; done; shift
  tim=("$@")
  report "$B" s1 20261209T100000Z "${post[@]}"
  report "$B" s1 20261209T160000Z "${tim[@]}"
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
}

@test "each field of the post-deploy report is checked" {
  lib; canaried
  one_bad post-deploy false -- timer
  one_bad post-deploy true "" s2 -- timer
  one_bad post-deploy true "$A2" -- timer
  one_bad post-deploy true "" "" "$(printf 'd%.0s' {1..64})" -- timer
  one_bad manual -- timer
}

@test "each field of the timer report is checked" {
  lib; canaried
  one_bad post-deploy -- timer true "$A2"
  one_bad post-deploy -- timer true "" "" "$(printf 'd%.0s' {1..64})"
}

@test "an active.json naming another BUILD.json does not bind, even with reports of the new one" {
  lib; canaried
  printf '{"source":"other"}\n' > "$B/s1/BUILD.json"
  rm -f "$B"/s1/canary/*.json
  report "$B" s1 20261209T100000Z post-deploy
  report "$B" s1 20261209T160000Z timer
  run bind_canaries "$B" s1
  [ "$status" -ne 0 ]
  [[ "$output" == *"active"* ]]
}

# --- the flag -----------------------------------------------------------------

# unit [env] [envfile-lines] [config-lines]: a stub systemctl whose
# `show <unit>` reports a unit like prod's: an EnvironmentFile, an
# Environment, and ExecStart naming --config.
unit() {
  U="$BATS_TEST_TMPDIR/unit"; mkdir -p "$U"
  printf '%s\n' "${2:-}" > "$U/arbitron.env"
  printf '%s\n' "${3:-}" > "$U/config.yaml"
  printf 'Environment=HOME=%s %s\n' "$BATS_TEST_TMPDIR" "${1:-}" > "$U/env.line"
  mkdir -p "$U/bin"; printf 'server binary\n' > "$U/bin/arbitron"
  EXE_DG="$(sha256sum < "$U/bin/arbitron" | cut -d' ' -f1)"
  printf '[Service]\n' > "$U/arbitron.service"
  cat > "$STUB/systemctl" <<SH
#!/bin/sh
[ "\$1" = show ] || exit 1
cat "$U/env.line"
echo "EnvironmentFiles=$U/arbitron.env (ignore_errors=no)"
echo "ExecStart={ path=\${UNIT_PATH:-$U/bin/arbitron} ; argv[]=\${UNIT_ARGV0:-$U/bin/arbitron serve} \${UNIT_ARGS---config $U/config.yaml} ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }"
echo "UnsetEnvironment=\${UNIT_UNSET:-}"
echo "PassEnvironment=\${UNIT_PASS:-}"
echo "MainPID=\${UNIT_PID:-0}"
echo "ExecMainStartTimestamp=\${UNIT_START:-}"
echo "FragmentPath=$U/arbitron.service"
echo "DropInPaths=\${UNIT_DROPINS:-}"
echo "NeedDaemonReload=\${UNIT_RELOAD:-no}"
echo "User=nobody"
SH
  chmod +x "$STUB/systemctl"; hash -r
}

@test "a ~ flag path is refused" {
  lib
  run check_flag_path "~/.arbitron/maintenance" "$HOME/.arbitron/maintenance"
  [ "$status" -ne 0 ]
  [[ "$output" == *"literal ~"* ]]
  run check_flag_path "/srv/~/maintenance" "/srv/~/maintenance"
  [ "$status" -ne 0 ]
  [[ "$output" == *"literal ~"* ]]
}

@test "a relative or wrong flag path is refused, the expected one passes" {
  lib
  run check_flag_path ".arbitron/maintenance" ".arbitron/maintenance"
  [ "$status" -ne 0 ]
  [[ "$output" == *"not absolute"* ]]
  run check_flag_path "/tmp/maintenance" "$HOME/.arbitron/maintenance"
  [ "$status" -ne 0 ]
  [[ "$output" == *"not $HOME/.arbitron/maintenance"* ]]; [[ "$output" != *"/tmp/maintenance"* ]]
  run check_flag_path "" "$HOME/.arbitron/maintenance"
  [ "$status" -ne 0 ]
  run check_flag_path "$HOME/.arbitron/maintenance" "$HOME/.arbitron/maintenance"
  [ "$status" -eq 0 ]
}

@test "the flag is created exclusively, recorded first, and carries the promotion id" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 "promote s1"
  jq -e '.promotion_id == "p1" and .build == "s1" and .reason == "promote s1" and (.started_at | length > 0) and (has("token_id") | not)' "$F"
  [ "$(journal_get .flag.path)" = "$F" ]
  [ "$(journal_get .flag.digest)" = "$(sha256sum < "$F" | cut -d' ' -f1)" ]
  [ "$(journal_get .flag.created)" = true ]
}

@test "an existing flag is never replaced" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  printf 'operator hold\n' > "$F"
  run flag_create "$F" p1 s1 x
  [ "$status" -ne 0 ]
  [ "$(cat "$F")" = "operator hold" ]
  [ "$(journal_get .flag.created)" != true ]
}

@test "our own flag is removed; a flag carrying another promotion id is never removed" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  flag_remove_own "$F" p1
  [ ! -e "$F" ]
  rm "$PROMOTE_DIR/state.json"
  flag_create "$F" p1 s1 x
  jq -c '.promotion_id = "p2"' "$F" > "$F.n"; mv "$F.n" "$F"
  before="$(cat "$F")"
  run flag_remove_own "$F" p1
  [ "$status" -ne 0 ]
  [ "$(cat "$F")" = "$before" ]
}

@test "a flag whose bytes changed is never removed, even with our id" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  jq -c '.reason = "edited"' "$F" > "$F.n"; mv "$F.n" "$F"
  before="$(cat "$F")"
  run flag_remove_own "$F" p1
  [ "$status" -ne 0 ]
  [ "$(cat "$F")" = "$before" ]
}

@test "removing an absent flag is refused" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  rm "$F"
  run flag_remove_own "$F" p1
  [ "$status" -ne 0 ]
  [[ "$output" == *"no hold flag"* ]]
}

@test "removal under another promotion id is refused, even with the flag's bytes unchanged" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  run flag_remove_own "$F" p2
  [ "$status" -ne 0 ]
  [[ "$output" == *"not this promotion"* ]]
  [ -e "$F" ]
}

# --- round 1 review: the journal fails closed ------------------------------------

@test "an empty or broken state.json is never treated as empty, and nothing is written over it" {
  lib
  : > "$PROMOTE_DIR/state.json"
  run journal_set hold '{}'
  [ "$status" -ne 0 ]
  [ ! -s "$PROMOTE_DIR/state.json" ]
  printf '{"a":1}{"b":2}\n' > "$PROMOTE_DIR/state.json"
  run intent pause i1
  [ "$status" -ne 0 ]
  [ "$(cat "$PROMOTE_DIR/state.json")" = '{"a":1}{"b":2}' ]
  run answer pause i1 200 x
  [ "$status" -ne 0 ]
  run journal_get .phase
  [ "$status" -ne 0 ]
}

@test "a failing sync or rename fails the write" {
  lib
  journal_set hold '{"n":1}'
  printf '#!/bin/sh\nexit 1\n' > "$STUB/sync"; chmod +x "$STUB/sync"; hash -r
  run journal_set pause '{"n":2}'
  [ "$status" -ne 0 ]
  rm "$STUB/sync"
  printf '#!/bin/sh\nexit 1\n' > "$STUB/mv"; chmod +x "$STUB/mv"; hash -r
  run intent pause i1
  [ "$status" -ne 0 ]
  rm "$STUB/mv"; hash -r
  jq -e '.n == 1' "$PROMOTE_DIR/state.json"
}

@test "journal_write refuses anything but one JSON object" {
  lib
  journal_set hold '{"n":1}'
  for bad in '' 'null' '[1]' '{"a":1}{"b":2}' 'x'; do
    run journal_write "$bad"
    [ "$status" -ne 0 ]
  done
  jq -e '.n == 1' "$PROMOTE_DIR/state.json"
}

# --- round 1 review: the entry point -------------------------------------------

@test "PROMOTE_SOURCE_ONLY does not skip the refusal when the script is executed" {
  PROMOTE_SOURCE_ONLY=1 run "$SCRIPT" run --target prod
  [ "$status" -ne 0 ]
  [[ "$output" == *"refusing to act on prod"* ]]
}

@test "a prod target anywhere refuses, even after another target" {
  run "$SCRIPT" run --target "disposable:$D" --target prod --foreground
  [ "$status" -ne 0 ]
  [[ "$output" == *"refusing to act on prod"* ]]
}

@test "a repeated option is refused" {
  run "$SCRIPT" run --target "disposable:$D" --approve a --approve b --foreground
  [ "$status" -ne 0 ]
  [[ "$output" == *"more than once"* ]]
  no_journal
}

@test "--change-set is refused whatever its value, even empty" {
  run "$SCRIPT" run --target "disposable:$D" --foreground --change-set ""
  [ "$status" -ne 0 ]
  [[ "$output" == *"change set"* ]]
  run "$SCRIPT" run --target "disposable:$D" --foreground --change-set
  [ "$status" -ne 0 ]
  [[ "$output" == *"change set"* ]]
  no_journal
}

# transient <cgroup-unit> <Transient> <InvocationID>: our cgroup, and a stub
# systemctl reporting the unit.
transient() {
  STUB="$BATS_TEST_TMPDIR/stub"; mkdir -p "$STUB"
  printf '0::/system.slice/%s\n' "$1" > "$BATS_TEST_TMPDIR/cgroup"
  printf '#!/bin/sh\necho Transient=%s\necho InvocationID=%s\n' "$2" "$3" > "$STUB/systemctl"; chmod +x "$STUB/systemctl"
  export PROMOTE_CGROUP="$BATS_TEST_TMPDIR/cgroup" PROMOTE_SYSTEMCTL="$STUB/systemctl"
  export INVOCATION_ID=0123456789abcdef0123456789abcdef
}

@test "inside the transient unit, no --foreground is needed" {
  transient arbitron-promote.service yes "$(printf '0123456789abcdef%.0s' 1 2)"
  run "$SCRIPT" run --target "disposable:$D"
  [[ "$output" != *"systemd-run"* ]]
  [[ "$output" == *"not implemented"* ]]
}

@test "a persistent unit of the same name is not the transient unit" {
  transient arbitron-promote.service no "$(printf '0123456789abcdef%.0s' 1 2)"
  run "$SCRIPT" run --target "disposable:$D"
  [ "$status" -ne 0 ]
  [[ "$output" == *"systemd-run"* ]]
}

@test "another invocation of the unit, or another unit's cgroup, is not ours" {
  transient arbitron-promote.service yes ffffffffffffffffffffffffffffffff
  run "$SCRIPT" run --target "disposable:$D"
  [[ "$output" == *"systemd-run"* ]]
  transient other.service yes "$(printf '0123456789abcdef%.0s' 1 2)"
  run "$SCRIPT" run --target "disposable:$D"
  [[ "$output" == *"systemd-run"* ]]
}

@test "a redeploy while the canaries are read fails the binding" {
  lib; canaried
  # jq is called once per report; the stub redeploys (new activation) on the
  # third call, after the activation was read and before the scan ends.
  real_jq="$(command -v jq)"
  cat > "$STUB/jq" <<SH
#!/bin/bash
n=\$(cat "$BATS_TEST_TMPDIR/jqn" 2>/dev/null || echo 0); n=\$((n+1)); echo \$n > "$BATS_TEST_TMPDIR/jqn"
if [ \$n = 3 ]; then "$real_jq" -c '.activation = "$A2"' "$B/active.json" > "$B/a.tmp" && mv "$B/a.tmp" "$B/active.json"; fi
exec "$real_jq" "\$@"
SH
  chmod +x "$STUB/jq"; hash -r
  run bind_canaries "$B" s1
  rm "$STUB/jq"; hash -r
  [ "$status" -ne 0 ]
  [[ "$output" == *"changed"* ]]
}

@test "a directory or a link to one at the flag path is never taken for the flag" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  mkdir "$F"
  run flag_create "$F" p1 s1 x
  [ "$status" -ne 0 ]
  [ -z "$(ls -A "$F")" ]
  rmdir "$F"; mkdir "$BATS_TEST_TMPDIR/d"; ln -s "$BATS_TEST_TMPDIR/d" "$F"
  run flag_create "$F" p1 s1 x
  [ "$status" -ne 0 ]
  [ -z "$(ls -A "$BATS_TEST_TMPDIR/d")" ]
  [ "$(journal_get '.flag // "none"')" = none ]
}

@test "a retried flag_create never overwrites the recorded digest" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  dg="$(journal_get .flag.digest)"
  sleep 1
  run flag_create "$F" p1 s1 x
  [ "$status" -ne 0 ]
  [ "$(journal_get .flag.digest)" = "$dg" ]
  flag_remove_own "$F" p1
  [ ! -e "$F" ]
}

@test "a copy of our flag at another path is never removed" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  cp "$F" "$BATS_TEST_TMPDIR/copy"
  run flag_remove_own "$BATS_TEST_TMPDIR/copy" p1
  [ "$status" -ne 0 ]
  [ -e "$BATS_TEST_TMPDIR/copy" ]
}

@test "a flag replaced while it is checked is left in place" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  # sha256sum runs after the bytes were read: an operator replaces the flag
  # with an identical copy (a new file) at that moment.
  real="$(command -v sha256sum)"
  printf '#!/bin/sh\ncp "%s" "%s.op" && mv -f "%s.op" "%s"\nexec "%s" "$@"\n' "$F" "$F" "$F" "$F" "$real" > "$STUB/sha256sum"
  chmod +x "$STUB/sha256sum"; hash -r
  run flag_remove_own "$F" p1
  rm "$STUB/sha256sum"; hash -r
  [ "$status" -ne 0 ]
  [[ "$output" == *"replaced"* ]]
  [ -e "$F" ]
}

# --- round 1 review: the flag path, as the server resolves it ---------------

@test "a retry after the flag vanished still refuses, keeping the recorded digest" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  dg="$(journal_get .flag.digest)"
  rm "$F"
  sleep 1
  run flag_create "$F" p1 s1 x
  [ "$status" -ne 0 ]
  [[ "$output" == *"already records"* ]]
  [ "$(journal_get .flag.digest)" = "$dg" ]
  [ ! -e "$F" ]
}

@test "a directory appearing at the flag path after the check is never linked into" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  real="$(command -v mktemp)"
  printf '#!/bin/sh\nmkdir -p "%s"\nexec "%s" "$@"\n' "$F" "$real" > "$STUB/mktemp"; chmod +x "$STUB/mktemp"; hash -r
  run flag_create "$F" p1 s1 x
  rm "$STUB/mktemp"; hash -r
  [ "$status" -ne 0 ]
  [ -d "$F" ]
  [ -z "$(ls -A "$F")" ]
  [ "$(journal_get .flag.created)" = false ]
}

# --- round 2 review ------------------------------------------------------------

@test "a flag edited only in its trailing newlines is never removed" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  printf '\n' >> "$F"
  run flag_remove_own "$F" p1
  [ "$status" -ne 0 ]
  [ -e "$F" ]
  truncate -s -2 "$F"
  run flag_remove_own "$F" p1
  [ "$status" -ne 0 ]
  [ -e "$F" ]
}

@test "a flag written in place while it is checked is left in place" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  real="$(command -v sha256sum)"
  # After the snapshot is hashed, rewrite the same bytes in place (same
  # inode, new change time).
  printf '#!/bin/sh\nsleep 0.05; cp "%s" "%s.b"; cat "%s.b" > "%s"\nexec "%s" "$@"\n' "$F" "$F" "$F" "$F" "$real" > "$STUB/sha256sum"
  chmod +x "$STUB/sha256sum"; hash -r
  run flag_remove_own "$F" p1
  rm "$STUB/sha256sum"; hash -r
  [ "$status" -ne 0 ]
  [ -e "$F" ]
}

@test "a failed unlink fails the removal even when the caller tests it" {
  lib
  F="$BATS_TEST_TMPDIR/flag"
  flag_create "$F" p1 s1 x
  printf '#!/bin/sh\nexit 1\n' > "$STUB/rm"; chmod +x "$STUB/rm"; hash -r
  if ( flag_remove_own "$F" p1 ); then ok=1; else ok=0; fi
  /bin/rm -f "$STUB/rm"; hash -r
  [ "$ok" = 0 ]
  [ -e "$F" ]
}

# --- round 3 review ------------------------------------------------------------

# failing_cat <path>: cat fails (status 2) on <path> only.
failing_cat() {
  local real; real="$(command -v cat)"
  printf '#!/bin/sh\nfor a in "$@"; do [ "$a" = "%s" ] && { echo "cat: read error" >&2; exit 2; }; done\nexec "%s" "$@"\n' "$1" "$real" > "$STUB/cat"
  chmod +x "$STUB/cat"; hash -r
}

# --- round 4 review ------------------------------------------------------------

# --- round 5 review ------------------------------------------------------------

# A server "started" a minute from now: every file the test wrote is older.
# A change after the start is simulated by an mtime past it (touch can move
# mtime, not ctime; the ctime check is covered with a stat stub).
started() { date -d '+1 minute' '+%a %Y-%m-%d %H:%M:%S %Z'; }

# resolver: the server built from this tree, whose `config resolve` binds a
# running server's settings (built once per file).
resolver() {
  RESOLVER="$BATS_FILE_TMPDIR/arbitron"
  [ -x "$RESOLVER" ] || (cd "$BATS_TEST_DIRNAME/../.." && go build -o "$RESOLVER" ./cmd/arbitron)
}

# ss <args>: server_settings as promote-prod.sh runs it, under set -euo
# pipefail, in its own process.
ss() {
  bash -c 'set -euo pipefail; PROMOTE_SOURCE_ONLY=1 . "$1"; shift; server_settings "$@"' _ "$SCRIPT" "$@"
}

# fp <digest>: the hold flag path server_settings binds for pid 4242.
fp() {
  local j
  [ -n "${RESOLVER:-}" ] || resolver
  j="$(ss 4242 "$1" "$RESOLVER" "$(date -d "$UNIT_START" +%s)")" || return 1
  jq -r '.queue.holdflagpath' <<< "$j"
}

# running <env-lines> [args...]: a fake /proc entry for pid 4242, started as
# <args> (default: arbitron serve --config $U/config.yaml) with the
# environment <env-lines> (one NAME=VALUE per line); exe is the unit's binary.
running() {
  local e="$1"; shift
  local d="$BATS_TEST_TMPDIR/proc/4242"
  mkdir -p "$d"
  ln -sfn "$U/bin/arbitron" "$d/exe"
  ln -sfn / "$d/root"
  # This script's own mount namespace, and the unit's directory as the
  # working directory (the default ./workspaces resolves there).
  mkdir -p "$d/ns" "$U/workspaces"
  ln -sfn "$(readlink /proc/self/ns/mnt)" "$d/ns/mnt"
  ln -sfn "$U" "$d/cwd"
  if [ $# -eq 0 ]; then set -- "$U/bin/arbitron" serve --config "$U/config.yaml"; fi
  printf '%s\0' "$@" > "$d/cmdline"
  : > "$d/environ"
  while IFS= read -r l; do [ -n "$l" ] && printf '%s\0' "$l" >> "$d/environ"; done <<< "$e"
  export PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" UNIT_PID=4242 UNIT_START="$(started)"
}

@test "a running server's own environment decides, whatever the unit files say now" {
  lib
  # The drop-in that set the override was removed and systemd reloaded: the
  # unit no longer shows it, but the process still has it.
  unit "" "" $'queue:\n  holdflagpath: /srv/expected\n'
  running $'HOME=/srv/home\nARBITRON_QUEUE_HOLDFLAGPATH=/run/arbitron/hold'
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /run/arbitron/hold ]
  running $'HOME=/srv/home\nARBITRON_Queue_HoldFlagPath='
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ -z "$output" ]
  running $'HOME=/srv/home'
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /srv/expected ]
}

@test "a running server that is not the expected binary, or was started otherwise, is unresolved" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  run fp "$(printf 'e%.0s' {1..64})"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the expected server binary"* ]]
  # Arguments serve would refuse, resolve refuses too.
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/config.yaml" --verbose
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"config resolve refused"* ]]
  running $'HOME=/srv/home' "$U/bin/arbitron" migrate
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"was not started as"* ]]
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config config.yaml
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"relative"* ]]
}

@test "two spellings of one loader key resolve in the server's own order" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home\nARBITRON_QUEUE_HOLDFLAGPATH=/a\nARBITRON_queue_holdflagpath=/b'
  run fp "$EXE_DG"; [ "$status" -eq 0 ]; a="$output"
  running $'HOME=/srv/home\nARBITRON_queue_holdflagpath=/b\nARBITRON_QUEUE_HOLDFLAGPATH=/a'
  run fp "$EXE_DG"; [ "$status" -eq 0 ]
  # Reordering the server's entries changes the answer: the order reached it.
  [ "$a" != "$output" ]
}

@test "resolve runs with the server's arguments after serve, its environment alone, in its working directory" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  # Names a shell would misread (its own locals, +=, a hyphen, a repeat)
  # must reach resolve byte for byte, as the server received them.
  running "$(printf 'HOME=/srv/home\nARBITRON_X=1\nresolver=/usr/bin/true\nerr=%s/victim\nARBITRON_Y+=/a\nAPI-KEY=zq9\nD=1\nD=2' "$BATS_TEST_TMPDIR")" "$U/bin/arbitron" serve --config "$U/config.yaml" --mcp-stdio
  r="$BATS_TEST_TMPDIR/rec"; mkdir -p "$r"
  cat > "$STUB/resolver" <<SH
#!/bin/sh
printf '%s\n' "\$@" > "$r/args"; cat /proc/\$\$/environ > "$r/env"; pwd -P > "$r/cwd"
printf '{"config":"$U/config.yaml","server":{"host":"","port":8080,"tls":false},"database":{"path":"/srv/db"},"workspace":{"path":"/srv/ws"},"queue":{"holdflagpath":"/srv/flag"},"auth":{"mode":"local"}}\n'
SH
  chmod +x "$STUB/resolver"
  ARBITRON_LEAK=1 run ss 4242 "$EXE_DG" "$STUB/resolver" "$(date -d "$UNIT_START" +%s)"
  [ "$status" -eq 0 ]
  [ "$(cat "$r/args")" = "$(printf 'config\nresolve\n--config\n%s\n--mcp-stdio' "$U/config.yaml")" ]
  cmp "$r/env" "$PROMOTE_PROC/4242/environ"
  [ ! -e "$BATS_TEST_TMPDIR/victim" ]; [[ "$output" != *zq9* ]]
  [ "$(cat "$r/cwd")" = "$(cd "$U" && pwd -P)" ]
  jq -e '.queue.holdflagpath == "/srv/flag"' <<< "$output"
}

@test "without a server digest, or with an unreadable binary, nothing resolves" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  rm "$PROMOTE_PROC/4242/exe"
  run fp ""
  [ "$status" -ne 0 ]; [[ "$output" == *"server digest"* ]]
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the expected server binary"* ]]
}

@test "a running server whose arguments, environment or working directory cannot be read is unresolved" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  for f in cmdline environ cwd; do
    running $'HOME=/srv/home'
    rm "$PROMOTE_PROC/4242/$f"
    run fp "$EXE_DG"
    [ "$status" -ne 0 ]
  done
}

@test "the server's environment never reaches a command line" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home\nANTHROPIC_API_KEY=zq1'
  # Any env(1) or other program given the variables as arguments would log them.
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "%s/argv.log"\nexec /usr/bin/env "$@"\n' "$BATS_TEST_TMPDIR" > "$STUB/env"
  chmod +x "$STUB/env"; hash -r
  resolver
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "%s/argv.log"\nexec "%s" "$@"\n' "$BATS_TEST_TMPDIR" "$RESOLVER" > "$STUB/res"
  chmod +x "$STUB/res"
  run ss 4242 "$EXE_DG" "$STUB/res" "$(date -d "$UNIT_START" +%s)"
  [ "$status" -eq 0 ]
  ! grep -q zq1 "$BATS_TEST_TMPDIR/argv.log"
}

@test "a variable set twice under one name resolves in the server's own order" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home\nARBITRON_QUEUE_HOLDFLAGPATH=/srv/old\nARBITRON_QUEUE_HOLDFLAGPATH=/srv/new'
  run fp "$EXE_DG"; [ "$status" -eq 0 ]; a="$output"
  running $'HOME=/srv/home\nARBITRON_QUEUE_HOLDFLAGPATH=/srv/new\nARBITRON_QUEUE_HOLDFLAGPATH=/srv/old'
  run fp "$EXE_DG"; [ "$status" -eq 0 ]
  [ "$a" != "$output" ]
}

@test "a resolved setting with a NUL is refused" {
  lib
  unit "" "" $'queue:\n  holdflagpath: "/srv/main\\0tenance"\n'
  running $'HOME=/srv/home'
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"NUL"* ]]
}

@test "env_sets_flag finds the flag variable by the loader's reading of its name, and only it" {
  lib
  e="$BATS_TEST_TMPDIR/environ"
  printf 'HOME=/x\0ARBITRON_queue_HOLDFLAGPATH=\0' > "$e"; run env_sets_flag "$e"; [ "$status" -eq 0 ]
  printf 'HOME=/x\0ARBITRON_QUEUE_HOLDFLAGPATH=/f\0' > "$e"; run env_sets_flag "$e"; [ "$status" -eq 0 ]
  # A newline in the name is another name: the loader reads it as such.
  printf 'ARBITRON_QUEUE_HOLDFLAGPATH\n=x\0' > "$e"; run env_sets_flag "$e"; [ "$status" -ne 0 ]
  printf 'arbitron_QUEUE_HOLDFLAGPATH=x\0ARBITRON_QUEUE_HOLDFLAGPATHX=x\0' > "$e"; run env_sets_flag "$e"; [ "$status" -eq 1 ]
  # The loader maps _ to a dot, so a dotted name is the same key.
  printf 'ARBITRON_queue.holdFlagPath=x\0' > "$e"; run env_sets_flag "$e"; [ "$status" -eq 0 ]
  # The prefix is matched exactly, never through a lowercasing (a locale
  # could fold its I to another letter).
  printf 'ARBITRON_QUEUE_HOLDFLAGPATH=x\0' > "$e"; LC_ALL=C.UTF-8 run env_sets_flag "$e"; [ "$status" -eq 0 ]
  # An environment that cannot be read is not one without the flag.
  chmod 000 "$e"; run env_sets_flag "$e"; [ "$status" -eq 2 ]; chmod 600 "$e"
  run env_sets_flag "$BATS_TEST_TMPDIR/none"; [ "$status" -eq 2 ]
  # A read that fails after the open (an I/O error) is unreadable too.
  run env_sets_flag /proc/self/mem; [ "$status" -eq 2 ]
  # The last entry need not end in a NUL.
  printf 'HOME=/x\0ARBITRON_QUEUE_HOLDFLAGPATH=' > "$e"; run env_sets_flag "$e"; [ "$status" -eq 0 ]
}

@test "a refused flag path is named, not quoted" {
  lib
  run check_flag_path zq2-secret /srv/flag
  [ "$status" -ne 0 ]; [[ "$output" != *zq2* ]]
  run check_flag_path /srv/zq2 /srv/flag
  [ "$status" -ne 0 ]; [[ "$output" != *zq2* ]]
  run check_flag_path '~/zq2' /srv/flag
  [ "$status" -ne 0 ]; [[ "$output" != *zq2* ]]
}

@test "a resolver that prints anything but one JSON object is refused" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  printf '#!/bin/sh\necho "{\\"config\\":\\"%s\\"}"; echo "{\\"config\\":\\"%s\\"}"\n' "$U/config.yaml" "$U/config.yaml" > "$STUB/two"
  chmod +x "$STUB/two"
  run ss 4242 "$EXE_DG" "$STUB/two" "$(date -d "$UNIT_START" +%s)"
  [ "$status" -ne 0 ]; [[ "$output" == *"one JSON object"* ]]
}

@test "the caller's environment never reaches resolve" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  ARBITRON_QUEUE_HOLDFLAGPATH=/leak ARBITRON_CONFIG=/leak run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /srv/flag ]
}

@test "a running server's working directory decides its relative settings" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  resolver
  run ss 4242 "$EXE_DG" "$RESOLVER" "$(date -d "$UNIT_START" +%s)"
  [ "$status" -eq 0 ]
  jq -e --arg w "$(cd "$U/workspaces" && pwd -P)" '.workspace.path == $w' <<< "$output"
}

@test "a setting config resolve refuses stops the binding, and resolve's words are not repeated" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\nQUEUE: {}\n'
  running $'HOME=/srv/home'
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"config resolve refused"* ]]; [[ "$output" != *"differ only in case"* ]]
  # Its errors may name a path the server's environment chose.
  running $'HOME=/srv/home\nARBITRON_CONFIG=/srv/zq3-missing.yaml' "$U/bin/arbitron" serve
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" != *zq3* ]]
}

@test "a running server in another mount namespace, or under another root, is refused" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  ln -sfn 'mnt:[1]' "$PROMOTE_PROC/4242/ns/mnt"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"mount namespace"* ]]
  running $'HOME=/srv/home'
  ln -sfn "$U" "$PROMOTE_PROC/4242/root"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"root"* ]]
  # A chroot into a bind mount of / has the same device and inode as /,
  # but the kernel names its root by the path it was entered at.
  running $'HOME=/srv/home'
  ln -sfn /. "$PROMOTE_PROC/4242/root"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"root"* ]]
  # A root entered at a directory named by a newline reads back as "/\n".
  running $'HOME=/srv/home'
  ln -sfn $'/\n' "$PROMOTE_PROC/4242/root"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"root is not /"* ]]
  running $'HOME=/srv/home'
  rm "$PROMOTE_PROC/4242/ns/mnt"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"mount namespace"* ]]
}

@test "a resolved setting with a newline is refused" {
  lib
  unit "" "" $'queue:\n  holdflagpath: "/srv/a\\nb"\n'
  running $'HOME=/srv/home'
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"newline"* ]]
}

@test "a running server without --config reads ARBITRON_CONFIG, else its HOME's config" {
  lib
  unit "" "" ""
  printf 'queue:\n  holdflagpath: /via/env\n' > "$U/other.yaml"
  running "HOME=$BATS_TEST_TMPDIR"$'\n'"ARBITRON_CONFIG=$U/other.yaml" "$U/bin/arbitron" serve
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /via/env ]
  mkdir -p "$BATS_TEST_TMPDIR/.arbitron"
  printf 'queue:\n  holdflagpath: /via/home\n' > "$BATS_TEST_TMPDIR/.arbitron/config.yaml"
  running "HOME=$BATS_TEST_TMPDIR" "$U/bin/arbitron" serve
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /via/home ]
}

@test "a config edited after the running server started is unresolved" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /srv/flag ]
  printf 'queue:\n  holdflagpath: /srv/edited\n' > "$U/config.yaml"; touch -d '+2 minutes' "$U/config.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"after the running server started"* ]]
}

@test "the target of a linked config edited after the start is unresolved" {
  lib
  unit "" "" ""
  printf 'queue:\n  holdflagpath: /srv/flag\n' > "$U/real.yaml"
  ln -s "$U/real.yaml" "$U/link.yaml"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/link.yaml"
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /srv/flag ]
  printf 'queue:\n  holdflagpath: /srv/edited\n' > "$U/real.yaml"; touch -d '+2 minutes' "$U/real.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"real.yaml changed after"* ]]
}

@test "a config whose change time is after the start is unresolved, whatever its mtime" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  later="$(date -d '+2 minutes' +%s)" now="$(date +%s)"
  printf '#!/bin/sh\ncase "$*" in *config.yaml*) ;; *) exec /usr/bin/stat "$@" ;; esac\nout=""\ncase "$*" in *%%Y*) out="%s" ;; esac\ncase "$*" in *%%Z*) out="${out:+$out }%s" ;; esac\necho "$out"\n' "$now" "$later" > "$STUB/stat"
  chmod +x "$STUB/stat"; hash -r
  run fp "$EXE_DG"
  /bin/rm -f "$STUB/stat"; hash -r
  [ "$status" -ne 0 ]; [[ "$output" == *"after the running server started"* ]]
}

@test "a config changed in the same second the server started says to restart once more" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/flag\n'
  running $'HOME=/srv/home'
  ep="$(( $(date +%s) + 60 ))"
  touch -d "@$ep" "$U/config.yaml"
  UNIT_START="$(date -d "@$ep" '+%a %Y-%m-%d %H:%M:%S %Z')" run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"same second"* ]]
}

@test "a config link repointed after the start is unresolved, even to an older file" {
  lib
  unit "" "" ""
  printf 'queue:\n  holdflagpath: /srv/flag\n' > "$U/a.yaml"
  printf 'queue:\n  holdflagpath: /srv/other\n' > "$U/b.yaml"
  ln -s "$U/a.yaml" "$U/link.yaml"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/link.yaml"
  ln -sfn "$U/b.yaml" "$U/link.yaml"; touch -h -d '+2 minutes' "$U/link.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"link.yaml changed after"* ]]
}

# --- round 7 review ------------------------------------------------------------

@test "a config path through a parent-directory link is unresolved" {
  lib
  unit "" "" ""
  mkdir -p "$U/relA" "$U/relB"
  printf 'queue:\n  holdflagpath: /srv/a\n' > "$U/relA/config.yaml"
  printf 'queue:\n  holdflagpath: /srv/b\n' > "$U/relB/config.yaml"
  ln -s "$U/relA" "$U/current"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/current/config.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"passes through a link"* ]]
  # Through real directories, .. names one file: the loader reads it cleaned.
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/relA/../relB/config.yaml"
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /srv/b ]
}

@test "a running server's flag override with a newline is unresolved" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /srv/x\n'
  running $'HOME=/srv/home'
  printf 'HOME=/srv/home\0ARBITRON_QUEUE_HOLDFLAGPATH=%s\n\0' "$HOME/.arbitron/maintenance" > "$PROMOTE_PROC/4242/environ"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"newline"* ]]
}

# --- the dry run against dev (PR 3) -----------------------------------------------

teardown() {
  local f
  for f in "$BATS_TEST_TMPDIR"/*.pid; do [ -f "$f" ] && kill "$(cat "$f")" 2>/dev/null; done
  clean_test_tmp
}

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }

# fake_api <port> <dir>: the scripted dev API (tests/ops/fake-dev-api.py).
fake_api() {
  mkdir -p "$2"; : > "$2/requests"; [ -f "$2/routes.json" ] || echo '{}' > "$2/routes.json"
  python3 "$BATS_TEST_DIRNAME/fake-dev-api.py" "$1" "$2" > "$2/out" 2>&1 &
  echo $! > "$BATS_TEST_TMPDIR/api-$1.pid"
  for _ in $(seq 50); do grep -q ready "$2/out" 2>/dev/null && return 0; /bin/sleep 0.1; done
  return 1
}

# route <dir> <"METHOD path"> <json-answer>: set one answer in <dir>/routes.json.
route() { local t; t="$(mktemp)"; jq --arg k "$2" --argjson a "$3" '.[$k] = $a' "$1/routes.json" > "$t" && mv "$t" "$1/routes.json"; }
requests() { grep -c . "$1/requests" || true; }

# proc_server <pid> <exe> <port> <inode>: in the fake /proc, <pid> is an
# `arbitron serve` running <exe>, in this host's network namespace, holding
# socket <inode> listening on 127.0.0.1:<port>.
proc_server() {
  local p="$ARB_PROC/$1"
  mkdir -p "$p/fd" "$p/ns" "$p/net"
  printf '/opt/arbitron/builds/current/arbitron\0serve\0' > "$p/cmdline"
  ln -sfn "$2" "$p/exe"
  ln -sfn "socket:[$4]" "$p/fd/7"
  ln -sfn 'net:[4026531840]' "$p/ns/net"
  mkdir -p "$p/task/$1"; : > "$p/task/$1/children"
  printf '  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n' > "$p/net/tcp"
  printf '   0: 0100007F:%04X 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 %s 1\n' "$3" "$4" >> "$p/net/tcp"
  printf '  sl  local_address remote_address st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n' > "$p/net/tcp6"
}

# dev_env: dev's root with build $SHA, a stub docker whose container runs
# (init 100, `arbitron serve` 101) while $BATS_TEST_TMPDIR/running exists,
# and dev's API on a free port.
dev_env() {
  export ARB_DEV_ROOT="${ARB_DEV_ROOT_OVERRIDE:-$BATS_TEST_TMPDIR/devroot}"
  SHA="$(printf 'b%.0s' {1..40})"
  local d="$ARB_DEV_ROOT/builds/$SHA"; mkdir -p "$d" "$ARB_DEV_ROOT/home/.arbitron"
  printf '#!/bin/sh\necho dev\n' > "$d/arbitron"; chmod +x "$d/arbitron"
  (cd "$d" && sha256sum arbitron > SHA256SUMS)
  DIGEST="$(sha256sum < "$d/arbitron" | cut -d' ' -f1)"
  STUB="${STUB:-$BATS_TEST_TMPDIR/stub}"; mkdir -p "$STUB"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log"; : > "$DOCKER_LOG"
  cat > "$STUB/docker" <<'STUB'
#!/bin/bash
echo "$*" >> "$DOCKER_LOG"
[ -f "$(dirname "$0")/docker.hook" ] && . "$(dirname "$0")/docker.hook"
case "$*" in *State.Pid*) if [ -e "$BATS_TEST_TMPDIR/running" ]; then echo 100; else echo 0; fi; exit 0 ;; esac
case "$*" in *'{{.Id}}'*) echo "${STUB_ID:-$CTR}"; exit 0 ;; esac
case "$*" in *Config.Image*) echo "${STUB_IMAGE:-arbitron-dev-tools:latest}"; exit 0 ;; esac
case "$*" in *'"/home/arbitron"'*) echo "${STUB_HOME:-$ARB_DEV_ROOT/home}"; exit 0 ;; esac
case "$*" in *'"/opt/arbitron/builds"'*) echo "${STUB_BUILDS:-$ARB_DEV_ROOT/builds}"; exit 0 ;; esac
exit 0
STUB
  chmod +x "$STUB/docker"; : > "$STUB/docker.hook"
  export PROMOTE_DOCKER="$STUB/docker"
  export CTR; CTR="$(printf 'f%.0s' {1..64})"
  export ARB_PROC="$BATS_TEST_TMPDIR/proc"
  mkdir -p "$ARB_PROC/self/ns" "$ARB_PROC/100/task/100"
  ln -sfn 'net:[4026531840]' "$ARB_PROC/self/ns/net"
  echo "101 " > "$ARB_PROC/100/task/100/children"
  DEV_PORT="$(free_port)"; API="$BATS_TEST_TMPDIR/api"
  proc_server 101 "$d/arbitron" "$DEV_PORT" 55555
  : > "$BATS_TEST_TMPDIR/running"
  fake_api "$DEV_PORT" "$API"
  route "$API" "GET /api/v1/health" "{\"code\":200,\"body\":{\"status\":\"ok\",\"version\":\"main-${SHA:0:12}\",\"apiVersion\":1}}"
  # The script was sourced before these were set.
  PROC="$ARB_PROC" DOCKER="$PROMOTE_DOCKER"
}

@test "dev's endpoint is the port the container's server listens on, and it reports the build" {
  lib; dev_env
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -eq 0 ]; [ "$output" = "http://127.0.0.1:$DEV_PORT" ]
  [ "$(cat "$API/requests")" = "GET /api/v1/health" ]
}

@test "a rehearsal whose address is served by a prod stand-in is refused with zero writes to it" {
  lib; dev_env
  # The port's listening socket belongs to another process, not dev's server.
  sed -i 's/ 55555 1$/ 66666 1/' "$ARB_PROC/101/net/tcp"
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]
  [ "$(requests "$API")" = 0 ]
}

@test "a stand-in that takes dev's port while the container is stopped gets zero writes" {
  lib; dev_env
  rm "$BATS_TEST_TMPDIR/running"
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"not running"* ]]
  [ "$(requests "$API")" = 0 ]
}

@test "a restarted container is re-derived before any request" {
  lib; dev_env
  run dev_endpoint "$SHA" "$DIGEST"; [ "$status" -eq 0 ]
  # The container restarts: its server is now 102, on another socket. A
  # server running another binary gets nothing; the right one is found anew.
  rm -rf "$ARB_PROC/101"; echo "102 " > "$ARB_PROC/100/task/100/children"
  printf 'x' > "$BATS_TEST_TMPDIR/other"; proc_server 102 "$BATS_TEST_TMPDIR/other" "$DEV_PORT" 77777
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the approved build"* ]]
  [ "$(requests "$API")" = 1 ]
  proc_server 102 "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$DEV_PORT" 77777
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -eq 0 ]; [ "$(requests "$API")" = 2 ]
}

@test "a server that reports another version is refused" {
  lib; dev_env
  route "$API" "GET /api/v1/health" '{"code":200,"body":{"status":"ok","version":"main-000000000000"}}'
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"version"* ]]
}

@test "a server listening on two loopback ports, neither named, is refused" {
  lib; dev_env
  printf '   1: 0100007F:%04X 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 55556 1\n' 8123 >> "$ARB_PROC/101/net/tcp"
  ln -sfn 'socket:[55556]' "$ARB_PROC/101/fd/8"
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"exactly one loopback port"* ]]; [ "$(requests "$API")" = 0 ]
  PORT="$DEV_PORT" run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -eq 0 ]; [ "$output" = "http://127.0.0.1:$DEV_PORT" ]
}

@test "a server that changes while its health is asked is not credited" {
  lib; dev_env
  # docker is asked for the init pid again after the request: by then the
  # server is another process.
  printf 'case "$*" in *State.Pid*) n=$(( $(cat "%s/n" 2>/dev/null || echo 0) + 1 )); echo $n > "%s/n"; [ $n -ge 2 ] && echo "102 " > "%s/100/task/100/children" ;; esac\n' \
    "$BATS_TEST_TMPDIR" "$BATS_TEST_TMPDIR" "$ARB_PROC" > "$STUB/docker.hook"
  proc_server 102 "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$DEV_PORT" 55555
  run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"changed"* ]]
}

@test "a named port the dev server does not hold is refused before any request" {
  lib; dev_env
  PORT="$(free_port)" run dev_endpoint "$SHA" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not held (only) by the dev container"* ]]
  [ "$(requests "$API")" = 0 ]
}

# dev_ready: dev_env plus everything the preconditions want: the build's
# canaries, this rehearsal's marker, dev's config and database (held open by
# the server, seen through its own root), and an empty instance list.
dev_ready() {
  dev_env
  local b="$ARB_DEV_ROOT/builds" h="$ARB_DEV_ROOT/home"
  activate "$b" "$SHA" "$A1"
  report "$b" "$SHA" 20261209T100000Z post-deploy
  report "$b" "$SHA" 20261209T160000Z timer
  RID=9b2f0c4e-1d3a-4c5b-8e7f-0a1b2c3d4e5f
  jq -nc --arg id "$RID" --arg r "$ARB_DEV_ROOT" --arg sha "$SHA" --arg d "$DIGEST" \
    '{rehearsal: $id, root: $r, sha: $sha, digest: $d}' > "$ARB_DEV_ROOT/maintenance"
  mkdir -p "$h/.arbitron/data"
  printf 'server:\n  port: 9090\ndatabase:\n  path: "/home/arbitron/.arbitron/data/arbitron.db"\nworkspace:\n  path: "/home/arbitron/.arbitron/workspaces"\nqueue:\n  holdflagpath: "/home/arbitron/.arbitron/server-hold"\n' > "$h/.arbitron/config.yaml"
  sqlite3 "$h/.arbitron/data/arbitron.db" 'CREATE TABLE instances(id TEXT); CREATE TABLE schema_migrations(version INTEGER);'
  local p="$ARB_PROC/101"
  mkdir -p "$p/root/home"; ln -sfn "$h" "$p/root/home/arbitron"
  # The descriptor names the open file itself (as /proc's magic links do).
  ln -sfn "$h/.arbitron/data/arbitron.db" "$p/fd/9"
  printf '/opt/arbitron/builds/current/arbitron\0serve\0--config\0/home/arbitron/.arbitron/config.yaml\0' > "$p/cmdline"
  printf 'HOME=/home/arbitron\0PATH=/usr/bin\0' > "$p/environ"
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=0" '{"code":200,"body":[]}'
  route "$API" "GET /api/v1/workflows/ARB-promote-probe" '{"code":200,"body":{"name":"ARB-promote-probe","nodes":[{"id":"probe","type":"script","config":{"scriptFile":"probe.sh"}}],"edges":[]}}'
  route "$API" "GET /api/v1/workflows/ARB-promote-probe/files/probe.sh" "$(jq -cn --arg r "$PROBE_SCRIPT" '{code: 200, raw: $r}')"
}

# writes <api-dir>: the number of requests that are not GETs.
writes() { grep -vc '^GET ' "$1/requests" || true; }

@test "dev's preconditions pass, recording the build and the database by device and inode" {
  lib; dev_ready
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]; [ "$output" = "$SHA" ]
  [ "$(journal_get .rehearsal)" = "$RID" ]
  [ "$(journal_get .sha)" = "$SHA" ]; [ "$(journal_get .digest)" = "$DIGEST" ]
  [ "$(journal_get .db.path)" = /home/arbitron/.arbitron/data/arbitron.db ]
  [ "$(journal_get .db.host)" = "$ARB_DEV_ROOT/home/.arbitron/data/arbitron.db" ]
  [ "$(journal_get .db.id)" = "$(stat -c %d:%i "$ARB_DEV_ROOT/home/.arbitron/data/arbitron.db")" ]
  [ "$(writes "$API")" = 0 ]
}

@test "an operator's server flag already present on dev is refused" {
  lib; dev_ready
  f="$ARB_DEV_ROOT/home/.arbitron/server-hold"; echo '{"by":"owner"}' > "$f"; cp "$f" "$BATS_TEST_TMPDIR/flag.before"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"server flag"* ]]
  cmp "$f" "$BATS_TEST_TMPDIR/flag.before"
  [ "$(writes "$API")" = 0 ]
}

@test "a flag that cannot be looked up is refused, not taken as absent" {
  lib; dev_ready
  chmod a-x "$ARB_DEV_ROOT/home/.arbitron"
  run dev_preconditions "$RID" "$DIGEST"
  chmod u+x "$ARB_DEV_ROOT/home/.arbitron"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot look up the server flag"* ]]
  [ "$(writes "$API")" = 0 ]
}

@test "a dev instance the rehearsal did not create is refused" {
  lib; dev_ready
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=0" \
    '{"code":200,"body":[{"id":"aaaa0000-0000-4000-8000-000000000001","state":"completed"},{"id":"aaaa0000-0000-4000-8000-000000000002","state":"waiting"}]}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"aaaa0000-0000-4000-8000-000000000002"* ]]
  [[ "$output" != *"aaaa0000-0000-4000-8000-000000000001"* ]]
  [ "$(writes "$API")" = 0 ]
}

@test "the instance list is read to its last page" {
  lib; dev_ready
  page="$(jq -nc '[range(100) | {id: ("c" + tostring), state: "completed"}]')"
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=0" "{\"code\":200,\"body\":$page}"
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=100" '{"code":200,"body":[{"id":"late","state":"paused"}]}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"late"* ]]
}

@test "an instance list that is not a list of instances is refused" {
  lib; dev_ready
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=0" '{"code":200,"body":{"error":"x"}}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=0" '{"code":500,"body":[]}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]
}

@test "a rehearsal that finds a foreign dev marker is refused" {
  lib; dev_ready
  jq -c '.rehearsal = "00000000-0000-4000-8000-000000000000"' "$ARB_DEV_ROOT/maintenance" > "$BATS_TEST_TMPDIR/m" && mv "$BATS_TEST_TMPDIR/m" "$ARB_DEV_ROOT/maintenance"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"foreign"* ]]
  [ "$(requests "$API")" = 0 ]
  echo '{"by":"owner"}' > "$ARB_DEV_ROOT/maintenance"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"foreign"* ]]
}

@test "a container on another image, or with another builds or home mount, is refused" {
  lib; dev_ready
  STUB_IMAGE=someone-else:latest run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"image"* ]]
  STUB_BUILDS=/elsewhere/builds run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"mount"* ]]
  STUB_HOME=/elsewhere/home run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"mount"* ]]
  [ "$(requests "$API")" = 0 ]
}

@test "a local image layer makes the local tag the expected one" {
  lib; dev_ready
  mkdir -p "$ARB_DEV_ROOT/local-image"; : > "$ARB_DEV_ROOT/local-image/Dockerfile"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"image"* ]]
  STUB_IMAGE=arbitron-dev-tools:local run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]
}

@test "a database the server does not hold open (replaced, or moved aside) is refused" {
  lib; dev_ready
  cp "$ARB_DEV_ROOT/home/.arbitron/data/arbitron.db" "$BATS_TEST_TMPDIR/old.db"
  ln -sfn "$BATS_TEST_TMPDIR/old.db" "$ARB_PROC/101/fd/9"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not hold"* ]]
}

@test "a server whose view of the database is another file than the host's is refused" {
  lib; dev_ready
  other="$BATS_TEST_TMPDIR/otherhome"; cp -a "$ARB_DEV_ROOT/home" "$other"
  ln -sfn "$other" "$ARB_PROC/101/root/home/arbitron"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"another file"* ]]
}

@test "a server started with its own config, database setting or home is refused" {
  lib; dev_ready
  printf '/opt/arbitron/builds/current/arbitron\0serve\0--config\0/tmp/c.yaml\0' > "$ARB_PROC/101/cmdline"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"plain"* ]]
  printf '/opt/arbitron/builds/current/arbitron\0serve\0--config\0/home/arbitron/.arbitron/config.yaml\0' > "$ARB_PROC/101/cmdline"
  for e in ARBITRON_CONFIG=/tmp/c.yaml arbitron_database_path=/tmp/x.db HOME=/srv/home; do
    printf 'HOME=/home/arbitron\0%s\0' "$e" > "$ARB_PROC/101/environ"
    run dev_preconditions "$RID" "$DIGEST"
    [ "$status" -ne 0 ]; [[ "$output" == *"environment"* ]]
  done
  printf 'HOME=/srv/home\0PATH=/usr/bin\0' > "$ARB_PROC/101/environ"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"environment"* ]]
}

@test "a database path outside the home mount, or in a form not parsed, is refused" {
  lib; dev_ready
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  sed -i 's#  path: "/home/arbitron/.arbitron/data/arbitron.db"#  path: "/var/lib/arbitron.db"#' "$c"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"home mount"* ]]
  sed -i 's#  path: "/var/lib/arbitron.db"#  path: >\n    /home/arbitron/x.db#' "$c"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]
  printf 'database:\n  path: "/home/arbitron/.arbitron/data/arbitron.db"\ndatabase:\n  path: "/home/arbitron/y.db"\n' > "$c"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]
}

@test "dev's preconditions refuse an unbound artifact or canary before any request" {
  lib; dev_ready
  run dev_preconditions "$RID" "$(printf 'c%.0s' {1..64})"
  [ "$status" -ne 0 ]; [[ "$output" == *"approved"* ]]
  rm "$ARB_DEV_ROOT/builds/$SHA/canary/20261209T160000Z-1-1.json"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"timer canary"* ]]
  [ "$(requests "$API")" = 0 ]
}

@test "a database path that climbs out of the home mount is refused" {
  lib; dev_ready
  sed -i 's#  path: "/home/arbitron/.arbitron/data/arbitron.db"#  path: "/home/arbitron/../arbitron/.arbitron/data/arbitron.db"#' "$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"not a plain path"* ]]
}

@test "a database section with more than its path line is refused" {
  lib; dev_ready
  sed -i 's#^  path: "/home/arbitron/.arbitron/data/arbitron.db"$#&\n  journal: "wal"#' "$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"exactly one path line"* ]]
}

HOLD_OK='{"code":200,"body":{"held":true,"configured":true,"walkers":[],"turns":[],"last_instance_update":null,"quiet_seconds":120,"quiet":true}}'

# fake_clock: `date +%s` reads $CLOCK; `sleep N` adds ${SLEEP_STEP:-N} to it
# (a sleep cut short is SLEEP_STEP=1) and logs N. Any other date is real.
fake_clock() {
  CLOCK="$BATS_TEST_TMPDIR/clock"; echo 1000000 > "$CLOCK"; export CLOCK
  local real; real="$(command -v date)"
  printf '#!/bin/bash\nif [ "$*" = "+%%s" ]; then cat "$CLOCK"; else exec %s "$@"; fi\n' "$real" > "$STUB/date"
  # More than 300 sleeps is a loop that never ends: kill it.
  printf '#!/bin/bash\necho "$1" >> "%s/sleeps"\n[ "$(wc -l < "%s/sleeps")" -le 300 ] || { echo "sleep: endless loop" >&2; kill -TERM $PPID; exit 1; }\n[ -z "${SLEEP_HOOK:-}" ] || eval "$SLEEP_HOOK"\necho $(( $(cat "$CLOCK") + ${SLEEP_STEP:-$1} )) > "$CLOCK"\n' "$BATS_TEST_TMPDIR" "$BATS_TEST_TMPDIR" > "$STUB/sleep"
  chmod +x "$STUB/date" "$STUB/sleep"; hash -r
}

# held_ready: dev_ready, its preconditions recorded, a settled hold report,
# the fake clock, and a docker stop that stops the container.
held_ready() {
  dev_ready
  dev_preconditions "$RID" "$DIGEST" > /dev/null
  route "$API" "GET /api/v1/system/hold" "$HOLD_OK"
  fake_clock
  printf 'case "$*" in "stop $CTR") rm -f "$BATS_TEST_TMPDIR/running" ;; esac\n' > "$STUB/docker.hook"
  : > "$API/requests"
  FLAG="$ARB_DEV_ROOT/home/.arbitron/server-hold"
  DB="$ARB_DEV_ROOT/home/.arbitron/data/arbitron.db"
}
stopped() { grep -c "^stop $CTR" "$DOCKER_LOG" || true; }
pauses() { grep -cE '/(pause|resume)' "$API/requests" || true; }

@test "a settled dev is held, swept twice 10 s apart, stopped and backed up, with nothing paused" {
  lib; held_ready
  sqlite3 "$DB" "INSERT INTO schema_migrations VALUES (1),(2); INSERT INTO instances VALUES ('a'),('b');"
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
  [ "$(jq -r .promotion_id "$FLAG")" = "$RID" ]
  [ "$(stopped)" = 1 ]; [ "$(pauses)" = 0 ]; [ "$(writes "$API")" = 0 ]
  t="$(journal_get '.drain.clean_at | .[1] - .[0]')"; [ "$t" -ge 10 ]
  [ "$(journal_get '.backup.migrations | join(",")')" = "1,2" ]
  [ "$(journal_get .backup.instances)" = 2 ]
  [ "$(sqlite3 "$(journal_get .backup.path)" 'PRAGMA integrity_check')" = ok ]
}

@test "a sleep cut short does not make two sweeps 10 s apart" {
  lib; held_ready
  SLEEP_STEP=1 run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
  t="$(journal_get '.drain.clean_at | .[1] - .[0]')"; [ "$t" -ge 10 ]
}

@test "an instance starting between the precheck and the hold aborts before the stop, with zero pause and resume requests" {
  lib; held_ready
  route "$API" "GET /api/v1/instances?includeDismissed=true&limit=100&offset=0" '{"code":200,"body":[{"id":"bbbb0000-0000-4000-8000-000000000009","state":"running"}]}'
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"bbbb0000-0000-4000-8000-000000000009"* ]]
  [ "$(stopped)" = 0 ]; [ "$(pauses)" = 0 ]; [ "$(writes "$API")" = 0 ]
  [ ! -e "$FLAG" ]
}

@test "an empty instance list with a live walker, or a child of the server, is not a clean sweep" {
  lib; held_ready
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"configured":true,"walkers":[{"instance_id":"x","node_id":"n","node_type":"script","since":"t"}],"turns":[],"last_instance_update":null,"quiet_seconds":0,"quiet":false}}'
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not settle"* ]]
  [ "$(stopped)" = 0 ]; [ "$(pauses)" = 0 ]; [ ! -e "$FLAG" ]
  # A child of the server, with a settled report: also never clean.
  rm -f "$PROMOTE_DIR/state.json"; dev_preconditions "$RID" "$DIGEST" > /dev/null; echo 1000000 > "$CLOCK"
  route "$API" "GET /api/v1/system/hold" "$HOLD_OK"
  echo "4242 " > "$ARB_PROC/101/task/101/children"
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not settle"* ]]; [[ "$output" == *"child"* ]]
  [ "$(stopped)" = 0 ]; [ ! -e "$FLAG" ]
}

@test "a walker that finishes lets the drain go on" {
  lib; held_ready
  route "$API" "GET /api/v1/system/hold" "[{\"code\":200,\"body\":{\"held\":true,\"configured\":true,\"walkers\":[{\"instance_id\":\"x\"}],\"turns\":[],\"quiet\":false}},$HOLD_OK]"
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]; [ "$(stopped)" = 1 ]
}

@test "a hold report that is malformed or not held is never clean" {
  lib; held_ready
  for r in '{"code":200,"body":{"held":true,"walkers":[],"turns":[]}}' '{"code":200,"body":{"held":false,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":null}}' '{"code":503,"body":{}}'; do
    rm -f "$PROMOTE_DIR/state.json" "$FLAG"; dev_preconditions "$RID" "$DIGEST" > /dev/null; echo 1000000 > "$CLOCK"
    route "$API" "GET /api/v1/system/hold" "$r"
    SLEEP_STEP=60 run dry_run_steps "$RID"
    [ "$status" -ne 0 ]; [[ "$output" == *"did not settle"* ]]; [ "$(stopped)" = 0 ]
  done
}

@test "a server that changes during the drain aborts before the stop" {
  lib; held_ready
  printf 'case "$*" in *State.Pid*) n=$(( $(cat "%s/n" 2>/dev/null || echo 0) + 1 )); echo $n > "%s/n"; [ $n -ge 3 ] && echo "102 " > "%s/100/task/100/children" ;; esac\n' \
    "$BATS_TEST_TMPDIR" "$BATS_TEST_TMPDIR" "$ARB_PROC" > "$STUB/docker.hook"
  proc_server 102 "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$DEV_PORT" 55555
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"changed"* ]]
  [ "$(stopped)" = 0 ]; [ ! -e "$FLAG" ]
}

@test "a container that does not stop is not backed up" {
  lib; held_ready
  : > "$STUB/docker.hook"
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not stop"* ]]
  [ "$(journal_get '.backup // empty')" = "" ]
}

@test "a clean close and a kept WAL both back up" {
  lib; held_ready
  # A writer in WAL mode that dies without checkpointing leaves its rows in
  # the -wal file.
  python3 -c '
import sqlite3, os, sys
c = sqlite3.connect(sys.argv[1]); c.execute("PRAGMA journal_mode=WAL")
c.execute("INSERT INTO schema_migrations VALUES (7)"); c.executemany("INSERT INTO instances VALUES (?)", [("w%d" % i,) for i in range(5)]); c.commit()
os._exit(0)' "$DB"
  [ -s "$DB-wal" ]
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
  [ "$(journal_get .backup.instances)" = 5 ]; [ "$(journal_get '.backup.migrations | join(",")')" = 7 ]
  [ "$(sqlite3 "$(journal_get .backup.path)" 'SELECT count(*) FROM instances')" = 5 ]
}

@test "a backup source missing after the stop is refused and the path stays absent" {
  lib; held_ready
  printf 'case "$*" in "stop $CTR") rm -f "$BATS_TEST_TMPDIR/running" "%s" ;; esac\n' "$DB" > "$STUB/docker.hook"
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"missing"* ]]
  [ ! -e "$DB" ]; [ "$(journal_get '.backup // empty')" = "" ]
}

@test "a database replaced between the bind and the backup is refused" {
  lib; held_ready
  printf 'case "$*" in "stop $CTR") rm -f "$BATS_TEST_TMPDIR/running"; cp "%s" "%s.new"; mv "%s.new" "%s" ;; esac\n' "$DB" "$DB" "$DB" "$DB" > "$STUB/docker.hook"
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the file bound before the hold"* ]]
  [ "$(journal_get '.backup // empty')" = "" ]
}

@test "a hold report without configured is never clean" {
  lib; held_ready
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"walkers":[],"turns":[],"quiet":true}}'
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"malformed"* ]]; [ "$(stopped)" = 0 ]
}

@test "an unclean sweep between two clean ones starts the count again" {
  lib; held_ready
  route "$API" "GET /api/v1/system/hold" "[$HOLD_OK,{\"code\":200,\"body\":{\"held\":true,\"configured\":true,\"walkers\":[{\"instance_id\":\"x\"}],\"turns\":[],\"quiet\":false}},$HOLD_OK]"
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
  # The first sweep (at the start) was clean, but the walker after it resets it.
  [ "$(journal_get '.drain.clean_at[0]')" -gt 1000000 ]
}

# sqlite_lies <sql-substring> <answer>: sqlite3 run on the backup copy with
# that SQL answers <answer> instead.
sqlite_lies() {
  local real; real="$(command -v sqlite3)"
  printf '#!/bin/bash\ncase "$1 $2" in *backup.db*"%s"*) echo "%s"; exit 0 ;; esac\nexec %s "$@"\n' "$1" "$2" "$real" > "$STUB/sqlite3"
  chmod +x "$STUB/sqlite3"; hash -r
}

@test "a backup copy failing its integrity check is refused" {
  lib; held_ready
  sqlite_lies 'PRAGMA integrity_check' '*** in database main *** Page 2 is never used'
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"integrity"* ]]
  [ "$(journal_get '.backup // empty')" = "" ]
}

@test "a backup copy with another instance count than its source is refused" {
  lib; held_ready
  sqlite_lies 'SELECT count(*) FROM instances' 999
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"differs from its source"* ]]
  [ "$(journal_get '.backup // empty')" = "" ]
}

# --- start held, check, release, record (Task 11) ----------------------------------

PROBE=cccc0000-0000-4000-8000-0000000000aa
# st <state>: the probe instance's GET answer in <state>.
st() { printf '{"code":200,"body":{"id":"%s","state":"%s"}}' "$PROBE" "$1"; }
WRITE_KEY="PUT /api/v1/workflows/@lib/files/promote-probe.txt"
TRIGGER_KEY="POST /api/v1/workflows/ARB-promote-probe/trigger"

# finish_ready: held_ready, the steps up to the backup done, a docker start
# that starts the container, and a held server that answers as HOLD-S3 does.
finish_ready() {
  held_ready
  dry_run_steps "$RID" > /dev/null
  printf 'case "$*" in "stop $CTR") rm -f "$BATS_TEST_TMPDIR/running" ;; "start $CTR") : > "$BATS_TEST_TMPDIR/running" ;; esac\n' > "$STUB/docker.hook"
  route "$API" "$WRITE_KEY" '{"code":503,"body":{"error":"internal server error","code":"MAINTENANCE_HOLD"}}'
  route "$API" "$TRIGGER_KEY" "{\"code\":202,\"body\":{\"instanceId\":\"$PROBE\",\"state\":\"queued\"}}"
  # Held until our flag goes, then released.
  route "$API" "GET /api/v1/system/hold" "[$HOLD_OK,{\"code\":200,\"body\":{\"held\":false,\"configured\":true,\"walkers\":[],\"turns\":[],\"quiet\":true,\"quiet_seconds\":0,\"last_instance_update\":null}}]"
  route "$API" "GET /api/v1/instances/$PROBE" "[$(st queued),$(st running),$(st completed)]"
  route "$API" "GET /api/v1/instances/$PROBE/trace" '{"code":200,"body":[{"id":"e1","instanceId":"'$PROBE'","nodeId":"probe","attempt":1,"status":"succeeded"}]}'
  : > "$API/requests"
  REC="$ARB_DEV_ROOT/rehearsals/$RID.json"
}

@test "a held start refuses the fenced write, keeps the trigger queued, and passes once the probe completes" {
  lib; finish_ready
  run dry_run_finish "$RID"
  [ "$status" -eq 0 ]
  grep -qx "start $CTR" "$DOCKER_LOG"
  jq -e --arg d "$DIGEST" --arg p "$PROBE" --arg a "$A1" \
    '.pass == true and .digest == $d and .probe == $p and .activation == $a and (.completed_at | type == "string") and .migrations == []' "$REC"
  [ ! -e "$FLAG" ]
  # The order: the write and the trigger while held, the release, then the wait.
  w="$(grep -n "^$WRITE_KEY" "$API/requests" | cut -d: -f1)"; t="$(grep -n "^$TRIGGER_KEY" "$API/requests" | cut -d: -f1)"
  [ "$w" -lt "$t" ]
  [ "$(pauses)" = 0 ]
}

@test "a write refused with another code fails the rehearsal" {
  lib; finish_ready
  route "$API" "$WRITE_KEY" '{"code":403,"body":{"code":"FORBIDDEN"}}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"MAINTENANCE_HOLD"* ]]
  [ ! -e "$REC" ] || ! jq -e '.pass == true' "$REC"
  [ "$(grep -c "^$TRIGGER_KEY" "$API/requests" || true)" = 0 ]
  [ -e "$FLAG" ]
}

@test "a 503 with another code is not the hold" {
  lib; finish_ready
  route "$API" "$WRITE_KEY" '{"code":503,"body":{"code":"UNAVAILABLE"}}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [ -e "$FLAG" ]
}

@test "a write that succeeds while held fails the rehearsal" {
  lib; finish_ready
  route "$API" "$WRITE_KEY" '{"code":200,"body":{"status":"written"}}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"while held"* ]]
  [ -e "$FLAG" ]
}

@test "a trigger that starts while held fails the rehearsal" {
  lib; finish_ready
  route "$API" "$TRIGGER_KEY" "{\"code\":201,\"body\":{\"instanceId\":\"$PROBE\",\"state\":\"running\"}}"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"queued"* ]]
  [ -e "$FLAG" ]
}

@test "a probe that leaves queued while still held fails the rehearsal" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE" "$(st running)"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"queued"* ]]; [ -e "$FLAG" ]
}

@test "a start that is not held fails the rehearsal" {
  lib; finish_ready
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":false,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":null}}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"held"* ]]
  [ "$(writes "$API")" = 0 ]
}

@test "the pass is written only after the queued instance completes with an execution" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE/trace" '{"code":200,"body":[]}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"execution"* ]]
  [ -f "$REC" ]; jq -e '.pass == false' "$REC"
}

@test "a probe cancelled while queued fails the rehearsal" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE" "[$(st queued),$(st cancelled)]"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"ended cancelled"* ]]
  jq -e '.pass == false' "$REC"
}

@test "a probe that never completes fails after the wait" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE" "$(st queued)"
  SLEEP_STEP=10 run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not complete"* ]]
  jq -e '.pass == false' "$REC"
}

@test "a hold that does not release fails the rehearsal" {
  lib; finish_ready
  route "$API" "GET /api/v1/system/hold" "$HOLD_OK"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"release"* ]]
}

@test "a server that starts on another endpoint after the restart is refused" {
  lib; finish_ready
  # docker start brings up a server that runs another binary.
  printf 'x' > "$BATS_TEST_TMPDIR/other"
  printf 'case "$*" in "start $CTR") : > "%s/running"; rm -rf "%s/101"; echo "102 " > "%s/100/task/100/children" ;; esac\n' \
    "$BATS_TEST_TMPDIR" "$ARB_PROC" "$ARB_PROC" > "$STUB/docker.hook"
  proc_server 102 "$BATS_TEST_TMPDIR/other" "$DEV_PORT" 77777
  SLEEP_STEP=10 run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [ "$(requests "$API")" = 0 ]; [ -e "$FLAG" ]
}

@test "the summary names no host, IP or home path" {
  lib; finish_ready
  run dry_run_finish "$RID"
  [ "$status" -eq 0 ]
  printf '%s\n' "${lines[-1]}" > "$BATS_TEST_TMPDIR/summary.md"
  [[ "${lines[-1]}" == *"$RID"* ]]
  [[ "${lines[-1]}" != *"$BATS_TEST_TMPDIR"* ]]; [[ "${lines[-1]}" != *"127.0.0.1"* ]]; [[ "${lines[-1]}" != *"$HOME"* ]]
  run bash "$BATS_TEST_DIRNAME/../../scripts/ops/redaction-check.sh" --files "$BATS_TEST_TMPDIR/summary.md"
  [ "$status" -eq 0 ]
}

@test "a missing probe workflow is created before the hold, and never triggered there" {
  lib; dev_ready
  route "$API" "GET /api/v1/workflows/ARB-promote-probe" '{"code":404,"body":{"code":"NOT_FOUND"}}'
  route "$API" "POST /api/v1/workflows" '{"code":201,"body":{}}'
  route "$API" "PUT /api/v1/workflows/ARB-promote-probe/files/probe.sh" '{"code":200,"body":{}}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]
  [ "$(grep -c '^POST /api/v1/workflows$' "$API/requests")" = 1 ]
  grep -q '"id":"probe","type":"script"' "$API/bodies"
  [ "$(grep -c 'trigger' "$API/requests" || true)" = 0 ]
}

@test "a probe workflow of another shape is refused, never overwritten" {
  lib; dev_ready
  route "$API" "GET /api/v1/workflows/ARB-promote-probe" '{"code":200,"body":{"name":"ARB-promote-probe","nodes":[{"id":"x","type":"agent_call"}]}}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the one-script-node probe"* ]]
  [ "$(writes "$API")" = 0 ]
}

# as_wrapper <args...>: run promote-prod.sh as `arbdev.sh rehearse` does: a
# parent shell that holds dev's root lock on 9 and the container lock on 7
# and is named in the marker as the wrapper.
as_wrapper() {
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock" SCRIPT
  bash -c '
    exec 9> "$ARB_DEV_ROOT/.arbdev.lock"; flock -n 9 || exit 90
    exec 7> "$ARB_DEV_CONTAINER_LOCK"; flock -n 7 || exit 91
    jq -c --argjson p $$ ".wrapper_pid = \$p" "$ARB_DEV_ROOT/maintenance" > "$ARB_DEV_ROOT/m.tmp" && mv "$ARB_DEV_ROOT/m.tmp" "$ARB_DEV_ROOT/maintenance"
    "$SCRIPT" "$@"; rc=$?; exit $rc' _ "$@"
}

# full_routes: the answers of a held, then released, server through a whole
# rehearsal (two sweeps of two hold reads each, then the held start).
full_routes() {
  route "$API" "GET /api/v1/system/hold" "[$HOLD_OK,$HOLD_OK,$HOLD_OK,$HOLD_OK,$HOLD_OK,{\"code\":200,\"body\":{\"held\":false,\"configured\":true,\"walkers\":[],\"turns\":[],\"quiet\":true,\"quiet_seconds\":0,\"last_instance_update\":null}}]"
  route "$API" "$WRITE_KEY" '{"code":503,"body":{"code":"MAINTENANCE_HOLD"}}'
  route "$API" "$TRIGGER_KEY" "{\"code\":202,\"body\":{\"instanceId\":\"$PROBE\",\"state\":\"queued\"}}"
  route "$API" "GET /api/v1/instances/$PROBE" "[$(st queued),$(st completed)]"
  route "$API" "GET /api/v1/instances/$PROBE/trace" '{"code":200,"body":[{"nodeId":"probe","status":"succeeded"}]}'
}

@test "dry-run runs the whole rehearsal from the command line, its journal where recover reads it" {
  lib; dev_ready; fake_clock
  printf 'case "$*" in "stop $CTR") rm -f "$BATS_TEST_TMPDIR/running" ;; "start $CTR") : > "$BATS_TEST_TMPDIR/running" ;; esac\n' > "$STUB/docker.hook"
  full_routes
  run as_wrapper dry-run --target dev --rehearsal "$RID" --approve "$DIGEST" --foreground
  [ "$status" -eq 0 ]; [[ "${lines[-1]}" == *"Pass."* ]]
  j="$ARB_DEV_ROOT/rehearsals/$RID/state.json"
  [ -f "$j" ]; [ -f "$ARB_DEV_ROOT/rehearsals/$RID/backup.db" ]
  jq -e '.flag.digest | test("^[0-9a-f]{64}$")' "$j"
  # arbdev.sh rehearse --recover reads the flag's digest from exactly there.
  grep -qF 'jq -r '"'"'.flag.digest // empty'"'"' "$ROOT/rehearsals/$id/state.json"' "$BATS_TEST_DIRNAME/../../deploy/dev/arbdev.sh"
  jq -e '.pass == true' "$ARB_DEV_ROOT/rehearsals/$RID.json"
  [ ! -e "$ARB_DEV_ROOT/home/.arbitron/server-hold" ]
  run as_wrapper dry-run --target dev --rehearsal "$RID" --approve "$DIGEST" --foreground
  [ "$status" -ne 0 ]; [[ "$output" == *"never reused"* ]]
}

@test "dry-run outside its wrapper (no inherited locks, or another parent) is refused before any request" {
  lib; dev_ready
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  run "$SCRIPT" dry-run --target dev --rehearsal "$RID" --approve "$DIGEST" --foreground
  [ "$status" -ne 0 ]; [[ "$output" == *"arbdev.sh rehearse"* ]]
  [ "$(requests "$API")" = 0 ]; [ ! -e "$ARB_DEV_ROOT/rehearsals/$RID" ]
  # The right parent, but descriptor 7 is not the container lock.
  run bash -c '
    exec 9> "$ARB_DEV_ROOT/.arbdev.lock"; flock -n 9
    jq -c --argjson p $$ ".wrapper_pid = \$p" "$ARB_DEV_ROOT/maintenance" > "$ARB_DEV_ROOT/m.tmp" && mv "$ARB_DEV_ROOT/m.tmp" "$ARB_DEV_ROOT/maintenance"
    "$0" dry-run --target dev --rehearsal "$1" --approve "$2" --foreground; rc=$?; exit $rc' "$SCRIPT" "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"descriptor 7"* ]]
  [ "$(requests "$API")" = 0 ]
}

@test "a trigger answered 201, or 202 with another state, is not a queued trigger" {
  lib; finish_ready
  route "$API" "$TRIGGER_KEY" "{\"code\":201,\"body\":{\"instanceId\":\"$PROBE\",\"state\":\"queued\"}}"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not stay queued"* ]]; [ -e "$FLAG" ]
}

@test "a trigger answered 202 but running is not a queued trigger" {
  lib; finish_ready
  route "$API" "$TRIGGER_KEY" "{\"code\":202,\"body\":{\"instanceId\":\"$PROBE\",\"state\":\"running\"}}"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not stay queued"* ]]; [ -e "$FLAG" ]
}

@test "a start that is held but not configured fails the rehearsal" {
  lib; finish_ready
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"configured":false,"walkers":[],"turns":[],"quiet":true}}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not start held and configured"* ]]
  [ "$(writes "$API")" = 0 ]
}

@test "dev coming back on another port is refused before any write" {
  lib; finish_ready
  p2="$(free_port)"; A2="$BATS_TEST_TMPDIR/api2"; mkdir -p "$A2"; echo '{}' > "$A2/routes.json"
  fake_api "$p2" "$A2"
  route "$A2" "GET /api/v1/health" "{\"code\":200,\"body\":{\"version\":\"main-${SHA:0:12}\"}}"
  printf 'case "$*" in "start $CTR") : > "%s/running" ;; esac\n' "$BATS_TEST_TMPDIR" > "$STUB/docker.hook"
  proc_server 101 "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$p2" 88888
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not its earlier endpoint"* ]]
  [ "$(writes "$API")" = 0 ]; [ "$(writes "$A2")" = 0 ]; [ -e "$FLAG" ]
}

# --- review round 1 -------------------------------------------------------------------

@test "the entrypoint's command line (--config dev's config) is dev's own; another --config is not" {
  lib; dev_ready
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]
  printf '/opt/arbitron/builds/current/arbitron\0serve\0--config=/home/arbitron/.arbitron/config.yaml\0' > "$ARB_PROC/101/cmdline"
  rm -f "$PROMOTE_DIR/state.json"; run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]
  printf '/opt/arbitron/builds/current/arbitron\0serve\0--config\0/home/arbitron/other.yaml\0' > "$ARB_PROC/101/cmdline"
  rm -f "$PROMOTE_DIR/state.json"; run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]
}

@test "the probe's script prints JSON, and a missing or different script is written again" {
  lib; dev_ready
  [ "$(sh -c "$PROBE_SCRIPT" | jq -c .)" = '{}' ]
  route "$API" "GET /api/v1/workflows/ARB-promote-probe/files/probe.sh" '{"code":404,"body":{}}'
  route "$API" "PUT /api/v1/workflows/ARB-promote-probe/files/probe.sh" '{"code":200,"body":{}}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]; [ "$(grep -c '^PUT /api/v1/workflows/ARB-promote-probe/files/probe.sh' "$API/requests")" = 1 ]
  grep -qF 'echo "{}"' "$API/bodies"
  : > "$API/requests"; rm -f "$PROMOTE_DIR/state.json"
  route "$API" "GET /api/v1/workflows/ARB-promote-probe/files/probe.sh" '{"code":200,"raw":"#!/bin/sh\necho probe"}'
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -eq 0 ]; [ "$(grep -c '^PUT /api/v1/workflows/ARB-promote-probe/files/probe.sh' "$API/requests")" = 1 ]
}

@test "a probe whose one execution failed, or that ran twice, is not a pass" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE/trace" '{"code":200,"body":[{"nodeId":"probe","status":"failed"}]}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"exactly one succeeded"* ]]
}

@test "a probe that ran twice is not a pass" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE/trace" '{"code":200,"body":[{"nodeId":"probe","status":"failed"},{"nodeId":"probe","status":"succeeded"}]}'
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"exactly one succeeded"* ]]
}

# takeover_after <request-line>: once dev's API has answered that request,
# another process holds dev's port (the server's socket no longer listens).
takeover_after() {
  local real; real="$(command -v curl)"
  printf '#!/bin/bash\n%s "$@"; rc=$?\ncase "$*" in *"%s"*) sed -i "s/ 55555 1$/ 66666 1/" "%s/101/net/tcp" ;; esac\nexit $rc\n' "$real" "$1" "$ARB_PROC" > "$STUB/curl"
  chmod +x "$STUB/curl"; hash -r
}

@test "a stand-in that takes dev's port after the held check gets no write" {
  lib; finish_ready
  takeover_after /api/v1/system/hold
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer held only by its server"* ]]
  [ "$(writes "$API")" = 0 ]; [ -e "$FLAG" ]
}

@test "a stand-in that takes dev's port after the probe lookup gets no create" {
  lib; dev_ready
  route "$API" "GET /api/v1/workflows/ARB-promote-probe" '{"code":404,"body":{}}'
  takeover_after /api/v1/workflows/ARB-promote-probe
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [ "$(writes "$API")" = 0 ]
}

@test "a staged binary replaced during the stop is never trusted after the start" {
  lib; finish_ready
  # The staged file is replaced, and the container starts the replacement:
  # it hashes like the staged file, not like the approved digest.
  b="$ARB_DEV_ROOT/builds/$SHA/arbitron"
  printf '#!/bin/sh\necho replaced\n' > "$b.new"; chmod +x "$b.new"; mv "$b.new" "$b"
  SLEEP_STEP=10 run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the approved build"* ]]
  [ "$(requests "$API")" = 0 ]; [ -e "$FLAG" ]
}

@test "a database replaced after its path is read is not bound" {
  lib; dev_ready
  # The server still holds the original; the path now names a copy.
  db="$ARB_DEV_ROOT/home/.arbitron/data/arbitron.db"
  cp "$db" "$BATS_TEST_TMPDIR/orig.db"; ln -sfn "$BATS_TEST_TMPDIR/orig.db" "$ARB_PROC/101/fd/9"
  run dev_preconditions "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not hold"* ]]
}

@test "a dev root with a space and a percent sign backs up the bound database, not a decoded namesake" {
  lib
  export ARB_DEV_ROOT_OVERRIDE="$BATS_TEST_TMPDIR/dev root%41"
  # A database at the decoded path (%41 is A), which must never be read.
  mkdir -p "$BATS_TEST_TMPDIR/dev rootA/home/.arbitron/data"
  sqlite3 "$BATS_TEST_TMPDIR/dev rootA/home/.arbitron/data/arbitron.db" "CREATE TABLE instances(id TEXT); CREATE TABLE schema_migrations(version INTEGER); INSERT INTO instances VALUES ('decoy');"
  held_ready
  sqlite3 "$DB" "INSERT INTO schema_migrations VALUES (3);"
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
  [ "$(journal_get .backup.instances)" = 0 ]; [ "$(journal_get '.backup.migrations | join(",")')" = 3 ]
  [ "$(journal_get .db.host)" = "$ARB_DEV_ROOT/home/.arbitron/data/arbitron.db" ]
}

@test "a hold report missing its clock, or held but not configured, is never a clean sweep" {
  lib; held_ready
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true}}'
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"malformed"* ]]; [ "$(stopped)" = 0 ]
  rm -f "$PROMOTE_DIR/state.json"; dev_preconditions "$RID" "$DIGEST" > /dev/null; echo 1000000 > "$CLOCK"
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":7}}'
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"malformed"* ]]; [ "$(stopped)" = 0 ]
  rm -f "$PROMOTE_DIR/state.json"; dev_preconditions "$RID" "$DIGEST" > /dev/null; echo 1000000 > "$CLOCK"
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"configured":false,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":null}}'
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not held, configured"* ]]; [ "$(stopped)" = 0 ]
}

@test "an instance that changes while the list is read is not a clean sweep" {
  lib; held_ready
  # Every report is quiet, but the activity clock moves between the two
  # reads of each sweep.
  a='{"code":200,"body":{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":11,"last_instance_update":"2026-12-10T00:00:01Z"}}'
  b='{"code":200,"body":{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":11,"last_instance_update":"2026-12-10T00:00:02Z"}}'
  route "$API" "GET /api/v1/system/hold" "[$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b,$a,$b]"
  SLEEP_STEP=60 run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"changed while the list was read"* ]]; [ "$(stopped)" = 0 ]
}

@test "a completed answer seen after the wait, or not for the probe, is not a pass" {
  lib; finish_ready
  # The poll's clock passes the wait before the completed answer arrives.
  route "$API" "GET /api/v1/instances/$PROBE" "[$(st queued),$(st running),$(st completed)]"
  SLEEP_STEP=200 run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not complete"* ]]
  jq -e '.pass == false' "$REC"
}

@test "a completed answer for another instance, or not 200, is not the probe completing" {
  lib; finish_ready
  route "$API" "GET /api/v1/instances/$PROBE" "[$(st queued),{\"code\":200,\"body\":{\"id\":\"other\",\"state\":\"completed\"}}]"
  SLEEP_STEP=200 run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not complete"* ]]
}

@test "a stand-in that takes dev's port while the poll sleeps gets no request" {
  lib; finish_ready
  # The takeover happens in the poll's first sleep: not right after a request.
  export SLEEP_HOOK="[ -e $BATS_TEST_TMPDIR/took ] || { sed -i 's/ 55555 1\$/ 66666 1/' $ARB_PROC/101/net/tcp; cp $API/requests $BATS_TEST_TMPDIR/took; }"
  run dry_run_finish "$RID"
  unset SLEEP_HOOK
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer held only by its server"* ]]
  cmp "$API/requests" "$BATS_TEST_TMPDIR/took"
}

@test "an answer from a server that was replaced during the last request is not credited" {
  lib; finish_ready
  takeover_after "/instances/$PROBE/trace"
  run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer held only by its server"* ]]
  jq -e '.pass == false' "$REC"
}

@test "dry-run under another parent, or with its descriptors open but unlocked, is refused" {
  lib; dev_ready
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  # Both locks held by this parent, but the marker names another wrapper.
  run bash -c '
    exec 9> "$ARB_DEV_ROOT/.arbdev.lock"; flock -n 9; exec 7> "$ARB_DEV_CONTAINER_LOCK"; flock -n 7
    jq -c ".wrapper_pid = 1" "$ARB_DEV_ROOT/maintenance" > "$ARB_DEV_ROOT/m.tmp" && mv "$ARB_DEV_ROOT/m.tmp" "$ARB_DEV_ROOT/maintenance"
    "$0" dry-run --target dev --rehearsal "$1" --approve "$2" --foreground; rc=$?; exit $rc' "$SCRIPT" "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"our parent as its wrapper"* ]]
  # The right parent and paths, but nobody holds the locks.
  run bash -c '
    exec 9> "$ARB_DEV_ROOT/.arbdev.lock"; exec 7> "$ARB_DEV_CONTAINER_LOCK"
    jq -c --argjson p $$ ".wrapper_pid = \$p" "$ARB_DEV_ROOT/maintenance" > "$ARB_DEV_ROOT/m.tmp" && mv "$ARB_DEV_ROOT/m.tmp" "$ARB_DEV_ROOT/maintenance"
    "$0" dry-run --target dev --rehearsal "$1" --approve "$2" --foreground; rc=$?; exit $rc' "$SCRIPT" "$RID" "$DIGEST"
  [ "$status" -ne 0 ]; [[ "$output" == *"descriptor 9"* ]]
  [ "$(requests "$API")" = 0 ]
}

# --- review round 2 -------------------------------------------------------------------

@test "a hold report without its clock key, with a bad clock, or quiet under 10 s is never a clean sweep" {
  lib; held_ready
  for r in '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30}' \
           '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":"yesterday"}' \
           '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":"2026-02-31T10:00:00Z"}' \
           '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":"2026-01-01T10:00:00+12:60"}' \
           '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":"2026-01-01T10:00:00+24:00"}' \
           '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":"2026-01-01T10:00:00Z\n"}' \
           '{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":0,"last_instance_update":null}'; do
    rm -f "$PROMOTE_DIR/state.json" "$FLAG"; dev_preconditions "$RID" "$DIGEST" > /dev/null; echo 1000000 > "$CLOCK"
    route "$API" "GET /api/v1/system/hold" "{\"code\":200,\"body\":$r}"
    SLEEP_STEP=60 run dry_run_steps "$RID"
    [ "$status" -ne 0 ]; [[ "$output" == *"did not settle"* ]]; [ "$(stopped)" = 0 ]
  done
}

@test "a clock with a zone offset or fractional seconds is well formed" {
  lib; held_ready
  route "$API" "GET /api/v1/system/hold" '{"code":200,"body":{"held":true,"configured":true,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":"2026-12-10T00:00:01.5+01:00"}}'
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
}

@test "the start names the container bound at the precheck, and checks its mounts before any request" {
  lib; finish_ready
  # The container came back with another root's home.
  printf 'case "$*" in "start $CTR") : > "$BATS_TEST_TMPDIR/running" ;; esac\n' > "$STUB/docker.hook"
  STUB_HOME=/elsewhere/home run dry_run_finish "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"mount"* ]]
  grep -qx "start $CTR" "$DOCKER_LOG"; [ "$(grep -c '^start arbitron-dev' "$DOCKER_LOG" || true)" = 0 ]
  [ "$(requests "$API")" = 0 ]; [ -e "$FLAG" ]
}

@test "the stop names the container bound at the precheck, even after the name moves" {
  lib; held_ready
  STUB_ID="$(printf 'e%.0s' {1..64})" run dry_run_steps "$RID"
  [ "$status" -eq 0 ]; grep -qx "stop $CTR" "$DOCKER_LOG"
}

@test "a source replaced while the copy is compared is refused" {
  lib; held_ready
  local real; real="$(command -v sqlite3)"
  printf '#!/bin/bash\ncase "$*" in *backup.db*schema_migrations*) cp "%s" "%s.n"; mv "%s.n" "%s" ;; esac\nexec %s "$@"\n' "$DB" "$DB" "$DB" "$DB" "$real" > "$STUB/sqlite3"
  chmod +x "$STUB/sqlite3"; hash -r
  run dry_run_steps "$RID"
  [ "$status" -ne 0 ]; [[ "$output" == *"replaced during the backup"* ]]
  [ "$(journal_get '.backup // empty')" = "" ]
}

@test "a dev root with an apostrophe backs up" {
  lib
  export ARB_DEV_ROOT_OVERRIDE="$BATS_TEST_TMPDIR/owner's dev"
  held_ready
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]; [ -f "$PROMOTE_DIR/backup.db" ]
}

@test "a database reached through a link backs up the file it names" {
  lib; dev_ready
  d="$ARB_DEV_ROOT/home/.arbitron/data"
  mv "$d/arbitron.db" "$d/real.db"; ln -s real.db "$d/arbitron.db"
  ln -sfn "$d/real.db" "$ARB_PROC/101/fd/9"
  dev_preconditions "$RID" "$DIGEST" > /dev/null
  route "$API" "GET /api/v1/system/hold" "$HOLD_OK"; fake_clock
  printf 'case "$*" in "stop $CTR") rm -f "$BATS_TEST_TMPDIR/running" ;; esac\n' > "$STUB/docker.hook"
  run dry_run_steps "$RID"
  [ "$status" -eq 0 ]
}

@test "an inherited lock is recognised through a spelling with /./ or a trailing slash" {
  lib
  d="$BATS_TEST_TMPDIR/locks"; mkdir -p "$d"
  exec 9> "$d/./x.lock"; flock -n 9
  held_on 9 "$d/x.lock"
  held_on 9 "$d//x.lock"
  exec 9>&-
}

@test "a database bound by a relative path still backs up from the rehearsal directory" {
  lib; held_ready
  # The precheck ran with a relative dev root: its bound path is relative.
  cd "$BATS_TEST_TMPDIR"
  rel="${ARB_DEV_ROOT#"$BATS_TEST_TMPDIR"/}/home/.arbitron/data/arbitron.db"
  journal_set precheck "$(jq -cn --arg h "$rel" '{db: {host: $h}}')"
  rm -f "$BATS_TEST_TMPDIR/running"
  run dev_backup
  [ "$status" -eq 0 ]; [ -f "$PROMOTE_DIR/backup.db" ]
}

@test "a database bound by a path relative to / backs up" {
  lib; held_ready
  cd /
  journal_set precheck "$(jq -cn --arg h "${ARB_DEV_ROOT#/}/home/.arbitron/data/arbitron.db" '{db: {host: $h}}')"
  rm -f "$BATS_TEST_TMPDIR/running"
  run dev_backup
  [ "$status" -eq 0 ]; [ -f "$PROMOTE_DIR/backup.db" ]
}

# --- PR 4: the rehearsal binding --------------------------------------------------

RD="$(printf 'd%.0s' {1..64})"
# rehearsed <id> <digest> <activation> <completed_at> [pass]: a rehearsal record
rehearsed() {
  mkdir -p "$ARB_DEV_ROOT/rehearsals"
  jq -n --arg id "$1" --arg dg "$2" --arg a "$3" --arg at "$4" --argjson p "${5:-true}" \
    '{rehearsal: $id, sha: "s1", digest: $dg, migrations: [1, 2], probe: "p", pass: $p, activation: $a, completed_at: $at}' \
    > "$ARB_DEV_ROOT/rehearsals/$1.json"
}
rehearse_ready() {
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/devroot"
  mkdir -p "$ARB_DEV_ROOT/builds"
  mkbuild "$ARB_DEV_ROOT/builds" s1 >/dev/null
  activate "$ARB_DEV_ROOT/builds" s1 "$A1" 2026-12-10T08:00:00Z
}

@test "a passing rehearsal of the approved digest, of the current activation and after it, binds" {
  lib; rehearse_ready
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  run bind_rehearsal "$RD"
  [ "$status" -eq 0 ]; [ "$output" = r1 ]
}

@test "no passing rehearsal of the approved digest refuses" {
  lib; rehearse_ready
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z false
  rehearsed r2 "$(printf 'e%.0s' {1..64})" "$A1" 2026-12-10T09:00:00Z
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
}

@test "a redeploy of identical bytes invalidates the old rehearsal" {
  lib; rehearse_ready
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  activate "$ARB_DEV_ROOT/builds" s1 "$A2" 2026-12-10T10:00:00Z
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
  # Even a rehearsal of the old activation that finished after the redeploy.
  rehearsed r1 "$RD" "$A1" 2026-12-10T11:00:00Z
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
}

@test "a rehearsal completed at or before the activation does not bind" {
  lib; rehearse_ready
  for at in 2026-12-10T08:00:00Z 2026-12-10T07:59:59Z not-a-time; do
    rehearsed r1 "$RD" "$A1" "$at"
    run bind_rehearsal "$RD"
    [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
  done
}

@test "a rehearsal record that is a link, or not a .json file, does not bind" {
  lib; rehearse_ready
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  mv "$ARB_DEV_ROOT/rehearsals/r1.json" "$BATS_TEST_TMPDIR/elsewhere.json"
  ln -s "$BATS_TEST_TMPDIR/elsewhere.json" "$ARB_DEV_ROOT/rehearsals/r1.json"
  jq '.rehearsal = "r2"' "$BATS_TEST_TMPDIR/elsewhere.json" > "$ARB_DEV_ROOT/rehearsals/r2.json.bak"
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
}

@test "dev with no active build refuses the rehearsal binding" {
  lib; rehearse_ready
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  rm "$ARB_DEV_ROOT/builds/active.json"
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no active build"* ]]
}

@test "a redeploy while the rehearsals are read refuses the binding" {
  lib; rehearse_ready
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v date)"
  printf '#!/bin/bash\n[ -e "%s/once" ] || { : > "%s/once"; exec %s "$@"; }\nsed -i "s/%s/%s/" "%s"\nexec %s "$@"\n' \
    "$st" "$st" "$real" "$A1" "$A2" "$ARB_DEV_ROOT/builds/active.json" "$real" > "$st/date"
  chmod +x "$st/date"
  PATH="$st:$PATH" run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"activation changed while its rehearsals were read"* ]]
}

@test "a rehearsal record under another record's name does not bind" {
  lib; rehearse_ready
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  mv "$ARB_DEV_ROOT/rehearsals/r1.json" "$ARB_DEV_ROOT/rehearsals/r2.json"
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
}

# --- PR 4: the flag path carry-overs (PR 1 final review) ---------------------

@test "a config link whose target passes through a switched directory link is refused" {
  lib
  unit "" "" ""
  mkdir -p "$U/relA" "$U/relB"
  printf 'queue:\n  holdflagpath: /srv/a\n' > "$U/relA/config.yaml"
  printf 'queue:\n  holdflagpath: /srv/b\n' > "$U/relB/config.yaml"
  ln -s "$U/relA" "$U/current"
  ln -s "$U/current/config.yaml" "$U/link.yaml"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/link.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"passes through a link"* ]]
  # A relative target through a link, and a link to a link through one.
  ln -sfn current/config.yaml "$U/link.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"passes through a link"* ]]
  ln -s "$U/current/config.yaml" "$U/hop.yaml"; ln -sfn "$U/hop.yaml" "$U/link.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"passes through a link"* ]]
}

@test "a config link to a link in a real directory still resolves" {
  lib
  unit "" "" ""
  printf 'queue:\n  holdflagpath: /srv/a\n' > "$U/real.yaml"
  ln -s real.yaml "$U/hop.yaml"; ln -s "$U/hop.yaml" "$U/link.yaml"
  touch -h -d '-1 minute' "$U/hop.yaml" "$U/link.yaml"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/link.yaml"
  run fp "$EXE_DG"
  [ "$status" -eq 0 ]; [ "$output" = /srv/a ]
}

@test "an intermediate config link repointed after the start is unresolved" {
  lib
  unit "" "" ""
  printf 'queue:\n  holdflagpath: /srv/a\n' > "$U/a.yaml"
  printf 'queue:\n  holdflagpath: /srv/b\n' > "$U/b.yaml"
  ln -s "$U/a.yaml" "$U/hop.yaml"; ln -s "$U/hop.yaml" "$U/link.yaml"
  touch -h -d '-1 minute' "$U/hop.yaml" "$U/link.yaml"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/link.yaml"
  ln -sfn "$U/b.yaml" "$U/hop.yaml"; touch -h -d '+2 minutes' "$U/hop.yaml"
  run fp "$EXE_DG"
  [ "$status" -ne 0 ]; [[ "$output" == *"hop.yaml changed after"* ]]
}

@test "a config link loop is refused, never followed forever" {
  lib
  unit "" "" ""
  ln -s "$U/loop.yaml" "$U/loop.yaml"; touch -h -d '-1 minute' "$U/loop.yaml"
  running $'HOME=/srv/home' "$U/bin/arbitron" serve --config "$U/loop.yaml"
  # In a subprocess with a time limit: a walk that never ends fails the test.
  resolver
  export PATH PROMOTE_PROC UNIT_PID UNIT_START RESOLVER
  run timeout 30 bash -c 'set -euo pipefail; PROMOTE_SOURCE_ONLY=1 . "$1"; server_settings 4242 "$2" "$RESOLVER" "$(date -d "$UNIT_START" +%s)"' _ "$SCRIPT" "$EXE_DG"
  # resolve refuses the loop (no such file) before the walk would.
  [ "$status" -ne 0 ]; [ "$status" -ne 124 ]; [[ "$output" == *"config resolve refused"* || "$output" == *"too many links"* ]]
}

# --- PR 4: the first promotion's gate ----------------------------------------------

FP_DG="$(printf 'a%.0s' {1..64})"
FP_FLAG="/srv/home/.arbitron/maintenance"
FP_UNCONF='{"held":false,"configured":false,"walkers":[],"turns":[],"quiet":true,"quiet_seconds":30,"last_instance_update":null}'

@test "the first promotion passes its gate: not configured, the named digest running, an approved flag line" {
  lib
  run first_promotion_gate "$FP_UNCONF" "$FP_DG" "$FP_DG" "$FP_FLAG" "$FP_FLAG"
  [ "$status" -eq 0 ]
}

@test "a running digest that does not match --first-promotion is refused" {
  lib
  run first_promotion_gate "$FP_UNCONF" "$FP_DG" "$(printf 'b%.0s' {1..64})" "$FP_FLAG" "$FP_FLAG"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the digest named by --first-promotion"* ]]
  for bad in "" short "${FP_DG^^}"; do
    run first_promotion_gate "$FP_UNCONF" "$FP_DG" "$bad" "$FP_FLAG" "$FP_FLAG"
    [ "$status" -ne 0 ]
  done
  # A running digest that could not be read is never matched by an empty or
  # malformed --first-promotion of the same spelling.
  for bad in "" short "${FP_DG^^}"; do
    run first_promotion_gate "$FP_UNCONF" "$bad" "$bad" "$FP_FLAG" "$FP_FLAG"
    [ "$status" -ne 0 ]; [[ "$output" == *"sha256 digest"* ]]
  done
}

@test "a server that already names its flag, or answers no clear configured, is not a first promotion" {
  lib
  for r in '{"configured":true,"held":false}' '{"configured":"false"}' '{"held":false}' 'not json'; do
    run first_promotion_gate "$r" "$FP_DG" "$FP_DG" "$FP_FLAG" "$FP_FLAG"
    [ "$status" -ne 0 ]; [[ "$output" == *"configured: false"* ]]
  done
}

@test "the first promotion's prospective flag line must pass the flag rules" {
  lib
  for p in '~/.arbitron/maintenance' 'srv/home/.arbitron/maintenance' '/srv/other/maintenance'; do
    run first_promotion_gate "$FP_UNCONF" "$FP_DG" "$FP_DG" "$p" "$FP_FLAG"
    [ "$status" -ne 0 ]; [[ "$output" == *"hold flag path"* ]]
  done
}

@test "a rehearsal or activation without a timestamp in the writers' form does not bind" {
  lib; rehearse_ready
  for at in "" "today" "2026-12-10 09:00:00" "2026-12-10T09:00:00+00:00"; do
    rehearsed r1 "$RD" "$A1" "$at"
    run bind_rehearsal "$RD"
    [ "$status" -ne 0 ]
  done
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:00:00Z
  for at in "" "yesterday"; do
    # (activate defaults an empty time: set it on the record itself.)
    jq --arg at "$at" '.activated_at = $at' "$ARB_DEV_ROOT/builds/active.json" > "$BATS_TEST_TMPDIR/a.json"
    mv "$BATS_TEST_TMPDIR/a.json" "$ARB_DEV_ROOT/builds/active.json"
    run bind_rehearsal "$RD"
    [ "$status" -ne 0 ]; [[ "$output" == *"no activation and time"* ]]
  done
}

@test "a hold answer of more than one JSON value is not a first promotion" {
  lib
  run first_promotion_gate "$(printf '%s\n%s' '{"configured":true}' "$FP_UNCONF")" "$FP_DG" "$FP_DG" "$FP_FLAG" "$FP_FLAG"
  [ "$status" -ne 0 ]; [[ "$output" == *"not a first promotion"* ]]
  run first_promotion_gate "[$FP_UNCONF]" "$FP_DG" "$FP_DG" "$FP_FLAG" "$FP_FLAG"
  [ "$status" -ne 0 ]
}

@test "a rehearsal file of two records, or an activation of two, does not bind" {
  lib; rehearse_ready
  # A passing record, then a failed one: the first must not decide alone.
  rehearsed r2 "$RD" "$A1" 2026-12-10T09:00:00Z
  rehearsed r1 "$RD" "$A1" 2026-12-10T09:30:00Z false
  cat "$ARB_DEV_ROOT/rehearsals/r2.json" "$ARB_DEV_ROOT/rehearsals/r1.json" > "$BATS_TEST_TMPDIR/two.json"
  rm "$ARB_DEV_ROOT/rehearsals/r1.json"; mv "$BATS_TEST_TMPDIR/two.json" "$ARB_DEV_ROOT/rehearsals/r2.json"
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no passing rehearsal"* ]]
  rehearsed r3 "$RD" "$A1" 2026-12-10T09:00:00Z
  run bind_rehearsal "$RD"
  [ "$status" -eq 0 ]; [ "$output" = r3 ]
  cat "$ARB_DEV_ROOT/builds/active.json" "$ARB_DEV_ROOT/builds/active.json" > "$BATS_TEST_TMPDIR/a.json"
  mv "$BATS_TEST_TMPDIR/a.json" "$ARB_DEV_ROOT/builds/active.json"
  run bind_rehearsal "$RD"
  [ "$status" -ne 0 ]; [[ "$output" == *"no activation and time"* ]]
}
