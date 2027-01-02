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
  declare -gA others=()
  PRUNE="$BATS_TEST_DIRNAME/../../scripts/ops/shell-prune.sh"
  R="$T/repo"
  export TMPDIR="$T/tmp" HOME="$T/home"
  mkdir -p "$TMPDIR" "$HOME"
  mkrepo "$R"
  commit_file "$R" scripts/pick.sh '#!/bin/sh
if [ "$1" = a ]; then
  echo apple
else
  echo berry
fi'
  # b runs the script in a cleared environment, through a link to sh, as a suite
  # with an isolated PATH does, and leaves a file in its own tree. a1 also runs a
  # copy of the script and a2 one of two files that are the same; a2 and b each
  # run a run.sh of their own, and b's names directories that differ from one run
  # to the next.
  commit_file "$R" scripts/twin1.sh 'echo twin'
  commit_file "$R" scripts/twin2.sh 'echo twin'
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "a1 says \"apple\" (.*) [x]|y" {
  cp scripts/pick.sh "$BATS_TEST_TMPDIR/copy.sh"
  [ "$(sh "$BATS_TEST_TMPDIR/copy.sh" a)" = apple ]
}
T "a2" {
  [ "$(sh scripts/pick.sh a)" = apple ]
  printf "echo a2\n" > "$BATS_TEST_TMPDIR/run.sh"
  sh "$BATS_TEST_TMPDIR/run.sh"
  cp scripts/twin2.sh "$BATS_TEST_TMPDIR/copy.sh"
  sh "$BATS_TEST_TMPDIR/copy.sh"
}
T "b" {
  ln -s "$(command -v sh)" "$BATS_TEST_TMPDIR/sh"
  [ "$(env -i PATH="$BATS_TEST_TMPDIR" sh scripts/pick.sh z)" = berry ]
  [ -z "$(git remote)" ]
  printf "echo b %s %s\n" "$BATS_TEST_TMPDIR" "$(mktemp -d)" > "$BATS_TEST_TMPDIR/run.sh"
  sh "$BATS_TEST_TMPDIR/run.sh"
  touch litter
}
T "last" { [ -f scripts/pick.sh ]; }'
  cd "$R" || return 1
}

# Whatever a failed test left running: its background processes and the suite's sleepers.
teardown() {
  local p
  for p in "${others[@]}"; do kill "$p" 2>/dev/null || true; done
  [ ! -f "$T/pids" ] || while read -r p; do kill -KILL "$p" 2>/dev/null || true; done < "$T/pids" || return
  clean_test_tmp
}

# suite <body> [path]: commit <body> as tests/s.bats, or as this file.
suite() { commit_file "$R" "${2:-tests/s.bats}" "$(printf '%s\n' "$1" | sed 's/^T /@test /')"; }

# batch <title>...: the remove file.
batch() { printf '%s\n' "$@" > "$T/remove"; }

A1='a1 says "apple" (.*) [x]|y'

# patch <name> <file> <sed>: a patch in $T/p making that edit.
patch() {
  sed -i "$3" "$2"
  git diff > "$T/p/$1.patch"
  git checkout -q .
}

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

# beside <name> <seconds> <mode and options> [patch-dir]: start the tool on s.bats and
# the current batch, in a copy of the repository and with this time limit, and go on.
beside() {
  local words
  read -ra words <<<"$3"
  git clone -q "$R" "$T/$1"
  mkdir "$T/$1.tmp"
  cp "$T/remove" "$T/$1.remove"
  (cd "$T/$1" && TMPDIR="$T/$1.tmp" SHELL_PRUNE_TIMEOUT="$2" exec bash "$PRUNE" "${words[@]}" tests/s.bats "$T/$1.remove" "${@:4}") \
    > "$T/$1.out" 2> "$T/$1.err" 3>&- &
  others[$1]=$!
}

# landed <name>: wait for that run, then set what prune sets.
landed() {
  status=0
  wait "${others[$1]}" || status=$?
  output="$(< "$T/$1.out")"
  stderr="$(< "$T/$1.err")"
  mapfile -t stderr_lines < "$T/$1.err"
  [ -z "$(ls -A "$T/$1.tmp")" ]
}

