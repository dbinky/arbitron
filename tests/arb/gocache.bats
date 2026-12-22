#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# Go's test cache across gate snapshots, with the REAL go toolchain (skipped
# where there is none). gates.sh runs each suite in a fresh snapshot of the
# commit and gives every run of one commit the same GOCACHE, seeded for a head
# from its base's; gate-container.sh mounts a go command's snapshot at one
# fixed path (/arb/src). This shows why both are needed: Go caches a test
# result for an unchanged package only when the package sits at the same
# path, and then across fresh snapshots and across commits that leave it
# alone.
setup() {
  arb_setup
  command -v go >/dev/null 2>&1 || skip "no go toolchain"
  export GOCACHE="$T/gocache" GOFLAGS=-mod=mod GOPROXY=off GOTOOLCHAIN=local GOWORK=off GO111MODULE=on
  SRC="$T/src"
  mkdir -p "$SRC/p" "$SRC/q"
  printf 'module example.com/c\n\ngo 1.21\n' > "$SRC/go.mod"
  printf 'package p\n\nfunc P() int { return 1 }\n' > "$SRC/p/p.go"
  printf 'package p\n\nimport "testing"\n\nfunc TestP(t *testing.T) { if P() != 1 { t.Fatal() } }\n' > "$SRC/p/p_test.go"
  printf 'package q\n\nfunc Q() int { return 2 }\n' > "$SRC/q/q.go"
  printf 'package q\n\nimport "testing"\n\nfunc TestQ(t *testing.T) { if Q() != 2 { t.Fatal() } }\n' > "$SRC/q/q_test.go"
}

# snapshot <dir>: a fresh copy of $SRC at <dir> (new files, new mtimes).
snapshot() { rm -rf "$1"; mkdir -p "$1"; cp -R "$SRC/." "$1/"; }
gotest() { (cd "$1" && go test ./... 2>&1); }

@test "an unchanged package is cached in a fresh snapshot at the same path, not at another path" {
  snapshot "$T/arb/src"
  run gotest "$T/arb/src"
  [ "$status" -eq 0 ]
  [[ "$output" != *"(cached)"* ]]
  snapshot "$T/arb/src"
  run gotest "$T/arb/src"
  [ "$status" -eq 0 ]
  [ "$(printf '%s\n' "$output" | grep -c '(cached)')" = 2 ]
  # The same commit at another path: compiled and run again.
  snapshot "$T/elsewhere/src"
  run gotest "$T/elsewhere/src"
  [ "$status" -eq 0 ]
  [[ "$output" != *"(cached)"* ]]
}

@test "a head seeded with a copy of its base's cache reuses the packages it did not change" {
  snapshot "$T/arb/src"
  run gotest "$T/arb/src"
  [ "$status" -eq 0 ]
  cp -R "$T/gocache" "$T/gocache.head"
  export GOCACHE="$T/gocache.head"
  printf 'package q\n\nimport "testing"\n\nfunc TestQ(t *testing.T) { t.Log("changed"); if Q() != 2 { t.Fatal() } }\n' > "$SRC/q/q_test.go"
  snapshot "$T/arb/src"
  run gotest "$T/arb/src"
  [ "$status" -eq 0 ]
  [[ "$(printf '%s\n' "$output" | grep 'example.com/c/p')" == *"(cached)"* ]]
  [[ "$(printf '%s\n' "$output" | grep 'example.com/c/q')" != *"(cached)"* ]]
}
