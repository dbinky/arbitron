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
           uname nproc seq sha256sum shasum perl; do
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

# approve_plan <plan.md> <base> <record-json>: writes the record of run-0001
# under $ARB_TRUSTED_ROOT as slice-check.sh does for a pass (the copy and the
# verdict, with <record-json> merged in); prints the plan's SHA-256.
approve_plan() {
  local h d="$ARB_TRUSTED_ROOT/evidence/run-0001/plan"
  h="$(sha256_of "$1")"
  mkdir -p "$d"
  cp "$1" "$d/$h.md"
  printf '%s' "$3" | jq --arg h "$h" --arg b "$2" \
    '{verdict: "pass"} + . + {plan_sha256: $h, run_id: "run-0001", base_sha: $b}' > "$d/$h.json"
  printf '%s' "$h"
}

# fill_launch <state.json>: complete each slice's launch record the way W1
# writes it (prev_attempt, prev_hw, inputs naming its slug and token), only
# for keys a fixture leaves out, so a test that sets one keeps it.
fill_launch() {
  [ -f "$1" ] && [ ! -L "$1" ] || return 0
  # Only a single, well-formed object whose launch records lack a key:
  # anything else (malformed on purpose, or already complete) is untouched.
  [ "$(jq -s 'length' "$1" 2>/dev/null)" = 1 ] || return 0
  jq -e 'type == "object" and ((.slices // {}) | type) == "object"
         and any((.slices // {})[]; type == "object" and (.launch | type) == "object"
                 and ((.launch | has("prev_attempt") and has("prev_hw") and has("inputs")) | not))' "$1" >/dev/null 2>&1 || return 0
  jq '(.slices // {}) |= map_values(if (.launch | type) == "object" then
        .launch |= ((if has("prev_attempt") then . else .prev_attempt = 0 end)
                    | (if has("prev_hw") then . else .prev_hw = 0 end)
                    | (if has("inputs") then . else .inputs = {slug: .slug, arb_launch: .token} end))
      else . end)' "$1" > "$1.fill" && mv "$1.fill" "$1"
}