# refused <text>: exit 2, one line on stderr holding <text>, nothing on stdout.
refused() {
  [ "$status" -eq 2 ]
  [ -z "$output" ]
  [ "${#stderr_lines[@]}" -eq 1 ]
  [[ "$stderr" == *"$1"* ]]
}

# gone: every process the suite left behind is dead.
gone() {
  local p i
  [ -s "$T/pids" ]
  while read -r p; do
    for ((i = 0; i < 50; i++)); do
      [[ "$(ps -o stat= -p "$p")" == [!Z]* ]] || break
      sleep 0.1
    done
    [[ "$(ps -o stat= -p "$p")" != [!Z]* ]]
  done < "$T/pids"
  rm "$T/pids"
}

@test "check refuses a batch that loses a covered line" {
  batch "$A1" a2 b
  beside most 1200 check
  batch "$A1" ""
  prune check "$R/tests/s.bats" "$T/remove"
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = "{\"removed\":[\"a1 says \\\"apple\\\" (.*) [x]|y\"],\"lost_lines\":[],\"untraced\":[]}" ]

  # a1 and a2 cover for each other, and the two scripts called run.sh are not one.
  landed most
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | map(sub("@[0-9a-f]{12}:"; "@DIGEST:")) | join(" ")')" = "outside/run.sh@DIGEST:1 outside/run.sh@DIGEST:1 scripts/pick.sh:2 scripts/pick.sh:3 scripts/pick.sh:5 scripts/twin1.sh=scripts/twin2.sh:1" ]
}

@test "bad input is refused" {
  local args text
  : > "$T/empty"
  mkdir "$T/nopatches"
  printf 'x\n' > "$T/untracked.bats"
  commit_file "$R" tests/w.bats ''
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
check --with|usage
check --with tests/missing.bats tests/s.bats $T/empty|tests/missing.bats is not a tracked .bats file
check --with ./tests/s.bats tests/s.bats $T/empty|tests/s.bats is given twice
check --with tests/w.bats --with ./tests/w.bats tests/s.bats $T/empty|tests/w.bats is given twice
check --jobs 2 tests/s.bats $T/empty|usage
faults --jobs 0 tests/s.bats $T/empty $T/nopatches|--jobs takes 1 to 4
faults --jobs 5 tests/s.bats $T/empty $T/nopatches|--jobs takes 1 to 4
CASES
  rm tests/untracked.bats

  batch a2
  prune faults tests/s.bats "$T/remove" "$T/nopatches"
  refused "no *.patch files"

  mkdir -p "$T/odd/dir.patch"
  printf 'x\n' > "$T/odd/ok.patch"
  prune faults tests/s.bats "$T/remove" "$T/odd"
  refused "dir.patch is not a readable file"

  # The clone of a fault run could not keep either tag as it is, which git describe
  # or the history of the later one shows.
  rmdir "$T/odd/dir.patch"
  git tag -a -m one v1
  prune faults tests/s.bats "$T/remove" "$T/odd"
  refused "these tags would not survive a changed HEAD: v1"
  git tag -d v1
  git tag later "$(git commit-tree -p HEAD -m later 'HEAD^{tree}')"
  prune faults tests/s.bats "$T/remove" "$T/odd"
  refused "these tags would not survive a changed HEAD: later"
  git tag -d later

  cd scripts
  run --separate-stderr bash "$PRUNE" check ../tests/s.bats "$T/empty"
  refused "repository root"
  cd "$R" || return 1

  echo >> scripts/pick.sh
  prune check tests/s.bats "$T/empty"
  refused "uncommitted changes"
}

