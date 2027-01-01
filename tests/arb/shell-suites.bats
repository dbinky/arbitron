#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# The snapshot $S holds three suites. a.bats runs x.sh, which runs y.sh; b.bats
# loads lib.bash by its stem, as bats does, and lib.bash runs w.sh; c_test.sh
# holds names that only contain x.sh's. No suite reaches z.sh.
setup() {
  arb_setup
  S="$T/snap"
  put tests/arb/a.bats 'run sh scripts/x.sh'
  put tests/arb/b.bats 'load ../ops/lib'
  put samples/s/c_test.sh 'echo my_x.sh x.shell'
  put tests/arb/helpers.bash ':'
  put tests/ops/lib.bash 'sh scripts/w.sh'
  put scripts/x.sh '. "$HERE/y.sh"'
  put scripts/y.sh ':'
  put scripts/w.sh ':'
  put scripts/z.sh ':'
  printf '%s\n' tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh > "$T/suites"
}

# put <path> <text>: a file of the snapshot.
put() { mkdir -p "$S/$(dirname "$1")"; printf '%s\n' "$2" > "$S/$1"; }

# pick <changed path>...: the selector's answer for those changes.
pick() {
  printf '%s\n' "$@" > "$T/changed"
  run --separate-stderr sh "$LIB/shell-suites.sh" "$S" "$T/suites" "$T/changed"
  echo "$*: $status $output $stderr"
}

# some <suite>...: exactly those suites were selected.
some() {
  [ "$status" -eq 0 ]
  [ "$(j .mode)" = some ]
  [ "$(j '.suites | join(" ")')" = "$*" ]
}

# all <why>: every suite was selected, for that reason.
all() {
  [ "$status" -eq 0 ]
  [ "$(j .mode)" = all ]
  [[ "$(j .reason)" == *"$1"* ]]
  [ "$(j '.suites | join(" ")')" = "$(paste -sd' ' "$T/suites")" ]
}

@test "a changed suite selects itself" {
  pick tests/arb/a.bats
  some tests/arb/a.bats
}

@test "a script selects the suites that name it" {
  pick scripts/x.sh
  some tests/arb/a.bats
  # A change outside the three directories says nothing about a suite.
  pick docs/x.md scripts/x.sh adapter/z.go
  some tests/arb/a.bats
  # Several changes select the suites of each.
  pick scripts/w.sh scripts/x.sh samples/s/c_test.sh
  some tests/arb/a.bats tests/arb/b.bats samples/s/c_test.sh
  pick scripts/w.sh scripts/x.sh
  some tests/arb/a.bats tests/arb/b.bats
}

@test "a script reached through another script is followed" {
  pick scripts/y.sh
  some tests/arb/a.bats
  # Through a file that bats loads without its extension, too.
  pick scripts/w.sh
  some tests/arb/b.bats
  # And through a name made of a prefix and a variable, beside one that says it.
  put scripts/run-it-go.sh ':'
  put tests/arb/b.bats 'sh run-it-go.sh'
  put samples/s/c_test.sh 'rm "run-it-$1"; echo sh'
  local call
  while IFS= read -r call; do
    put scripts/x.sh "$call"
    pick scripts/run-it-go.sh
    some tests/arb/a.bats tests/arb/b.bats
  done <<'ROWS'
sh "$HERE/run-it-$1.sh"
sh run-it-${1}.sh
sh run-it-"$1".sh
sh 'run-it-'"${1}"'.sh'
ROWS
}

@test "documents, Go files and comments are not followed" {
  # Each names x.sh, and a suite reads each.
  put scripts/guide.md 'run x.sh'
  put samples/s/s.go '// x.sh'
  put scripts/said.sh '  # see x.sh'
  put tests/arb/b.bats 'cat guide.md s.go; sh said.sh'
  pick scripts/x.sh
  some tests/arb/a.bats
  # They are changes like any other all the same.
  for f in scripts/guide.md samples/s/s.go scripts/said.sh; do
    pick "$f"
    some tests/arb/b.bats
  done
}

@test "a change under scripts/ adds the suites that read scripts by glob" {
  put tests/arb/traps.bats ':'
  put tests/arb/install-lib.bats ':'
  printf '%s\n' tests/arb/install-lib.bats tests/arb/traps.bats >> "$T/suites"
  pick scripts/x.sh
  some tests/arb/a.bats tests/arb/install-lib.bats tests/arb/traps.bats
  pick tests/arb/a.bats
  some tests/arb/a.bats
  # They do not stand in for a suite of the script's own.
  pick scripts/z.sh
  all "scripts/z.sh reaches no suite"
}

