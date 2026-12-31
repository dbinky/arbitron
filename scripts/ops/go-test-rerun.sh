#!/bin/bash
# go-test-rerun.sh [flags] <./packages...>: run `go test -json` and, when tests
# fail, re-run each failing top-level test alone, up to three times. A test
# fails the run only if it fails every time: the rule the ARB gates use (0063),
# here for CI, whose loaded shared runners fail timing-sensitive tests at random
# (decision 0128).
#
# Only a plain test failure is re-run. These fail at once, in the full run or in
# any re-run:
#   - a build error (its compiler output is printed);
#   - a panic, a fatal runtime error, or a data race (test-named or not);
#   - a test that started and never finished (a package timeout, a killed
#     test binary);
#   - a package that fails with no failing test in it;
#   - a `go test` that exits non-zero with no failing test reported;
#   - a test binary killed by a signal or dumping a crash, or any go test exit
#     status other than 0 or 1;
#   - a package with no final result (go test cut off);
#   - a failing test whose name ran more than once in a package (ambiguous);
#   - more than ten failing top-level tests;
#   - a failing test whose name is not a plain ASCII Go identifier.
# A re-run counts as a pass only if it reports the test, and every subtest of
# it that failed in any run, as passed. A run that
# exits 0 but reports a failure is a failure.
#
# Flags are an allowlist: -count=1, -race, -v, -timeout <d> or -timeout=<d>,
# and -except <./package dir>.
# Packages must start with ./. GOFLAGS as go sees it (including `go env -w`)
# may hold only -mod=, -buildvcs=, -trimpath and -tags=. Anything else exits 2
# before go runs. A failure to capture or parse go's events exits 3.
# -except, repeatable, is allowed only when the package list is exactly ./...:
# go test then gets every package `go list ./...` names, in its order, but the
# excepted ones. An excepted directory that list does not name, or nothing left
# to run, exits 2; a `go list ./...` that fails or names nothing exits 3. No
# test runs in either case.
# Output: the readable test output, streamed as go prints it, and one line per
# verdict: `go-test-rerun: flaky: <pkg> <test> ...` or
# `go-test-rerun: failed every time: <pkg> <test>`.
# Exit 0 pass (flakes included), 1 a failure, 2 bad arguments.
set -euo pipefail

say() { echo "go-test-rerun: $*"; }
usage() { say "$1"; exit 2; }
die() { say "$1"; exit 3; }