@test "a batch the suite cannot answer for is refused" {
  local titles text body i texts=()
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

  # The body of a --with suite, then the message.
  batch one
  while IFS='~' read -r body text; do
    commit_file "$R" tests/w.bats "${body/#T /@test }"
    beside "w${#texts[@]}" 1200 "check --with tests/w.bats"
    texts+=("$text")
  done <<'CASES'
# none~tests/w.bats has no test
T "two" { true; }~used by two tests: two
T "w" { false; }~tests/w.bats did not pass: w
T "w" { skip; }~skipped, so the run says nothing about it: w
T "w" { [ -z "$(sh -c 'echo $BASH_VERSION')" ]; }~tracing changed the result of: w
CASES
  for i in "${!texts[@]}"; do
    echo "case: ${texts[$i]}"
    landed "w$i"
    refused "${texts[$i]}"
  done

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
  local body text cmd
  : > "$T/empty"
  batch
  suite 'T "slow" { [ -z "$(sh -c "echo \$BASH_VERSION")" ] || sleep 30; }'
  beside slow 6 check
  # The one test's body, then the message.
  while IFS='~' read -r body text; do
    echo "case: $body"
    suite "$(printf 'T "odd one" { %b; }' "$body")"
    prune check tests/s.bats "$T/empty"
    refused "$text"
  done <<'CASES'
false~did not pass
true; }\nteardown_file() { false~did not finish
[ -z "$(sh -c 'echo $BASH_VERSION')" ]~tracing changed the result of: odd one
cd "$BATS_TEST_TMPDIR"; echo : > g.sh; sh g.sh; rm g.sh~cannot find the script
CASES

  # Every command that can turn tracing off is refused by name.
  cat > "$T/off" <<'CASES'
set +x
set +eo xtrace
set -
set - a
command set +x
command -p set +x
command -- set +x
builtin -- set +x
shopt -uo xtrace
PS4=+
export PS4=+
unset -v PS4
CASES
  suite "$(while read -r cmd; do printf 'T "%s" { sh -c "%s || :"; }\n' "$cmd" "$cmd"; done < "$T/off")"
  prune check tests/s.bats "$T/empty"
  refused "turns tracing off"
  while read -r cmd; do
    echo "case: $cmd"
    [[ "$stderr, " == *": $cmd, "* ]]
  done < "$T/off"

  landed slow
  refused "the traced suite ran past its time limit of 6s"
}

@test "a kept test that needs a removed one to run the same way is refused" {
  local sign
  batch first
  # Without first, kept skips when its sh is not traced, then only when it is.
  for sign in -n -z; do
    suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "first" { touch "$BATS_FILE_TMPDIR/ready"; sh scripts/pick.sh a; }
T "kept" {
  [ -e "$BATS_FILE_TMPDIR/ready" ] || [ '"$sign"' "$(sh -c "echo \$BASH_VERSION")" ] || skip
  sh scripts/pick.sh a
}'
    beside "kept$sign" 1200 check
  done
  landed kept-n
  refused "skipped only without the batch: kept"
  landed kept-z
  refused "tracing changed the result of: kept"
}

@test "a test may go when a --with suite covers what it did" {
  local with="--with tests/other.bats --with tests/w.bats"
  # Only w, in a suite of its own, covers berry once b is gone; order.sh stays
  # covered in the main suite. That clean fails must not count as a catch: it sees
  # only whether the tree was changed. The other --with suite runs no script at all.
  commit_file "$R" scripts/order.sh 'echo ok'
  commit_file "$R" tests/other.bats '@test "o" { true; }'
  commit_file "$R" tests/w.bats '@test "w" { [ "$(sh "$BATS_TEST_DIRNAME/../scripts/pick.sh" z)" = berry ]; }'
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "b" { [ "$(sh scripts/pick.sh z; sh scripts/order.sh)" = "$(printf "berry\nok")" ]; }
T "c" { [ "$(sh scripts/order.sh)" = ok ]; }
T "clean" {
  [ -z "$(git status --porcelain --ignored)" ]
  git diff --quiet main
}'
  mkdir "$T/p"
  patch berry scripts/pick.sh 's/berry/plum/'
  patch order scripts/order.sh 's/ok/bad/'
  batch b
  beside check-alone 1200 check
  beside check-with 1200 "check $with"
  beside faults-alone 1200 faults "$T/p"
  beside faults-with 1200 "faults $with" "$T/p"

  landed check-alone
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | join(" ")')" = "scripts/pick.sh:2 scripts/pick.sh:5" ]
  landed check-with
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = '{"removed":["b"],"lost_lines":[],"untraced":[]}' ]
  landed faults-alone
  [ "$status" -eq 1 ]
  [ "$(j '.lost | tojson')" = '["berry.patch"]' ]
  landed faults-with
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = '{"patches":["berry.patch","order.patch"],"lost":[],"not_caught_before":[],"not_caught_by_batch":[],"unproven":[],"incomplete":[],"caught_by":{"berry.patch":["w"],"order.patch":["c"]}}' ]
}

