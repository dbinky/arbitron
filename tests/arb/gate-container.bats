#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

load helpers

# A stub docker writes its argv one per line to $T/argv and exits $DOCKER_RC.
setup() {
  arb_setup
  isolate_path
  ROOT="$T/ws"
  mkdir -p "$ROOT/work/sub" "$T/gomod" "$T/npm"
  export ARB_GATE_IMAGE=arb-gate:test DOCKER_RC=0
  unset ARB_GATE_ENGINE ARB_GATE_GOCACHE ARB_GATE_GOMODCACHE ARB_GATE_NPM_CACHE ARB_GATE_MEMORY ARB_GATE_CPUS
  argv_stub docker
}

argv_stub() { stub "$1" 'for a in "$@"; do printf "%s\n" "$a"; done > "'"$T"'/argv"; exit "${DOCKER_RC:-0}"'; }

gc() { run --separate-stderr sh "$LIB/gate-container.sh" "$@"; }

argv() { cat "$T/argv"; }
has_pair() { awk -v a="$1" -v b="$2" 'p == a && $0 == b { f = 1 } { p = $0 } END { exit f ? 0 : 1 }' "$T/argv"; }

# --- Happy path

@test "runs the command in a no-network, no-privilege throwaway container" {
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 0 ]
  [ "$(head -n 1 "$T/argv")" = run ]
  grep -qx -- --rm "$T/argv"
  grep -qx -- --pull=never "$T/argv"
  has_pair --network none
  has_pair --cap-drop ALL
  has_pair --security-opt no-new-privileges
  has_pair -v "$ROOT:/arb/src"
  has_pair -w /arb/src/work
}

@test "the image's own entrypoint is cleared: the gate runs only its command" {
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 0 ]
  grep -qx -- --entrypoint= "$T/argv"
}

@test "the image comes right before the command, which keeps its argument order" {
  gc "$ROOT" "$ROOT/work" sh -c 'echo "a b"' x
  [ "$(tail -n 5 "$T/argv" | tr '\n' '|')" = 'arb-gate:test|sh|-c|echo "a b"|x|' ]
}

@test "the Go and npm environment is offline and read-only" {
  gc "$ROOT" "$ROOT/work" go build ./...
  has_pair -e GOPROXY=off
  has_pair -e GOTOOLCHAIN=local
  has_pair -e "GOFLAGS=-mod=readonly -buildvcs=false"
  has_pair -e HOME=/tmp/home
  has_pair -e npm_config_offline=true
}

@test "no host environment is forwarded" {
  export ARB_SECRET_PROBE=probe-value-123
  gc "$ROOT" "$ROOT/work" env
  ! grep -q probe-value-123 "$T/argv" || false
  ! grep -qx -- --env-file "$T/argv" || false
  ! grep -qx -- --privileged "$T/argv"
}

@test "caches mount read-only when configured" {
  ARB_GATE_GOMODCACHE="$T/gomod" ARB_GATE_NPM_CACHE="$T/npm" gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 0 ]
  has_pair -v "$T/gomod:/cache/gomod:ro"
  has_pair -e GOMODCACHE=/cache/gomod
  has_pair -v "$T/npm:/cache/npm:ro"
  has_pair -e npm_config_cache=/cache/npm
}

@test "memory and cpu limits are passed when set" {
  ARB_GATE_MEMORY=8g ARB_GATE_CPUS=4 gc "$ROOT" "$ROOT/work" go test ./...
  has_pair --memory 8g
  has_pair --cpus 4
}

@test "podman can be the engine" {
  argv_stub podman
  rm "$T/stubs/docker"
  ARB_GATE_ENGINE=podman gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 0 ]
  [ "$(calls podman | head -c 3)" = run ]
}

@test "the command's exit status is returned" {
  DOCKER_RC=7 gc "$ROOT" "$ROOT/work" false
  [ "$status" -eq 7 ]
}

@test "a cwd equal to root is allowed; a trailing slash on root is fine" {
  gc "$ROOT/" "$ROOT" true
  [ "$status" -eq 0 ]
  has_pair -v "$ROOT:$ROOT"
}

# --- Fail closed (exit 125, no container)

@test "no image configured exits 125 without starting anything" {
  unset ARB_GATE_IMAGE
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 125 ]
  [[ "$stderr" == *ARB_GATE_IMAGE* ]]
  [ ! -e "$T/argv" ]
}

@test "a missing engine exits 125" {
  rm "$T/stubs/docker"
  gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 125 ]
}

@test "an unknown engine exits 125" {
  ARB_GATE_ENGINE=sh gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 125 ]
}

@test "bad roots and cwds exit 125" {
  gc rel "$ROOT/work" true;                 [ "$status" -eq 125 ]
  gc "$ROOT" work true;                     [ "$status" -eq 125 ]
  gc "$ROOT/work/sub" "$ROOT/work" true;    [ "$status" -eq 125 ]
  gc "$ROOT" "$ROOT-other" true;            [ "$status" -eq 125 ]
  gc / /tmp true;                           [ "$status" -eq 125 ]
  gc "$T/missing" "$T/missing" true;        [ "$status" -eq 125 ]
  mkdir -p "$T/a:b"
  gc "$T/a:b" "$T/a:b" true;                [ "$status" -eq 125 ]
  [ ! -e "$T/argv" ]
}

