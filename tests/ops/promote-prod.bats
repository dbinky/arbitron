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