@test "faults sorts each patch and refuses the batch for any it cannot clear" {
  local one_job
  # order.sh is read by a2 (in the batch) and by c, which only checks it when
  # a2 has not run first: c catches it in the suite as it will be. Only a1, which
  # stays, checks that a gives apple. Only a2 checks sole.sh, unless a file from
  # an earlier run is still in TMPDIR. The ci fault commits a file in its clone,
  # which d rejects.
  commit_file "$R" scripts/order.sh 'echo ok'
  commit_file "$R" scripts/limit.sh 'echo ok'
  commit_file "$R" scripts/sole.sh 'echo ok'
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "a1" { [ "$(sh scripts/pick.sh a)" = apple ]; }
T "a2" {
  touch "$BATS_FILE_TMPDIR/a2" "$TMPDIR/a2"
  [ "$(sh scripts/order.sh; sh scripts/sole.sh; sh scripts/pick.sh z)" = "$(printf "ok\nok\nberry")" ]
}
T "b" { [ "$(sh scripts/pick.sh z)" = berry ]; }
T "c" {
  [ -e "$BATS_FILE_TMPDIR/a2" ] || [ "$(sh scripts/order.sh)" = ok ]
  [ -e "$BATS_FILE_TMPDIR/a2" ] || [ ! -e "$TMPDIR/a2" ] || [ "$(sh scripts/sole.sh)" = ok ]
}
T "d" {
  [ "$(sh scripts/limit.sh)" = ok ]
  [ ! -e stray ]
}
T "idle" { sh scripts/pick.sh a; }'
  # With the stuck fault, w1 fails and w2 then outlasts the limit.
  suite 'T "w1" { [ "$(sh "$BATS_TEST_DIRNAME/../scripts/twin1.sh")" = twin ]; }
T "w2" { sh "$BATS_TEST_DIRNAME/../scripts/twin1.sh" slowly; }' tests/w.bats
  mkdir "$T/p" "$T/p-slow" "$T/p-stuck" "$T/p-crash" "$T/p-elsewhere" "$T/p-kept"
  patch ci scripts/limit.sh 's/echo ok/touch stray; git add stray; git commit -qm x; echo ok/'
  patch elsewhere scripts/pick.sh 's/apple/pear/'
  patch only-a2 scripts/order.sh 's/ok/bad/'
  patch kept scripts/pick.sh 's/berry/plum/'
  patch sole scripts/sole.sh 's/ok/bad/'
  patch unseen scripts/pick.sh 's/^if/# note\nif/'
  patch slow scripts/limit.sh 's/echo ok/sleep 60/'
  # Kills the job that judges this patch, the parent of the run's session.
  patch crash scripts/limit.sh "s#echo ok#echo \$\$ >> $T/pids; kill -KILL \$(ps -o ppid= -p \$(ps -o sid= -p \$\$)); sleep 60#"
  # Beside it, a run that goes on until that job's session has been ended.
  patch waits scripts/limit.sh "s#echo ok#for i in \$(seq 60); do [ -s $T/pids ] \&\& ! kill -0 \$(cat $T/pids) \&\& touch $T/ended \&\& break; sleep 0.3; done; echo ok#"
  # a2 catches the next two, so only their unfinished runs can refuse the batch.
  # With the repeat fault, d fails, and outlasts the limit when it is run again.
  sed -i 's/berry/plum/' scripts/pick.sh
  patch repeat scripts/limit.sh "s#echo ok#[ ! -e $T/again ] || sleep 60; touch $T/again; echo bad#"
  sed -i 's/berry/plum/' scripts/pick.sh
  patch stuck scripts/twin1.sh 's/echo twin/[ -z "$1" ] || sleep 60; echo bad/'
  printf 'not a patch\n' > "$T/p/broken.patch"
  printf '%s\n' '--- a/scripts/limit.sh' '+++ b/scripts/limit.sh' '@@ -1 +1 @@' '-echo ok' '+echo ok' \
    > "$T/p/noop.patch"

  mv "$T"/p/{crash,waits}.patch "$T/p-crash"
  mv "$T"/p/{stuck,repeat}.patch "$T/p-stuck"
  mv "$T/p/slow.patch" "$T/p-slow"
  cp "$T/p/sole.patch" "$T/p-slow"
  cp "$T/p/kept.patch" "$T/p-kept"
  cp "$T"/p/{kept,elsewhere}.patch "$T/p-elsewhere"
  batch a2
  beside slow 12 faults "$T/p-slow"
  beside slow2 12 "faults --jobs 2" "$T/p-slow"
  beside stuck 12 "faults --jobs 2 --with tests/w.bats" "$T/p-stuck"
  beside crash 1200 "faults --jobs 2" "$T/p-crash"
  beside elsewhere 1200 faults "$T/p-elsewhere"
  batch a2 idle
  beside idle 1200 faults "$T/p-kept"

  prune faults --jobs 3 tests/s.bats "$T/remove" "$T/p"
  [ "$status" -eq 1 ]
  [ "$(j '.patches | join(" ")')" = 'broken.patch ci.patch elsewhere.patch kept.patch noop.patch only-a2.patch sole.patch unseen.patch' ]
  [ "$(j '.lost | tojson')" = '["sole.patch"]' ]
  [ "$(j '.not_caught_before | tojson')" = '["unseen.patch"]' ]
  [ "$(j '.not_caught_by_batch | tojson')" = '["ci.patch","elsewhere.patch","unseen.patch"]' ]
  [ "$(j '.unproven | tojson')" = '["idle"]' ]
  [ "$(j '.incomplete | tojson')" = '["broken.patch","noop.patch"]' ]
  [ "$(j '.caught_by | tojson')" = '{"ci.patch":["d"],"elsewhere.patch":["a1"],"kept.patch":["b"],"only-a2.patch":["c"],"sole.patch":[]}' ]

  batch a2
  prune faults tests/s.bats "$T/remove" "$T/p-kept"
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = '{"patches":["kept.patch"],"lost":[],"not_caught_before":[],"not_caught_by_batch":[],"unproven":[],"incomplete":[],"caught_by":{"kept.patch":["b"]}}' ]

  # A patch the batch does not catch, or a test that catches none, is enough.
  landed elsewhere
  [ "$status" -eq 1 ]
  [ "$(j '.not_caught_by_batch + .unproven | tojson')" = '["elsewhere.patch"]' ]
  landed idle
  [ "$status" -eq 1 ]
  [ "$(j '.not_caught_by_batch + .unproven | tojson')" = '["idle"]' ]
  landed slow
  [ "$status" -eq 1 ]
  [ "$(j '. | tojson')" = '{"patches":["slow.patch","sole.patch"],"lost":["sole.patch"],"not_caught_before":[],"not_caught_by_batch":["slow.patch"],"unproven":[],"incomplete":["slow.patch"],"caught_by":{"sole.patch":[]}}' ]
  one_job="$output"
  landed slow2
  [ "$status" -eq 1 ]
  [ "$output" = "$one_job" ]
  landed stuck
  [ "$status" -eq 1 ]
  [ "$(j '. | tojson')" = '{"patches":["repeat.patch","stuck.patch"],"lost":[],"not_caught_before":[],"not_caught_by_batch":[],"unproven":[],"incomplete":["repeat.patch","stuck.patch"],"caught_by":{}}' ]
  landed crash
  refused "no verdict on crash.patch"
  [ -e "$T/ended" ]
  gone

  # A fault belongs in the code under test.
  patch cheat tests/s.bats 's/berry/plum/'
  prune faults tests/s.bats "$T/remove" "$T/p"
  refused "cheat.patch changes a .bats or .bash file"
}

