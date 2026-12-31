#!/usr/bin/env bats
# scripts/ops/shell-prune.sh: the evidence for removing shell tests, on a small
# fixture repository. Its suite's lines are written with T for the test keyword,
# because bats rewrites any line of this file that starts with it.
#
# shellcheck disable=SC2016 # the fixture scripts expand their own variables

load helpers

bats_require_minimum_version 1.5.0

setup() {
  arb_setup
  PRUNE="$BATS_TEST_DIRNAME/../../scripts/ops/shell-prune.sh"
  R="$T/repo"
  export TMPDIR="$T/tmp"
  mkdir -p "$TMPDIR"
  mkrepo "$R"
  commit_file "$R" scripts/pick.sh '#!/bin/sh
if [ "$1" = a ]; then
  echo apple
else
  echo berry
fi'
  # b runs the script in a cleared environment, through a link to sh, as a suite
  # with an isolated PATH does; a2 goes on to run a copy of it
  # from outside the repository. b also leaves a file in its own tree.
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "a1 says \"apple\" (.*) [x]|y" { [ "$(sh scripts/pick.sh a)" = apple ]; }
T "a2" {
  [ "$(sh scripts/pick.sh a)" = apple ]
  printf "echo copied\n" > "$BATS_TEST_TMPDIR/copy.sh"
  sh "$BATS_TEST_TMPDIR/copy.sh"
}
T "b" {
  ln -s "$(command -v sh)" "$BATS_TEST_TMPDIR/sh"
  [ "$(env -i PATH="$BATS_TEST_TMPDIR" sh scripts/pick.sh z)" = berry ]
  [ -z "$(git remote)" ]
  touch litter
}'
  cd "$R" || return 1
}

# suite <body>: commit <body> as tests/s.bats.
suite() { commit_file "$R" tests/s.bats "$(printf '%s\n' "$1" | sed 's/^T /@test /')"; }

# batch <title>...: the remove file.
batch() { printf '%s\n' "$@" > "$T/remove"; }

A1='a1 says "apple" (.*) [x]|y'

# state: everything in the caller's tree a command could change.
state() { git -C "$R" status --porcelain --ignored; git -C "$R" for-each-ref; git -C "$R" rev-parse HEAD; }

# prune <args>...: run the tool, then require that it left the caller's tree and
# the temporary directory as it found them.
prune() {
  local before
  before="$(state)"
  run --separate-stderr bash "$PRUNE" "$@"
  [ "$(state)" = "$before" ]
  [ -z "$(ls -A "$TMPDIR")" ]
}

# refused <text>: exit 2, one line on stderr holding <text>, nothing on stdout.
refused() {
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  [ "${#stderr_lines[@]}" -eq 1 ]
  [[ "$stderr" == *"$1"* ]]
}

@test "check refuses a batch that loses a covered line" {
  batch "$A1" ""
  prune check tests/s.bats "$T/remove"
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = "{\"removed\":[\"a1 says \\\"apple\\\" (.*) [x]|y\"],\"lost_lines\":[]}" ]

  batch "$A1" a2
  prune check tests/s.bats "$T/remove"
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | join(" ")')" = "outside/copy.sh:1 scripts/pick.sh:3" ]

  batch b
  prune check "$R/tests/s.bats" "$T/remove"
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | join(" ")')" = "scripts/pick.sh:5" ]

  : > "$T/remove"
  prune check tests/s.bats "$T/remove"
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = '{"removed":[],"lost_lines":[]}' ]
}

@test "bad input is refused" {
  local args text
  : > "$T/empty"
  mkdir "$T/nopatches"
  printf 'x\n' > "$T/untracked.bats"
  cp "$T/untracked.bats" tests/untracked.bats
  # The arguments, then the message. None of these needs a suite run.
  while IFS='|' read -r args text; do
    echo "case: $args"
    # shellcheck disable=SC2086
    prune $args
    refused "$text"
  done <<CASES
|usage
check tests/s.bats|usage
check tests/untracked.bats $T/empty|not a tracked .bats file
check scripts/pick.sh $T/empty|not a tracked .bats file
check tests $T/empty|not a tracked .bats file
check tests/s.bats $T/missing|cannot read
faults tests/s.bats $T/empty $T/nopatches|empty
CASES
  rm tests/untracked.bats

  batch a2
  prune faults tests/s.bats "$T/remove" "$T/nopatches"
  refused "no *.patch files"

  cd scripts
  run --separate-stderr bash "$PRUNE" check ../tests/s.bats "$T/empty"
  refused "repository root"
  cd "$R" || return 1

  echo >> scripts/pick.sh
  prune check tests/s.bats "$T/empty"
  refused "uncommitted changes"
}

