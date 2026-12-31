# Shared helpers for the @lib/arb bats suites.
#
# LIB is scripts/arb/lib. run_lib <script> <stdin-json> [args...] runs a lib
# script the way a script node does (/bin/sh, stdin JSON on stdin) with stderr
# kept apart from stdout. j <filter> reads $output with jq.

arb_setup() {
  LIB="$(cd "$BATS_TEST_DIRNAME/../../scripts/arb/lib" && pwd)"
  T="$BATS_TEST_TMPDIR"
  export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@t GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@t
  export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
  : > "$T/stub.log"
}

run_lib() {
  run --separate-stderr bash -c 'printf "%s" "$1" | sh "$2" "${@:3}"' _ "$2" "$LIB/$1" "${@:3}"
}

j() { printf '%s' "$output" | jq -r "$1"; }

# isolate_path: PATH becomes $T/stubs then $T/bin, where $T/bin links only the
# ordinary tools the scripts need. Tools under test (go, npx, npm, gofmt, gh,
# curl, shellcheck, bats, docker) are absent unless a test stubs or links them.
isolate_path() {
  mkdir -p "$T/stubs" "$T/bin"
  local c p
  for c in sh bash dash env cat sed awk gawk mawk grep tr date mkdir rm rmdir mktemp dirname basename \
           sort uniq wc head tail cut git jq find diff cp mv ls touch chmod comm tee xargs \
           sleep printf test expr od flock readlink realpath stat cmp ln true false id kill ps \
           uname nproc seq sha256sum shasum perl setsid mkfifo timeout; do
    p="$(command -v "$c" 2>/dev/null)" || continue
    case "$p" in /*) ln -sf "$p" "$T/bin/$c" ;; esac
  done
  export PATH="$T/stubs:$T/bin"
}

# link_tool <name>: expose a real host tool inside the isolated PATH.
link_tool() { ln -sf "$(command -v "$1")" "$T/bin/$1"; }

# stub <name> <body>: an executable /bin/sh stub on PATH. Every call first
# appends "<name> <args...>" (one line) to $T/stub.log, then runs <body>.
stub() {
  mkdir -p "$T/stubs"
  {
    printf '#!/bin/sh\n'
    printf 'printf "%%s\\n" "%s $*" >> "%s/stub.log"\n' "$1" "$T"
    printf '%s\n' "$2"
  } > "$T/stubs/$1"
  chmod +x "$T/stubs/$1"
}

# calls <name>: the logged argv lines of one stub, without the name.
calls() { sed -n "s/^$1 //p" "$T/stub.log"; }

# mkrepo <dir>: a git repo on main with one commit (a go.mod).
mkrepo() {
  git init -q -b main "$1"
  printf 'module example.com/m\n\ngo 1.25\n' > "$1/go.mod"
  git -C "$1" add -A
  git -C "$1" commit -q -m init
}

# commit_file <repo> <path> <content>: write one file and commit it.
commit_file() {
  mkdir -p "$(dirname "$1/$2")"
  printf '%s\n' "$3" > "$1/$2"
  git -C "$1" add -A
  git -C "$1" commit -q -m "edit $2"
}

# sha256_of <file>: its SHA-256 (hex).
sha256_of() { if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

# approve_plan <plan.md> <base> <record-json> [run]: writes the record of
# <run> (default run-0001) under $ARB_TRUSTED_ROOT as slice-check.sh does for a pass (the copy and the
# verdict, with <record-json> merged in); prints the plan's SHA-256.
approve_plan() {
  local h r="${4:-run-0001}"
  local d="$ARB_TRUSTED_ROOT/evidence/$r/plan"
  h="$(sha256_of "$1")"
  mkdir -p "$d"
  cp "$1" "$d/$h.md"
  printf '%s' "$3" | jq --arg h "$h" --arg b "$2" --arg r "$r" \
    '{verdict: "pass"} + . + {plan_sha256: $h, run_id: $r, base_sha: $b}' > "$d/$h.json"
  printf '%s' "$h"
}

# container_engine: the default container runner over a stub docker, for gate
# reuse (only that runner may publish or return a reusable pass). docker
# answers `image inspect` with the id in $T/image.id and runs a command in its
# -w directory on the host, so every `docker run` in $T/stub.log is gate work
# that really happened. While $T/probe exists, the first `docker run` writes
# $T/probed and ends the gate instead: a cheap "this was not a reuse".
container_engine() {
  unset ARB_GATE_RUNNER
  export ARB_GATE_IMAGE=arb-gate:test
  [ -e "$T/bin/python3" ] || ln -s "$(PATH="${ORIG_PATH:-/usr/bin:/bin}" command -v python3)" "$T/bin/python3"
  printf 'sha256:%064d\n' 1 > "$T/image.id"
  stub docker 'case "$1" in
  image) cat "'"$T"'/image.id" ;;
  run) if [ -e "'"$T"'/probe" ]; then
         : > "'"$T"'/probed"; kill -TERM "$(ps -o ppid= -p "$PPID" | tr -d " ")"; sleep 5; exit 1
       fi
       shift; w=""
       while [ $# -gt 0 ]; do
         case "$1" in --cidfile) printf c0ffee > "$2"; shift ;; -w) w="$2"; shift ;; sha256:*|arb-gate:test) shift; break ;; esac; shift
       done
       [ ! -x "'"$T"'/runhook" ] || "'"$T"'/runhook" "$@"
       cd "$w" && exec "$@" ;;
esac'
}
container_runs() { calls docker | grep -c '^run ' || true; }

# gate_repo <work>: commits a small Go package with a root test on the work
# tree's branch, stubs go and gofmt to pass on it, and installs the shared
# tamper gate, so gate_run can earn a real pass there.
gate_repo() {
  mkdir -p "$1/pkg" "$ARB_TRUSTED_ROOT/bin"
  cp "$BATS_TEST_DIRNAME/../../samples/_lib/tamper-gate.sh" "$ARB_TRUSTED_ROOT/bin/tamper-gate.sh"
  printf 'package pkg\n\nfunc A() {}\n' > "$1/pkg/a.go"
  printf 'package pkg\n\nimport "testing"\n\nfunc TestRoot(t *testing.T) {\n\tA()\n}\n' > "$1/pkg/a_test.go"
  git -C "$1" add -A; git -C "$1" commit -q -m "add pkg"
  printf '# a plan\n' > "$T/gate-plan.md"
  stub gofmt 'exit 0'
  stub go 'p=example.com/m/pkg
case "$1" in
  list) echo "$p" ;;
  test) printf "{\"Action\":\"pass\",\"Package\":\"%s\",\"Test\":\"TestRoot\"}\n{\"Action\":\"pass\",\"Package\":\"%s\"}\n" "$p" "$p" ;;
esac'
}
# gate_run <init-json> <scope-json> [args...]: gates.sh for that run, which
# approves $T/gate-plan.md with the scope; prints its stdout.
gate_run() {
  local ph
  ph="$(approve_plan "$T/gate-plan.md" "$(jq -r .base_sha <<< "$1")" "$(jq -nc --argjson s "$2" \
    '{scope_paths: $s, root_tests: [{dir: "pkg", name: "TestRoot"}], entry_point: "A"}')" "$(jq -r .run_id <<< "$1")")"
  jq -nc --argjson i "$1" --arg p "$ph" '{init: $i, slice: {plan_sha256: $p}}' |
    sh "$LIB/gates.sh" --init-key init --slice-key slice "${@:3}" 2>> "$T/gate-run.err"
}
