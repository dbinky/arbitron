#!/usr/bin/env bats
# Tests for scripts/ops/promote-prod.sh, the first version (build-only, never
# acts on prod). Design: docs/designs/2026-12-09-promote-prod.md.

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
  jq -n --arg sha "$sha" --arg b "$(sha256sum < "$b/$sha/BUILD.json" | cut -d' ' -f1)" --arg act "$3" \
    '{sha: $sha, build: $b, activation: $act}' > "$b/active.json"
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
  cat > "$STUB/systemctl" <<SH
#!/bin/sh
[ "\$1" = show ] || exit 1
echo "Environment=HOME=$BATS_TEST_TMPDIR ${1:-}"
echo "EnvironmentFiles=$U/arbitron.env (ignore_errors=no)"
echo "ExecStart={ path=/opt/arbitron ; argv[]=/opt/arbitron serve --config $U/config.yaml ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }"
echo "User=nobody"
SH
  chmod +x "$STUB/systemctl"; hash -r
}

@test "the flag path comes from the unit's config when nothing overrides it" {
  lib
  unit "" "" $'server:\n  port: 8080\nqueue:\n  maxconcurrent: 2\n  holdflagpath: "/srv/flag"\n'
  run flag_path_for_unit arbitron
  [ "$status" -eq 0 ]
  [ "$output" = /srv/flag ]
}

@test "the unit's environment overrides the config, and its environment file overrides Environment= (systemd's order)" {
  lib
  unit "" "ARBITRON_QUEUE_HOLDFLAGPATH=/env/file" $'queue:\n  holdflagpath: /cfg\n'
  [ "$(flag_path_for_unit arbitron)" = /env/file ]
  unit "ARBITRON_QUEUE_HOLDFLAGPATH=/env/unit" "ARBITRON_QUEUE_HOLDFLAGPATH=/env/file" $'queue:\n  holdflagpath: /cfg\n'
  [ "$(flag_path_for_unit arbitron)" = /env/file ]
}

@test "no flag path anywhere prints nothing" {
  lib
  unit "" "" $'queue:\n  maxconcurrent: 2\n'
  run flag_path_for_unit arbitron
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "a holdflagpath outside the queue section is not the flag" {
  lib
  unit "" "" $'other:\n  holdflagpath: /wrong\nqueue:\n  maxconcurrent: 2\n'
  [ -z "$(flag_path_for_unit arbitron)" ]
  unit "" "" $'queue:\n  maxconcurrent: 2\nother:\n  holdflagpath: /wrong\n'
  [ -z "$(flag_path_for_unit arbitron)" ]
}

@test "two holdflagpath lines are refused as ambiguous" {
  lib
  unit "" "" $'queue:\n  holdflagpath: /a\n  holdflagpath: /b\n'
  run flag_path_for_unit arbitron
  [ "$status" -ne 0 ]
  [[ "$output" == *"ambiguous"* ]]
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
  [[ "$output" == *"/tmp/maintenance"* ]]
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
  run flag_remove_own "$BATS_TEST_TMPDIR/none" p1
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
