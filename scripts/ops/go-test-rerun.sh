#!/bin/bash
# go-test-rerun.sh [go test flags] <packages>: run `go test -json` and, when
# tests fail, re-run each failing top-level test alone, up to three times. A
# test fails the run only if it fails every time: the rule the ARB gates use
# (decision 0063), here for CI, whose shared self-hosted runners are loaded
# enough that timing-sensitive tests fail at random (decision 0126).
#
# Fails at once, with no re-runs:
#   - a package that fails with no failing test in it (a build error, a panic
#     outside a test, a package timeout);
#   - more than ten distinct failing top-level tests (broad breakage, not
#     flakes);
#   - a `go test` that exits non-zero with no failing test reported;
#   - a failing test whose name is not a plain Go identifier.
# The full run keeps the caller's flags; a re-run keeps them with -count=1 in
# place of any -count, and names the test's own package. The caller may not pass -run. The test output is printed as go test
# prints it; each verdict is printed as `go-test-rerun: flaky: <pkg> <test>`
# or `go-test-rerun: failed every time: <pkg> <test>`.
# Exit 0 pass (flakes included), 1 a real failure, 2 bad arguments.
set -euo pipefail

FLAGS=() RERUN=() PKGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    -run|-run=*) echo "go-test-rerun: -run is not allowed" >&2; exit 2 ;;
    -count=*) FLAGS+=("$1") ;;
    -count) FLAGS+=("$1" "${2:?$1 needs a value}"); shift ;;
    -timeout|-tags|-p|-parallel|-cpu) FLAGS+=("$1" "${2:?$1 needs a value}"); RERUN+=("$1" "$2"); shift ;;
    -*) FLAGS+=("$1"); RERUN+=("$1") ;;
    *) PKGS+=("$1") ;;
  esac
  shift
done
[ "${#PKGS[@]}" -gt 0 ] || { echo "go-test-rerun: no packages" >&2; exit 2; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
say() { echo "go-test-rerun: $*"; }

rc=0
go test -json "${FLAGS[@]}" "${PKGS[@]}" > "$TMP/run.json" || rc=$?
jq -rj 'select(.Action == "output") | .Output // ""' "$TMP/run.json" 2>/dev/null || true
[ "$rc" -eq 0 ] && exit 0

# Failing top-level tests (package <TAB> test), and failing packages.
jq -r 'select(.Action == "fail" and (.Test // "") != "" and ((.Test | contains("/")) | not))
       | "\(.Package)\t\(.Test)"' "$TMP/run.json" | sort -u > "$TMP/tests"
jq -r 'select(.Action == "fail" and (.Test // "") == "") | .Package' "$TMP/run.json" | sort -u > "$TMP/pkgs"

n="$(wc -l < "$TMP/tests")"
if [ "$n" -eq 0 ]; then say "go test exited $rc with no failing test"; exit 1; fi
if [ "$n" -gt 10 ]; then say "$n failing tests: too many to treat as flakes"; exit 1; fi
cut -f1 "$TMP/tests" | sort -u > "$TMP/testpkgs"
bad="$(comm -23 "$TMP/pkgs" "$TMP/testpkgs")"
if [ -n "$bad" ]; then
  while IFS= read -r p; do say "$p failed outside any test"; done <<< "$bad"
  exit 1
fi
if cut -f2 "$TMP/tests" | grep -qv '^Test[A-Za-z0-9_]*$'; then
  say "a failing test name is not a plain Go identifier"; exit 1
fi

real=0
while IFS=$'\t' read -r pkg name; do
  ok=""
  for i in 1 2 3; do
    if go test -json "${RERUN[@]}" -count=1 -run "^${name}\$" "$pkg" < /dev/null > "$TMP/re.json" 2>&1; then
      ok="$i"; break
    fi
  done
  if [ -n "$ok" ]; then say "flaky: $pkg $name (failed in the full run, passed alone on re-run $ok)"
  else say "failed every time: $pkg $name"; jq -rj 'select(.Action == "output") | .Output // ""' "$TMP/re.json" 2>/dev/null || true; real=1
  fi
done < "$TMP/tests"
exit "$real"