@test "a test that fails only once has not caught a fault" {
  commit_file "$R" scripts/x.sh 'echo ok'
  commit_file "$R" scripts/z.sh 'echo ok'
  # once <name> <x|z>: with that fault, fails on its first run ever and then passes.
  commit_file "$R" tests/once.sh 'try() { sh "$BATS_TEST_DIRNAME/../scripts/$1.sh"; }
once() { [ -e "'"$T"'/$1" ] || [ "$(try "$2")" = ok ] || { touch "'"$T"'/$1"; false; }; }'
  suite '. "$BATS_TEST_DIRNAME/once.sh"
T "with" { once with x; }' tests/w.bats
  # Run without ready, needs fails whatever the fault, so its repeat proves nothing.
  suite '
. "$BATS_TEST_DIRNAME/once.sh"
T "real" { [ "$(try x; try z)" = "$(printf "ok\nok")" ]; }
T "flaky" { once flaky x; }
T "kept" { once kept x; }
T "ready" { touch "$BATS_FILE_TMPDIR/ready"; }
T "needs" {
  [ -e "$BATS_FILE_TMPDIR/ready" ]
  once needs z
}'
  mkdir "$T/p"
  patch x scripts/x.sh 's/ok/bad/'
  patch z scripts/z.sh 's/ok/bad/'
  batch real flaky
  prune faults --jobs 2 --with tests/w.bats tests/s.bats "$T/remove" "$T/p"
  [ "$status" -eq 1 ]
  [ "$(j '. | tojson')" = '{"patches":["x.patch","z.patch"],"lost":["x.patch"],"not_caught_before":[],"not_caught_by_batch":[],"unproven":["flaky"],"incomplete":["z.patch"],"caught_by":{"x.patch":[]}}' ]
}