@test "a file that only other gates test adds nothing" {
  local f
  for f in tests/deploy/d.bats tests/install/d.bats tests/release/d.bats tests/ops/d.bats tests/canary/d.bats samples/s/s_test.go; do
    put "$f" ':'
    pick "$f" scripts/x.sh
    some tests/arb/a.bats
    pick "$f"
    all "no change reaches a suite"
  done
  # Other files of tests/ may be used by a directory's name.
  put tests/ci/f.json ':'
  pick tests/ci/f.json scripts/x.sh
  all "tests/ci/f.json reaches no suite"
}

@test "a script no suite names selects all" {
  pick scripts/z.sh
  all "scripts/z.sh reaches no suite"
}

@test "a deleted script selects all" {
  rm "$S/scripts/x.sh"
  pick scripts/x.sh
  all "scripts/x.sh is gone"
}

@test "a shared helper selects all" {
  put tests/arb/a.bats 'load helpers'
  pick tests/arb/helpers.bash
  all "tests/arb/helpers.bash is shared"
  # Any other helper is followed like a script.
  put tests/arb/cases.bash ':'
  put tests/arb/b.bats 'load cases'
  pick tests/arb/cases.bash
  some tests/arb/b.bats
  # But for those bats loads for a directory, which no suite names. That one
  # suite does name them changes nothing.
  put tests/arb/a.bats 'cat setup_suite.bash load.bash'
  local f
  for f in tests/arb/setup_suite.bash samples/s/setup_suite.bash samples/s/lib/load.bash; do
    put "$f" ':'
    pick "$f"
    all "$f is shared"
  done
}

@test "one unmapped path among mapped ones selects all" {
  pick scripts/x.sh scripts/z.sh
  all "scripts/z.sh reaches no suite"
}

@test "a tool of the gate itself selects all" {
  local f
  for f in scripts/arb/lib/gates.sh scripts/arb/lib/trust.sh scripts/arb/lib/risk.sh scripts/arb/lib/tamper-gate.sh \
           scripts/arb/lib/gate-container.sh scripts/arb/lib/gate-seccomp.json scripts/arb/lib/gate-reaper.sh \
           scripts/arb/lib/shell-suites.sh samples/_lib/tamper-gate.sh samples/_lib/arb/gates.sh; do
    put "$f" ':'
    # Named by a suite, so nothing else selects all.
    put tests/arb/a.bats "sh $f"
    pick "$f"
    all "$f is a tool of the gate"
  done
}

@test "a tree or change that cannot be followed selects all" {
  pick docs/x.md
  all "no path changed"
  ln -s x.sh "$S/scripts/link.sh"
  pick scripts/x.sh
  all "a symlink"
  rm "$S/scripts/link.sh"
  # jq would answer with another name: that of a suite, here.
  local bad=$'tests/arb/\xff.bats' mangled=$'tests/arb/\xef\xbf\xbd.bats'
  put "$mangled" ':'
  printf '%s\n' "$mangled" >> "$T/suites"
  pick "$mangled"
  some "$mangled"
  pick scripts/x.sh $'docs/\xff.md'
  all "not valid UTF-8"
  put "$bad" ':'
  printf '%s\n' "$bad" >> "$T/suites"
  local c
  for c in "$bad" scripts/x.sh; do
    pick "$c"
    [ "$(j .mode)" = all ]
    [[ "$(j .reason)" == *"not valid UTF-8"* ]]
  done
}

@test "bad input or a search that fails exits 2 and answers nothing" {
  printf 'scripts/x.sh\n' > "$T/changed"
  : > "$T/empty"
  echo tests/arb/gone.bats > "$T/gone"
  local a
  while IFS= read -r a; do
    # shellcheck disable=SC2086 # the arguments of each row
    run --separate-stderr sh "$LIB/shell-suites.sh" $a
    echo "$a: $status $output"
    [ "$status" -eq 2 ]
    [ -z "$output" ]
    [[ "$stderr" == "shell-suites: "* ]]
  done <<ROWS
$S $T/suites
$T/none $T/suites $T/changed
$S $T/none $T/changed
$S $T/suites $T/none
$S $T/empty $T/changed
$S $T/gone $T/changed
ROWS
  # A failed grep is not "no match".
  isolate_path
  stub grep 'case "$1" in -rlwF) exit 2 ;; esac; exec "'"$T"'/bin/grep" "$@"'
  pick scripts/x.sh
  [ "$status" -eq 2 ]
  [ -z "$output" ]
}
