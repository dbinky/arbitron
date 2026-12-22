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

# --- The container dies with its runner, or the reaper removes it

# cid_stub: a docker whose run logs its argv to $T/argv, waits $CREATE_DELAY
# seconds (default 0: creation), writes its container id (c0ffee<pid>) to the
# --cidfile and the labels (pid start pidns) to $T/labels.<id>, marks
# $T/running.<id>, and then runs until $T/killed.<id> (exit 137) or
# $T/finish.<id> (exit 0) appears (at most 10s;
# with CLIENT_DIES=1 the client SIGKILLs itself at once, the "container"
# running on). kill <id> waits $KILL_DELAY seconds, then marks
# $T/killed.<id>. For the reaper: ps lists every running id; inspect prints
# an id's labels; rm -f marks it killed.
cid_stub() {
  stub docker 'case "$1" in
  run) for a in "$@"; do printf "%s\n" "$a"; done > "'"$T"'/argv"
       c=""; n=""; for a in "$@"; do [ "$n" != 1 ] || c="$a"; n=""; [ "$a" != --cidfile ] || n=1; done
       sleep "${CREATE_DELAY:-0}"
       id="c0ffee$$"
       awk -F= "/^arb.gate.pid=/ { p = \$2 } /^arb.gate.start=/ { s = \$2 } /^arb.gate.pidns=/ { n = \$2 } END { print p, s, n }" "'"$T"'/argv" > "'"$T"'/labels.$id"
       : > "'"$T"'/running.$id"
       printf "%s" "$id" > "$c"
       [ -z "${CLIENT_DIES:-}" ] || kill -KILL $$
       n=0; while [ ! -e "'"$T"'/killed.$id" ] && [ ! -e "'"$T"'/finish.$id" ] && [ "$n" -lt 100 ]; do sleep 0.1; n=$((n + 1)); done
       rm -f "'"$T"'/running.$id"; [ -e "'"$T"'/killed.$id" ] && exit 137; exit 0 ;;
  kill) sleep "${KILL_DELAY:-0}"; : > "'"$T"'/killed.$2"; exit 0 ;;
  ps) for f in "'"$T"'"/running.*; do [ ! -e "$f" ] || printf "%s\n" "${f##*/running.}"; done ;;
  inspect) for a in "$@"; do id="$a"; done; cat "'"$T"'/labels.$id" ;;
  rm) for a in "$@"; do id="$a"; done; : > "'"$T"'/killed.$id"; rm -f "'"$T"'/running.$id" ;;
esac'
}
# wait_for <file-glob>: until a file matches, at most 10s.
wait_for() { local n=0; until compgen -G "$1" >/dev/null || [ "$n" -ge 100 ]; do sleep 0.1; n=$((n + 1)); done; compgen -G "$1" >/dev/null; }
# cid: the id the last run wrote.
cid() { local f; for f in "$T"/labels.*; do printf '%s' "${f##*/labels.}"; done; }
label() { awk -v k="arb.gate.$1=" 'p == "--label" && index($0, k) == 1 { print substr($0, length(k) + 1) } { p = $0 }' "$T/argv"; }
start_of() { sed 's/.*) //' "/proc/$1/stat" | cut -d' ' -f20; }
start_runner() { sh "$LIB/gate-container.sh" "$ROOT" "$ROOT/work" go test ./... 3>&- >/dev/null 2>&1 & RUNNER=$!; }
reap() { run --separate-stderr sh "$LIB/gate-reaper.sh"; }