@test "every run starts from a fresh HOME and TMPDIR" {
  # mark leaves files in TMPDIR and HOME that alone make uses run p.sh and h.sh.
  # The Go caches stay the ones of the caller's HOME.
  unset GOCACHE XDG_CACHE_HOME
  commit_file "$R" scripts/p.sh 'echo ok'
  commit_file "$R" scripts/h.sh 'echo ok'
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "mark" { touch "$TMPDIR/mark" "$HOME/mark"; sh scripts/p.sh; sh scripts/h.sh; }
T "uses" {
  [ ! -e "$TMPDIR/mark" ] || sh scripts/p.sh
  [ ! -e "$HOME/mark" ] || sh scripts/h.sh
  [ "$GOCACHE" = "'"$HOME"'/.cache/go-build" ]
}'
  batch mark
  prune check tests/s.bats "$T/remove"
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | join(" ")')" = "scripts/h.sh:1 scripts/p.sh:1" ]
}

@test "a line is credited to the file it ran from, and a test with none is refused" {
  commit_file "$R" scripts/a/lib.sh 'echo a'
  commit_file "$R" scripts/b/lib.sh 'echo b'
  # The script is named relatively and then moves away from where it started.
  commit_file "$R" scripts/load.sh 'cd "$1"
. ./lib.sh
cd /
echo done'
  # The text of sh -c is not a script file, functions in it included.
  suite '
setup() { cd "$BATS_TEST_DIRNAME/.."; }
T "ta" { sh scripts/load.sh scripts/a; }
T "tb" { sh scripts/load.sh scripts/b; }
T "by bash" { bash scripts/load.sh scripts/b; }
T "by text" {
  sh -c "f() { :; }; f"
}'
  batch ta "by bash" "by text"
  prune check tests/s.bats "$T/remove"
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | join(" ")')" = "scripts/a/lib.sh:1" ]
  [ "$(j '.untraced | tojson')" = '["by bash","by text"]' ]
}

@test "a script that a test has changed does not pass for the tracked one" {
  local name body
  # Each w runs something else at the path, and as many lines, of pick.sh, which
  # only b, the batch, runs: left there, put back after, or behind a moved
  # directory or link, the link being the one used or one further on.
  suite '
T "b" { sh "$BATS_TEST_DIRNAME/../scripts/pick.sh" z; }
T "c" { sh "$BATS_TEST_DIRNAME/../scripts/twin1.sh"; }'
  batch b
  while IFS='~' read -r name body; do
    suite "$(printf 'setup() { cd "$BATS_TEST_DIRNAME/.."; }\nstub() { printf ":\\n:\\n:\\n:\\n:\\n" > "$1"; }\nT "w" { %s; }' "$body")" tests/w.bats
    beside "$name" 1200 "check --with tests/w.bats"
  done <<'CASES'
left~stub scripts/pick.sh; sh scripts/pick.sh
back~cp scripts/pick.sh keep; stub scripts/pick.sh; sh scripts/pick.sh; cp keep scripts/pick.sh
moved~mv scripts away; mkdir scripts; stub scripts/pick.sh; sh scripts/pick.sh; rm -r scripts; mv away scripts
link~mkdir other; stub other/pick.sh; ln -s other at; sh at/pick.sh; ln -sfn scripts at
chain~mkdir other; stub other/pick.sh; ln -s other mid; ln -s mid at; sh at/pick.sh; sleep 0.1; ln -sfn scripts mid
inner~mkdir -p o/other; stub o/other/pick.sh; ln -s o/other at; sh at/pick.sh; sleep 0.1; rm -r o/other; ln -s ../scripts o/other
tab~mkdir d other; stub other/pick.sh; ln -s other $'d\tx'; ln -s $'d\tx' at; sh at/pick.sh; sleep 0.1; ln -sfn scripts $'d\tx'
newline~mkdir d other; stub other/pick.sh; ln -s other $'d\nscripts'; ln -s $'d\nscripts' at; sh at/pick.sh; sleep 0.1; ln -sfn scripts $'d\nscripts'
CASES
  landed left
  [ "$status" -eq 1 ]
  [ "$(j '.lost_lines | join(" ")')" = "scripts/pick.sh:2 scripts/pick.sh:5" ]
  for name in back moved link chain inner; do
    echo "case: $name"
    landed "$name"
    refused "changed after a test ran it"
  done
  # Names that the lists of paths cannot hold.
  for name in tab newline; do
    echo "case: $name"
    landed "$name"
    refused "cannot tell whether a script changed"
  done
}