FLAGS=() RERUN=() PKGS=() EXCEPT=() LIST=()
while [ $# -gt 0 ]; do
  case "$1" in
    -count=1) FLAGS+=("$1") ;;
    -race) FLAGS+=("$1"); RERUN+=("$1"); LIST=("$1") ;;
    -v|-timeout=?*) FLAGS+=("$1"); RERUN+=("$1") ;;
    -timeout) [ $# -ge 2 ] || usage "-timeout needs a value"; FLAGS+=("$1" "$2"); RERUN+=("$1" "$2"); shift ;;
    -except)
      [ $# -ge 2 ] || usage "-except needs a value"
      [[ "$2" == ./* && "$2" != *...* ]] || usage "-except takes a package directory, not $2"
      EXCEPT+=("$2"); shift ;;
    ./*) PKGS+=("$1") ;;
    *) usage "not allowed: $1 (flags: -count=1 -race -v -timeout -except; packages: ./...)" ;;
  esac
  shift
done
[ "${#PKGS[@]}" -gt 0 ] || usage "no packages"
[ "${#EXCEPT[@]}" -eq 0 ] || [ "${PKGS[*]}" = "./..." ] \
  || usage "-except needs the package list to be exactly ./..."
# GOFLAGS as go sees it (the environment, else `go env -w`): every token must
# be a flag that cannot change which tests run, or whether they run.
goflags="$(go env GOFLAGS)" || usage "cannot read GOFLAGS from go env"
case "$goflags" in *$'\n'*|*$'\r'*) usage "GOFLAGS holds a line break" ;; esac
read -ra toks <<< "$goflags"
for tok in "${toks[@]}"; do
  case "$tok" in
    -mod=*|-buildvcs=*|-trimpath|-tags=*) ;;
    *) usage "GOFLAGS has $tok (allowed: -mod= -buildvcs= -trimpath -tags=)" ;;
  esac
done

# Replace ./... with the packages go list names, less the excepted ones. Any
# doubt stops here: falling back to ./... would run what was to be left out.
# -race selects files too; go list reads any -tags from GOFLAGS itself.
if [ "${#EXCEPT[@]}" -gt 0 ]; then
  all="$(go list "${LIST[@]}" ./...)" || die "go list ./... failed"
  [ -n "$all" ] || die "go list ./... named no packages"
  declare -A drop=()
  for e in "${EXCEPT[@]}"; do
    p="$(go list "${LIST[@]}" "$e")" && grep -Fxq -- "$p" <<< "$all" \
      || usage "-except $e: not a package that go list ./... names"
    drop["$p"]=1
  done
  PKGS=()
  while IFS= read -r p; do
    [ -n "${drop[$p]:-}" ] || PKGS+=("$p")
  done <<< "$all"
  [ "${#PKGS[@]}" -gt 0 ] || usage "no packages left after -except"
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# gotest <json-file> <args...>: run go test -json, keep the events in the file
# and stream the readable output. Returns go test's exit status.
gotest() {
  local out="$1" rc; shift
  set +e
  go test -json "$@" < /dev/null | tee "$out" | jq --unbuffered -Rrj '
    (fromjson? // {Action: "output", Output: (. + "\n")})
    | select(.Action == "output" or .Action == "build-output") | .Output // ""'
  local st=("${PIPESTATUS[@]}")
  set -e
  [ "${st[1]}" -eq 0 ] && [ "${st[2]}" -eq 0 ] || die "capturing go test's events failed"
  rc="${st[0]}"
  return "$rc"
}

# events <json-file>: the parsed events.
events() { jq -Rc 'fromjson? | objects' "$1"; }

# fatal <json-file>: print why the run cannot be retried, if it cannot.
fatal() {
  events "$1" | jq -rs '
    def key: "\(.Package) \(.Test)";
    (map(select(.Action == "build-fail" or (.Action == "fail" and (.FailedBuild // "") != "")))
      | map(.Package // .ImportPath) | unique | .[] | "\(.) failed to build"),
    (map(select(.Action == "output" and ((.Output // "")
          | test("^(panic: |fatal error: |signal: |WARNING: DATA RACE|.*race detected during execution of test)"))))
      | map(.Package) | unique | .[] | "\(.) panicked or raced"),
    (map(select(.Action == "output" and (.Test // "") == "" and ((.Output // "")
          | test("SIG[A-Z0-9]+: |signal: "))))
      | map(.Package) | unique | .[] | "\(.) crashed"),
    (group_by(.Package)
      | map(select(any(.[]; (.Test // "") == "" and (.Action | IN("pass", "fail", "skip"))) | not))
      | map(.[0].Package // .[0].ImportPath) | unique | .[] | "\(.) never finished"),
    (. as $all
      | map(select(.Action == "run" and (.Test // "") != "" and (.Test | contains("/") | not))) | group_by(key)
      | map(select(length > 1)) | map(.[0])
      | map(. as $r | select(any($all[]; .Action == "fail" and .Package == $r.Package and .Test == $r.Test)))
      | .[] | "\(.Package) \(.Test) ran more than once (ambiguous)"),
    (map(select((.Test // "") != "")) | group_by(key)
      | map(select(any(.[]; .Action == "run") and (any(.[]; .Action | IN("pass", "fail", "skip")) | not)))
      | map(.[0].Package) | unique | .[] | "\(.) has a test that never finished"),
    (. as $all
      | map(select(.Action == "fail" and (.Test // "") == "" and (.FailedBuild // "") == "") | .Package) | unique
      | map(. as $p | select(any($all[]; .Package == $p and .Action == "fail" and (.Test // "") != "") | not))
      | .[] | "\(.) failed outside any test")'
}

# failing <json-file>: failing top-level tests, "package<TAB>test".
failing() {
  events "$1" | jq -r 'select(.Action == "fail" and (.Test // "") != "" and (.Test | contains("/") | not))
    | "\(.Package)\t\(.Test)"' | sort -u
}

# passed <json-file> <pkg> <test> <earlier-json-files...>: the re-run passed
# the test and every subtest of it that failed in the full run or any re-run.
# (Duplicate names are fatal above, so a pass event names this one test.)
passed() {
  local re="$1" pkg="$2" name="$3" want r=0; shift 3
  want="$(cat "$@" "$re" | jq -Rc 'fromjson? | objects' | jq -sc --arg p "$pkg" --arg t "$name" \
    '[.[] | select(.Action == "fail" and .Package == $p and (.Test // "" | startswith($t + "/"))) | .Test] | unique')" \
    || die "jq failed collecting the failed subtests of $name"
  events "$re" > "$TMP/ev" || die "jq failed reading $re"
  jq -se --arg p "$pkg" --arg t "$name" --argjson want "$want" '
    . as $all
    | ([$t] + $want | all(. as $x | any($all[]; .Action == "pass" and .Package == $p and .Test == $x)))
  ' "$TMP/ev" > /dev/null || r=$?
  case "$r" in 0) return 0 ;; 1) return 1 ;; *) die "jq failed judging $re" ;; esac
}

# failed_any <json-file>: the run reported a failure event. Dies if jq fails.
failed_any() {
  local r=0
  events "$1" > "$TMP/ev" || die "reading $1 failed"
  jq -se 'any(.[]; .Action == "fail")' "$TMP/ev" > /dev/null || r=$?
  case "$r" in 0) return 0 ;; 1) return 1 ;; *) die "jq failed on $1" ;; esac
}

rc=0
gotest "$TMP/run.json" "${FLAGS[@]}" "${PKGS[@]}" || rc=$?
[ "$rc" -le 1 ] || { say "go test exited $rc: not re-run"; exit 1; }
if [ "$rc" -eq 0 ]; then
  failed_any "$TMP/run.json" || exit 0
  say "go test exited 0 but reported a failure"
fi

why="$(fatal "$TMP/run.json")"
if [ -n "$why" ]; then
  while IFS= read -r l; do say "$l: not re-run"; done <<< "$why"
  exit 1
fi
failing "$TMP/run.json" > "$TMP/tests"
n="$(wc -l < "$TMP/tests")"
[ "$n" -gt 0 ] || { say "go test exited $rc with no failing test"; exit 1; }
[ "$n" -le 10 ] || { say "$n failing tests: too many to treat as flakes"; exit 1; }
if cut -f2 "$TMP/tests" | grep -qv '^[A-Za-z_][A-Za-z0-9_]*$'; then
  say "a failing test name is not a plain ASCII Go identifier: not re-run"; exit 1
fi

real=0
while IFS=$'\t' read -r pkg name; do
  ok=""
  for i in 1 2 3; do
    say "re-run $i of $pkg $name"
    rerc=0
    gotest "$TMP/re$i.json" "${RERUN[@]}" -count=1 -run "^${name}\$" "$pkg" > "$TMP/re$i.out" || rerc=$?
    why="$(fatal "$TMP/re$i.json")"
    if [ -z "$why" ] && [ "$rerc" -gt 1 ]; then
      why="go test exited $rerc"
    elif [ -z "$why" ] && [ "$rerc" -ne 0 ] && ! failed_any "$TMP/re$i.json"; then
      why="go test exited $rerc with no failing test"
    fi
    if [ -n "$why" ]; then
      cat "$TMP/re$i.out"
      while IFS= read -r l; do say "$l (re-run $i of $name)"; done <<< "$why"
      exit 1
    fi
    if passed "$TMP/re$i.json" "$pkg" "$name" "$TMP"/run.json "$TMP"/re[0-9]*.json; then ok="$i"; break; fi
    say "re-run $i of $pkg $name failed:"
    cat "$TMP/re$i.out"
  done
  if [ -n "$ok" ]; then say "flaky: $pkg $name (failed in the full run, passed alone on re-run $ok)"
  else say "failed every time: $pkg $name"; real=1
  fi
done < "$TMP/tests"
exit "$real"