@test "the container writes its id to a cidfile and is labelled with its runner's pid, start time and pid namespace" {
  stub docker 'for a in "$@"; do printf "%s\n" "$a"; done > "'"$T"'/argv"
p="$(awk -F= "/^arb.gate.pid=/ { print \$2 }" "'"$T"'/argv")"
[ "$p" = "$PPID" ] && sed "s/.*) //" "/proc/$p/stat" | cut -d" " -f20 > "'"$T"'/start"'
  gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 0 ]
  has_pair --cidfile "$(awk 'p == "--cidfile" { print } { p = $0 }' "$T/argv")"
  [[ "$(awk 'p == "--cidfile" { print } { p = $0 }' "$T/argv")" == /* ]]
  [ -n "$(cat "$T/start")" ]
  [ "$(label start)" = "$(cat "$T/start")" ]
  [ "$(label pidns)" = "$(readlink /proc/self/ns/pid)" ]
  ! grep -qx -- --name "$T/argv" || false
}

@test "a run that ends by itself kills nothing" {
  DOCKER_RC=3 gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 3 ]
  cid_stub
  start_runner
  wait_for "$T/running.*"
  : > "$T/finish.$(cid)"
  rc=0; wait "$RUNNER" || rc=$?
  [ "$rc" -eq 0 ]
  [ -z "$(calls docker | grep '^kill')" ]
}

@test "TERM or HUP to the runner kills its container by the id in its cidfile, once" {
  cid_stub
  for sig in TERM HUP; do
    rm -f "$T"/labels.* "$T"/running.* "$T"/killed.*; : > "$T/stub.log"
    start_runner
    wait_for "$T/running.*"
    kill -"$sig" "$RUNNER"
    rc=0; wait "$RUNNER" || rc=$?
    [ "$rc" -ne 0 ]
    [ -e "$T/killed.$(cid)" ]
    [ "$(calls docker | grep '^kill')" = "kill $(cid)" ]
  done
}

@test "TERM while the container is still being created: the runner waits for its id, then kills it" {
  cid_stub
  CREATE_DELAY=2 start_runner
  wait_for "$T/argv"
  kill -TERM "$RUNNER"
  rc=0; wait "$RUNNER" || rc=$?
  [ "$rc" -ne 0 ]
  [ -e "$T/killed.$(cid)" ]
  [ "$(calls docker | grep '^kill')" = "kill $(cid)" ]
}

@test "the engine client dying while its container runs: the runner kills the container" {
  cid_stub
  CLIENT_DIES=1 start_runner
  rc=0; wait "$RUNNER" || rc=$?
  [ "$rc" -eq 137 ]
  [ -e "$T/killed.$(cid)" ]
}

@test "a docker kill that hangs is bounded: the runner still exits" {
  cid_stub
  ln -sf "$(PATH=/usr/bin:/bin command -v timeout)" "$T/bin/timeout"
  KILL_DELAY=60 start_runner
  wait_for "$T/running.*"
  local t0; t0="$(date +%s)"
  kill -TERM "$RUNNER"
  rc=0; wait "$RUNNER" || rc=$?
  [ "$rc" -ne 0 ]
  [ $(( $(date +%s) - t0 )) -le 15 ]
  [ "$(calls docker | grep '^kill')" = "kill $(cid)" ]
}

@test "SIGKILL of the runner's whole process group: the reaper removes the container it left" {
  cid_stub
  setsid sh -c 'echo $$ > "$1/pg"; exec sh "$2/gate-container.sh" "$3" "$3/work" go test ./...' _ "$T" "$LIB" "$ROOT" 3>&- >/dev/null 2>&1 &
  wait_for "$T/running.*"
  kill -KILL -- "-$(cat "$T/pg")"
  sleep 0.3
  [ -e "$T/running.$(cid)" ]
  reap
  [ "$status" -eq 0 ]
  [ -e "$T/killed.$(cid)" ]
}

@test "without setsid the runner still runs its container" {
  rm -f "$T/bin/setsid"
  gc "$ROOT" "$ROOT/work" true
  [ "$status" -eq 0 ]
  [ "$(head -n 1 "$T/argv")" = run ]
}

# --- The reaper (gate-reaper.sh)

# reaper_stub: docker ps lists the ids in $T/ps; inspect <id> prints
# $T/labels.<id>; rm -f <id> logs (stub.log) and marks $T/killed.<id>.
reaper_stub() {
  stub docker 'case "$1" in
  ps) [ -z "${PS_HANG:-}" ] || sleep 60; cat "'"$T"'/ps" ;;
  inspect) for a in "$@"; do id="$a"; done; cat "'"$T"'/labels.$id" ;;
  rm) for a in "$@"; do id="$a"; done; : > "'"$T"'/killed.$id" ;;
esac'
}

@test "the reaper removes a gate container whose runner is gone or whose pid was reused, and spares a live one" {
  reaper_stub
  ns="$(readlink /proc/self/ns/pid)"
  sleep 30 & local live=$!
  sh -c 'exit 0' & local gone=$!; wait "$gone"
  printf 'aaa1\nbbb2\nccc3\nddd4\neee5\n' > "$T/ps"
  printf '%s %s %s\n' "$live" "$(start_of "$live")" "$ns" > "$T/labels.aaa1"
  printf '%s %s %s\n' "$gone" 12345 "$ns" > "$T/labels.bbb2"
  printf '%s %s %s\n' "$live" "$(( $(start_of "$live") + 1 ))" "$ns" > "$T/labels.ccc3"
  printf '%s %s %s\n' "$gone" 12345 'pid:[1]' > "$T/labels.ddd4"
  printf 'x y %s\n' "$ns" > "$T/labels.eee5"
  reap
  kill "$live" 2>/dev/null || true
  [ "$status" -eq 0 ]
  [ ! -e "$T/killed.aaa1" ]
  [ -e "$T/killed.bbb2" ]
  [ -e "$T/killed.ccc3" ]
  [ ! -e "$T/killed.ddd4" ]
  [ -e "$T/killed.eee5" ]
  [ -n "$(calls docker | grep '^ps' | grep -- 'label=arb.gate.pid')" ]
}

@test "the reaper's engine calls are bounded: a hanging docker ps fails it, it never hangs" {
  reaper_stub
  : > "$T/ps"
  local t0; t0="$(date +%s)"
  PS_HANG=1 reap
  [ "$status" -ne 0 ]
  [ $(( $(date +%s) - t0 )) -le 15 ]
}

@test "the reaper with no engine installed has nothing to reap" {
  rm -f "$T/stubs/docker"
  reap
  [ "$status" -eq 0 ]
}