@test "bad cache, memory or cpu settings exit 125" {
  ARB_GATE_GOMODCACHE=rel gc "$ROOT" "$ROOT/work" true;              [ "$status" -eq 125 ]
  ARB_GATE_NPM_CACHE="$T/none" gc "$ROOT" "$ROOT/work" true;         [ "$status" -eq 125 ]
  ARB_GATE_MEMORY='8g --privileged' gc "$ROOT" "$ROOT/work" true;    [ "$status" -eq 125 ]
  ARB_GATE_CPUS='x' gc "$ROOT" "$ROOT/work" true;                    [ "$status" -eq 125 ]
  [ ! -e "$T/argv" ]
}

@test "an image starting with - exits 125" {
  ARB_GATE_IMAGE=--privileged gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 125 ]
}

@test "too few arguments exit 125" {
  gc "$ROOT" "$ROOT/work"
  [ "$status" -eq 125 ]
}

@test "a root holding git metadata is refused: only a snapshot may be mounted (PR #22 review)" {
  mkdir -p "$ROOT/.git"
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 125 ]
  [ ! -e "$T/argv" ]
  rm -rf "$ROOT/.git"; : > "$ROOT/.git"
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 125 ]
}

# --- PR #22 review round 2: prepared dashboard dependencies, read-only

@test "ARB_GATE_RO mounts the prepared dependencies read-only at the same path" {
  mkdir -p "$T/deps/dashboard/node_modules"
  ARB_GATE_RO="$T/deps" gc "$ROOT" "$ROOT/work" npx tsc --noEmit
  [ "$status" -eq 0 ]
  has_pair -v "$T/deps:$T/deps:ro"
}

@test "without ARB_GATE_RO nothing else is mounted" {
  gc "$ROOT" "$ROOT/work" go build ./...
  [ "$(grep -c '^-v$' "$T/argv")" = 1 ]
}

@test "a bad ARB_GATE_RO exits 125" {
  mkdir -p "$T/a:b"
  for ro in rel/dir "$T/none" "$T/a:b" "$ROOT" "$ROOT/work"; do
    ARB_GATE_RO="$ro" gc "$ROOT" "$ROOT/work" true
    [ "$status" -eq 125 ]
  done
}

# --- The gate container's seccomp profile (records 0133, 0147)

@test "the container runs under the repository's gate seccomp profile" {
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 0 ]
  has_pair --security-opt "seccomp=$LIB/gate-seccomp.json"
  has_pair --security-opt no-new-privileges
  cmp "$LIB/gate-seccomp.json" "$BATS_TEST_DIRNAME/../../deploy/dev/seccomp-dev.json"
}

@test "a missing seccomp profile fails without starting a container" {
  mkdir -p "$T/copy"
  cp "$LIB/gate-container.sh" "$T/copy/gate-container.sh"
  run --separate-stderr sh "$T/copy/gate-container.sh" "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 125 ]
  [[ "$stderr" == *gate-seccomp.json* ]]
  [ "$(printf '%s\n' "$stderr" | wc -l)" -eq 1 ]
  [ ! -e "$T/argv" ]
}

@test "an unreadable seccomp profile fails without starting a container" {
  [ "$(id -u)" -ne 0 ] || skip "root reads any file"
  mkdir -p "$T/copy"
  cp "$LIB/gate-container.sh" "$LIB/gate-seccomp.json" "$T/copy/"
  chmod 000 "$T/copy/gate-seccomp.json"
  run --separate-stderr sh "$T/copy/gate-container.sh" "$ROOT" "$ROOT/work" go test ./...
  chmod 600 "$T/copy/gate-seccomp.json"
  [ "$status" -eq 125 ]
  [[ "$stderr" == *gate-seccomp.json* ]]
  [ ! -e "$T/argv" ]
}

# --- Go's caches see one path (item 2)

@test "a go command sees the snapshot at one fixed path, so Go's caches match across snapshots" {
  gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 0 ]
  has_pair -v "$ROOT:/arb/src"
  has_pair -w /arb/src/work
  ! grep -qx -- "$ROOT:$ROOT" "$T/argv" || false
  gc "$ROOT/" "$ROOT" go build ./...
  has_pair -v "$ROOT:/arb/src"
  has_pair -w /arb/src
}

@test "any other command keeps the snapshot at its own path" {
  gc "$ROOT" "$ROOT/work" npx tsc --noEmit
  [ "$status" -eq 0 ]
  has_pair -v "$ROOT:$ROOT"
  has_pair -w "$ROOT/work"
}

@test "ARB_GATE_GOCACHE mounts the commit's Go cache read-write as GOCACHE" {
  mkdir -p "$T/goc"
  ARB_GATE_GOCACHE="$T/goc" gc "$ROOT" "$ROOT/work" go test ./...
  [ "$status" -eq 0 ]
  has_pair -v "$T/goc:/arb/gocache"
  has_pair -e GOCACHE=/arb/gocache
  ! has_pair -e GOCACHE=/tmp/gocache || false
}

@test "without ARB_GATE_GOCACHE the Go cache is the container's own" {
  gc "$ROOT" "$ROOT/work" go test ./...
  has_pair -e GOCACHE=/tmp/gocache
  ! grep -q ':/arb/gocache$' "$T/argv" || false
}

@test "a bad ARB_GATE_GOCACHE exits 125" {
  mkdir -p "$T/a:b"
  for g in rel/dir "$T/none" "$T/a:b" "$ROOT" "$ROOT/work" "$T"; do
    ARB_GATE_GOCACHE="$g" gc "$ROOT" "$ROOT/work" go test ./...
    [ "$status" -eq 125 ] || { echo "accepted: $g" >&2; return 1; }
  done
  [ ! -e "$T/argv" ]
}
