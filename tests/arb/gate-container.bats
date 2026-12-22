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
  unset ARB_GATE_ENGINE ARB_GATE_GOMODCACHE ARB_GATE_NPM_CACHE ARB_GATE_MEMORY ARB_GATE_CPUS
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
  has_pair -v "$ROOT:$ROOT"
  has_pair -w "$ROOT/work"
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

# --- The container dies with its runner

# slow_stub: docker whose run logs its argv to $T/argv and then waits (at most
# 10s) for $T/killed; kill creates $T/killed.
slow_stub() {
  stub docker 'case "$1" in
  run) for a in "$@"; do printf "%s\n" "$a"; done > "'"$T"'/argv"
       n=0; while [ ! -e "'"$T"'/killed" ] && [ "$n" -lt 100 ]; do sleep 0.1; n=$((n + 1)); done; exit 137 ;;
  kill) : > "'"$T"'/killed"; exit 0 ;;
esac'
}
cname() { awk 'p == "--name" { print; exit } { p = $0 }' "$T/argv"; }
# wait_for <file>: until it exists, at most 10s.
wait_for() { local n=0; until [ -e "$1" ] || [ "$n" -ge 100 ]; do sleep 0.1; n=$((n + 1)); done; [ -e "$1" ]; }

@test "each container gets its own name, even within one second" {
  stub date 'echo 1700000000'
  gc "$ROOT" "$ROOT/work" true
  a="$(cname)"
  gc "$ROOT" "$ROOT/work" true
  b="$(cname)"
  [[ "$a" == arb-gate-* ]]
  [[ "$b" == arb-gate-* ]]
  [ "$a" != "$b" ]
}

@test "a run that ends by itself kills nothing" {
  DOCKER_RC=3 gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 3 ]
  [ -z "$(calls docker | grep '^kill')" ]
}

@test "TERM or HUP to the runner kills its container, once" {
  slow_stub
  for sig in TERM HUP; do
    rm -f "$T/argv" "$T/killed"; : > "$T/stub.log"
    sh "$LIB/gate-container.sh" "$ROOT" "$ROOT/work" go test ./... 3>&- >/dev/null 2>&1 &
    pid=$!
    wait_for "$T/argv"
    kill -"$sig" "$pid"
    rc=0; wait "$pid" || rc=$?
    [ "$rc" -ne 0 ]
    wait_for "$T/killed"
    sleep 1
    [ "$(calls docker | grep '^kill')" = "kill $(cname)" ]
  done
}

@test "SIGKILL to the runner's whole process group still kills its container" {
  slow_stub
  setsid sh -c 'echo $$ > "$1/pg"; exec sh "$2/gate-container.sh" "$3" "$3/work" go test ./...' _ "$T" "$LIB" "$ROOT" 3>&- >/dev/null 2>&1 &
  wait_for "$T/argv"
  kill -KILL -- "-$(cat "$T/pg")"
  wait_for "$T/killed"
  grep -qx "docker kill $(cname)" "$T/stub.log"
}

# creating_stub: docker whose run hands the container to a "daemon" (its own
# session, so it outlives the run) that creates it for 1s, then starts it
# and lets it run (at most 10s) until a kill; kill fails until it started.
# The run waits for the container's end.
creating_stub() {
  stub docker 'case "$1" in
  run) for a in "$@"; do printf "%s\n" "$a"; done > "'"$T"'/argv"
       setsid sh -c '"'"'sleep 1; : > "$1/started"; n=0
         while [ ! -e "$1/killed" ] && [ "$n" -lt 100 ]; do sleep 0.1; n=$((n + 1)); done
         [ -e "$1/killed" ] || : > "$1/finished"'"'"' _ "'"$T"'" < /dev/null > /dev/null 2>&1 &
       n=0; while [ ! -e "'"$T"'/killed" ] && [ ! -e "'"$T"'/finished" ] && [ "$n" -lt 120 ]; do sleep 0.1; n=$((n + 1)); done
       exit 137 ;;
  kill) [ -e "'"$T"'/started" ] || exit 1; : > "'"$T"'/killed"; exit 0 ;;
esac'
}

@test "TERM while the container is still being created: the kill is retried until it lands" {
  creating_stub
  sh "$LIB/gate-container.sh" "$ROOT" "$ROOT/work" go test ./... 3>&- >/dev/null 2>&1 &
  pid=$!
  wait_for "$T/argv"
  kill -TERM "$pid"
  rc=0; wait "$pid" || rc=$?
  [ "$rc" -ne 0 ]
  wait_for "$T/killed"
  [ ! -e "$T/finished" ]
}

@test "SIGKILL of the runner alone still kills its container" {
  slow_stub
  sh "$LIB/gate-container.sh" "$ROOT" "$ROOT/work" go test ./... 3>&- >/dev/null 2>&1 &
  pid=$!
  wait_for "$T/argv"
  kill -KILL "$pid"
  wait_for "$T/killed"
  grep -qx "docker kill $(cname)" "$T/stub.log"
}

@test "SIGKILL of the whole group while the container is being created: the watcher retries the kill" {
  creating_stub
  setsid sh -c 'echo $$ > "$1/pg"; exec sh "$2/gate-container.sh" "$3" "$3/work" go test ./...' _ "$T" "$LIB" "$ROOT" 3>&- >/dev/null 2>&1 &
  wait_for "$T/argv"
  kill -KILL -- "-$(cat "$T/pg")"
  wait_for "$T/killed"
  sleep 0.3
  [ ! -e "$T/finished" ]
}

@test "without setsid the runner refuses (exit 125) before starting anything" {
  rm -f "$T/bin/setsid"
  gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 125 ]
  [[ "$stderr" == *setsid* ]]
  [ ! -e "$T/argv" ]
}

@test "a watcher that never starts fails the runner (exit 125) before the container starts" {
  slow_stub
  stub setsid 'exit 0'
  ln -sf "$(PATH=/usr/bin:/bin command -v timeout)" "$T/bin/timeout"
  run --separate-stderr timeout 30 sh "$LIB/gate-container.sh" "$ROOT" "$ROOT/work" true
  [ "$status" -eq 125 ]
  [[ "$stderr" == *"watcher did not start"* ]]
  [ ! -e "$T/argv" ]
}