@test "a batch the suite cannot answer for is refused" {
  local titles text
  suite '
T "one" { true; }
T "two" { true; }
T "later" { skip "not yet"; }'
  # The batch (titles split on +), then the message.
  while IFS='|' read -r titles text; do
    echo "case: $titles"
    tr + '\n' <<<"$titles" > "$T/remove"
    prune check tests/s.bats "$T/remove"
    refused "$text"
  done <<'CASES'
three|not a test
one+one|listed twice
later|skipped
one+two+later|every test
one|no script line
CASES

  # bats rejects a repeated title itself; titles that differ only in what bats
  # expands away reach the tool as two tests of one name.
  suite '
T "same$x" { true; }
T "same$y" { true; }
T "other" { true; }'
  batch same
  prune check tests/s.bats "$T/remove"
  refused "used by two tests"
}

@test "a suite that fails, outlasts its limit or changes under tracing is refused" {
  local body text
  : > "$T/empty"
  # The one test's body, then the message.
  while IFS='|' read -r body text; do
    echo "case: $body"
    suite "$(printf 'T "odd one" { %b; }' "$body")"
    SHELL_PRUNE_TIMEOUT=8 prune check tests/s.bats "$T/empty"
    refused "$text"
  done <<'CASES'
false|did not pass
true; }\nteardown_file() { false|did not finish
sleep 30|time limit
[ -z "$(sh -c 'echo $BASH_VERSION')" ]|tracing changed the result of: odd one
sh -c 'set +x'|turns tracing off
CASES
}

@test "faults sorts each patch and refuses the batch for any it cannot clear" {
  # order.sh is read by a2 (in the batch) and by c, which only checks it when
  # a2 has not run first: c can fail in the reduced suite alone.
  commit_file "$R" scripts/order.sh 'echo ok'
  commit_file "$R" scripts/limit.sh 'echo ok'
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "a1" { [ "$(sh scripts/pick.sh a)" = apple ]; }
T "a2" { touch "$BATS_FILE_TMPDIR/a2"; [ "$(sh scripts/order.sh)" = ok ]; }
T "b" { [ "$(sh scripts/pick.sh z)" = berry ]; }
T "c" { [ -e "$BATS_FILE_TMPDIR/a2" ] || [ "$(sh scripts/order.sh)" = ok ]; }
T "d" { [ "$(sh scripts/limit.sh)" = ok ]; }'
  mkdir "$T/p"
  # patch <name> <file> <sed>: a patch making that edit.
  patch() {
    sed -i "$3" "$2"
    git diff > "$T/p/$1.patch"
    git checkout -q .
  }
  patch kept scripts/pick.sh 's/berry/plum/'
  patch only-a2 scripts/order.sh 's/ok/bad/'
  patch unseen scripts/pick.sh 's/^if/# note\nif/'
  patch slow scripts/limit.sh 's/echo ok/sleep 60/'
  printf 'not a patch\n' > "$T/p/broken.patch"
  batch a2
  SHELL_PRUNE_TIMEOUT=15 prune faults tests/s.bats "$T/remove" "$T/p"
  [ "$status" -eq 1 ]
  [ "$(j '.patches | tojson')" = '["broken.patch","kept.patch","only-a2.patch","slow.patch","unseen.patch"]' ]
  [ "$(j '.lost | tojson')" = '[]' ]
  [ "$(j '.not_caught_before | tojson')" = '["unseen.patch"]' ]
  # only-a2 is "caught" without a2 only by a test the full suite never failed.
  [ "$(j '.incomplete | tojson')" = '["broken.patch","only-a2.patch","slow.patch"]' ]

  # With c gone too, nothing left can fail for it; kept stays caught by b.
  rm "$T/p/broken.patch" "$T/p/slow.patch" "$T/p/unseen.patch"
  batch a2 c
  prune faults tests/s.bats "$T/remove" "$T/p"
  [ "$status" -eq 1 ]
  [ "$(j '.lost | tojson')" = '["only-a2.patch"]' ]
  [ "$(j '.not_caught_before + .incomplete | tojson')" = '[]' ]

  rm "$T/p/only-a2.patch"
  prune faults tests/s.bats "$T/remove" "$T/p"
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = '{"patches":["kept.patch"],"lost":[],"not_caught_before":[],"incomplete":[]}' ]

  # A fault belongs in the code under test.
  patch cheat tests/s.bats 's/berry/plum/'
  prune faults tests/s.bats "$T/remove" "$T/p"
  refused "cheat.patch changes a .bats or .bash file"
}

@test "a signal stops the run and removes its temporary copy" {
  local sig pid i
  : > "$T/empty"
  suite "T \"slow\" { touch '$T/started'; sleep 60; }"
  for sig in INT TERM HUP; do
    rm -f "$T/started"
    env --default-signal=INT bash "$PRUNE" check tests/s.bats "$T/empty" > "$T/out" 2> "$T/err" 3>&- &
    pid=$!
    for ((i = 0; i < 300; i++)); do
      [ -e "$T/started" ] && break
      sleep 0.1
    done
    [ -e "$T/started" ]
    kill -s "$sig" "$pid"
    status=0
    wait "$pid" || status=$?
    [ "$status" -eq 2 ]
    [ ! -s "$T/out" ]
    [ -z "$(ls -A "$TMPDIR")" ]
  done
}
