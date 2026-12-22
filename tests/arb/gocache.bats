#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# Go's compile cache across gate snapshots, with the REAL go toolchain
# (skipped where there is none). gates.sh fills a seed with compile-only
# steps (go test -c -o /dev/null: nothing is run), gives every other go
# command a copy of it, and runs every go test with -count=1;
# gate-container.sh mounts a go command's snapshot at one fixed path
# (/arb/src). This shows what that buys and what it never does: a seed's
# compiled packages are reused at the same path (not at another), a test
# still runs every time, and the seed step runs no test or init code.
setup() {
  arb_setup
  command -v go >/dev/null 2>&1 || skip "no go toolchain"
  export GOCACHE="$T/gocache" GOFLAGS=-mod=mod GOPROXY=off GOTOOLCHAIN=local GOWORK=off GO111MODULE=on
  SRC="$T/src"
  mkdir -p "$SRC/p" "$SRC/q"
  printf 'module example.com/c\n\ngo 1.21\n' > "$SRC/go.mod"
  printf 'package p\n\nfunc P() int { return 1 }\n' > "$SRC/p/p.go"
  printf 'package p\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc init() { os.WriteFile(os.Getenv("MARK")+".init", nil, 0o644) }\n\nfunc TestP(t *testing.T) { os.WriteFile(os.Getenv("MARK")+".test", nil, 0o644); if P() != 1 { t.Fatal() } }\n' > "$SRC/p/p_test.go"
  printf 'package q\n\nfunc Q() int { return 2 }\n' > "$SRC/q/q.go"
  printf 'package q\n\nimport "testing"\n\nfunc TestQ(t *testing.T) { if Q() != 2 { t.Fatal() } }\n' > "$SRC/q/q_test.go"
  export MARK="$T/mark"
}

# snapshot <dir>: a fresh copy of $SRC at <dir> (new files, new mtimes).
snapshot() { rm -rf "$1"; mkdir -p "$1"; cp -R "$SRC/." "$1/"; }
# seed <dir>: gates.sh's compile-only seed step.
seed() { (cd "$1" && go build ./... && go test -c -o /dev/null ./...) 2>&1; }
# compiles <dir>: how many packages a go test -count=1 run compiled.
compiles() { (cd "$1" && go test -count=1 -x ./... 2>&1) | grep '/compile ' | grep -vc '_testmain.go' || true; }

@test "the seed step compiles every test binary and runs no test and no init code" {
  snapshot "$T/arb/src"
  run seed "$T/arb/src"
  [ "$status" -eq 0 ]
  [ ! -e "$MARK.init" ]
  [ ! -e "$MARK.test" ]
  [ -n "$(ls -A "$GOCACHE")" ]
}

@test "a copy of the seed is reused for compiling at the same path, never at another; tests still run" {
  snapshot "$T/arb/src"
  seed "$T/arb/src"
  cp -R "$T/gocache" "$T/run1"
  snapshot "$T/arb/src"
  [ "$(GOCACHE="$T/run1" compiles "$T/arb/src")" = 0 ]
  [ -e "$MARK.test" ]
  rm -f "$MARK.test"
  run bash -c 'cd "$1" && GOCACHE="$2" go test -count=1 ./... 2>&1' _ "$T/arb/src" "$T/run1"
  [ "$status" -eq 0 ]
  [[ "$output" != *"(cached)"* ]]
  [ -e "$MARK.test" ]
  cp -R "$T/gocache" "$T/run2"
  snapshot "$T/elsewhere/src"
  [ "$(GOCACHE="$T/run2" compiles "$T/elsewhere/src")" -gt 0 ]
}

@test "a head compiled from a copy of its base's seed recompiles only what it changed" {
  snapshot "$T/arb/src"
  seed "$T/arb/src"
  cp -R "$T/gocache" "$T/run"
  printf 'package q\n\nfunc Q() int { return 1 + 1 }\n\nfunc R() int { return 3 }\n' > "$SRC/q/q.go"
  snapshot "$T/arb/src"
  run bash -c 'cd "$1" && GOCACHE="$2" go test -count=1 -x ./... 2>&1 | grep "/compile " | grep -o -- "-p [^ ]*"' _ "$T/arb/src" "$T/run"
  [[ "$output" == *"example.com/c/q"* ]]
  [[ "$output" != *"-p example.com/c/p "* ]]
  [[ "$output" != *"-p example.com/c/p"$'\n'* ]]
}