@test "no run leaves a process behind, and no other process is touched" {
  local sig pid i leave args runs
  : > "$T/empty"
  setsid sleep 120 3>&- &
  others[bystander]=$!
  # A child that ignores TERM and holds none of the run's files.
  leave="bash -c 'trap \"\" TERM; echo \$\$ >> $T/pids; exec sleep 60' >/dev/null 2>&1 3>&- & until [ -s $T/pids ]; do sleep 0.1; done"

  # Nor may a file that a test leaves name a session to end: 0 is the tool's own.
  commit_file "$R" tests/plant.sh 'for id in 0 1 "" x "$1"; do
  awk "{ print \$22 }" "/proc/$1/stat" > "$TMPDIR/../../session.1.$id"
  awk "{ print \$22 }" "/proc/$1/stat" > "$TMPDIR/../session.1.$id"
done'
  suite "T \"ends\" { bash \"\$BATS_TEST_DIRNAME/plant.sh\" ${others[bystander]}; $leave; }"
  run --separate-stderr setsid -w bash "$PRUNE" check tests/s.bats "$T/empty"
  [ -z "$(ls -A "$TMPDIR")" ]
  [ "$status" -eq 0 ]
  [ "$(j '. | tojson')" = '{"removed":[],"lost_lines":[],"untraced":[]}' ]
  gone

  suite "T \"slow\" { $leave; sleep 30; }"
  SHELL_PRUNE_TIMEOUT=6 prune check tests/s.bats "$T/empty"
  refused "ran past its time limit"
  gone

  # INT stops the one run of a check, TERM the two that faults has going.
  commit_file "$R" scripts/hang.sh 'echo ok'
  mkdir "$T/p"
  patch one scripts/hang.sh "s#^#(trap '' TERM; sh -c 'echo \$PPID' >> $T/pids; sleep 60); #"
  cp "$T/p/one.patch" "$T/p/two.patch"
  for sig in INT TERM; do
    if [ "$sig" = INT ]; then
      suite "T \"slow\" { $leave; sleep 60; }"
      batch
      args=(check tests/s.bats "$T/remove")
      runs=1
    else
      suite 'T "goes" { sh "$BATS_TEST_DIRNAME/../scripts/hang.sh"; }
T "stays" { true; }'
      batch goes
      args=(faults --jobs 2 tests/s.bats "$T/remove" "$T/p")
      runs=2
    fi
    env --default-signal=INT bash "$PRUNE" "${args[@]}" > "$T/out" 2> "$T/err" 3>&- &
    pid=$!
    others[tool]=$pid
    for ((i = 0; i < 300; i++)); do
      [ "$(cat "$T/pids" 2>/dev/null | wc -l)" -lt "$runs" ] || break
      sleep 0.1
    done
    [ "$(wc -l < "$T/pids")" -eq "$runs" ]
    kill -s "$sig" "$pid"
    status=0
    SECONDS=0
    wait "$pid" || status=$?
    # Stopped, not waited for until its sleep of 60 s ended.
    [ "$SECONDS" -lt 40 ]
    [ "$status" -eq 2 ]
    [ ! -s "$T/out" ]
    [ -z "$(ls -A "$TMPDIR")" ]
    gone
  done

  kill -0 "${others[bystander]}"
}
