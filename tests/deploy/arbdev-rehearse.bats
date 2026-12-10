#!/usr/bin/env bats
# Tests for `arbdev.sh rehearse`: a promotion dry run against dev, run under
# dev's root lock and the container lock, behind its own maintenance marker.
# Docker, /proc and promote-prod.sh are stubbed.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../deploy/dev/arbdev.sh"
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root"
  export ARB_DEV_HEALTH_TIMEOUT=2
  STUB_DIR="$BATS_TEST_TMPDIR/stub"; mkdir -p "$STUB_DIR"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log" DOCKER_PS_ID="$BATS_TEST_TMPDIR/docker.psid"
  cat > "$STUB_DIR/docker" <<'STUB'
#!/bin/bash
echo "$*" >> "$DOCKER_LOG"
case "$*" in *State.Pid*) echo "${STUB_PID:-100}"; exit 0 ;; esac
case "$*" in inspect*) echo "$ARB_DEV_ROOT/builds"; exit 0 ;; esac
case " $* " in *" ps -q "*) [ -e "$DOCKER_PS_ID" ] && cat "$DOCKER_PS_ID" ;; esac
exit 0
STUB
  chmod +x "$STUB_DIR/docker"
  export ARB_DEV_DOCKER="$STUB_DIR/docker"
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  touch "$BATS_TEST_TMPDIR/health"
  export ARB_DEV_HEALTH_URL="file://$BATS_TEST_TMPDIR/health"
  export ARB_DEV_REPO="$BATS_TEST_TMPDIR/norepo"
  export ARB_DEV_PROC="$BATS_TEST_TMPDIR/proc"
  export PATH="$STUB_DIR:$PATH"
  "$SCRIPT" init >/dev/null

  # The current build, active and serving.
  SHA="$(printf 'b%.0s' {1..40})"
  d="$ARB_DEV_ROOT/builds/$SHA"; mkdir -p "$d"
  printf '#!/bin/sh\necho dev\n' > "$d/arbitron"; chmod +x "$d/arbitron"
  echo '{"source":"ci"}' > "$d/BUILD.json"
  ln -sfn "$SHA" "$ARB_DEV_ROOT/builds/current"
  ACT=11111111-2222-3333-4444-555555555555
  jq -n --arg sha "$SHA" --arg b "$(sha256sum < "$d/BUILD.json" | cut -d' ' -f1)" --arg a "$ACT" \
    '{sha: $sha, build: $b, activation: $a}' > "$ARB_DEV_ROOT/builds/active.json"
  DIGEST="$(sha256sum < "$d/arbitron" | cut -d' ' -f1)"
  APPROVE="$(printf 'c%.0s' {1..64})"
  echo abc123 > "$DOCKER_PS_ID"
  fake_server "$d/arbitron"
  M="$ARB_DEV_ROOT/maintenance"
  FLAG="$ARB_DEV_ROOT/home/.arbitron/server-hold"

  # The stub dry run records its arguments, its environment, whether it could
  # take either lock and whether the marker was there; then it does what the
  # test asks (PROMOTE_DO: a shell snippet) and exits PROMOTE_RC.
  export PROMOTE_REC="$BATS_TEST_TMPDIR/promote.rec"
  cat > "$STUB_DIR/promote" <<'STUB'
#!/bin/bash
{
  echo "args: $*"
  echo "env: ARB_DEV_ROOT=$ARB_DEV_ROOT PORT=$PORT HOLD_FLAG=$HOLD_FLAG"
  if flock -n "$ARB_DEV_ROOT/.arbdev.lock" true; then echo "root lock: free"; else echo "root lock: held"; fi
  if flock -n "$ARB_DEV_CONTAINER_LOCK" true; then echo "container lock: free"; else echo "container lock: held"; fi
  echo "marker: $(cat "$ARB_DEV_ROOT/maintenance" 2>/dev/null)"
} >> "$PROMOTE_REC"
eval "${PROMOTE_DO:-}"
exit "${PROMOTE_RC:-0}"
STUB
  chmod +x "$STUB_DIR/promote"
  export ARB_DEV_PROMOTE="$STUB_DIR/promote"
}

# fake_server <exe>: the container's init (100) has one `arbitron serve` (101)
# running <exe>, in the host's network namespace, owning the listener on dev's
# port. The host's own table ($PROC/net) starts with nothing listening.
TCP_HDR='  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode'
listen_line() {
  printf '   0: %s:%s %s:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 %s 1 0 100 0 0 10 0\n' \
    "$1" "$(printf '%04X' "${3:-${ARB_DEV_PORT:-9090}}")" "$(printf '0%.0s' $(seq ${#1}))" "$2"
}
fake_server() {
  local p="$ARB_DEV_PROC"
  rm -rf "$p"; mkdir -p "$p/100/task/100" "$p/101/fd" "$p/101/net" "$p/101/ns" "$p/self/ns" "$p/net"
  echo "101 " > "$p/100/task/100/children"
  printf '/opt/arbitron/builds/current/arbitron\0serve\0' > "$p/101/cmdline"
  ln -s "$1" "$p/101/exe"
  ln -s 'socket:[55555]' "$p/101/fd/7"
  ln -s 'net:[4026531840]' "$p/self/ns/net"; ln -s 'net:[4026531840]' "$p/101/ns/net"
  printf '%s\n' "$TCP_HDR" > "$p/101/net/tcp6"
  { printf '%s\n' "$TCP_HDR"; listen_line 00000000 55555; } > "$p/101/net/tcp"
  printf '%s\n' "$TCP_HDR" > "$p/net/tcp"; printf '%s\n' "$TCP_HDR" > "$p/net/tcp6"
}

@test "rehearse refuses when a dev marker exists" {
  printf 'held by hand\n' > "$M"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"maintenance exists: dev is already held"* ]]
  [ "$(cat "$M")" = "held by hand" ]
  [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses a malformed approval or a missing one, touching nothing" {
  run "$SCRIPT" rehearse --approve ABC
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
  run "$SCRIPT" rehearse
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses unless the current build is the active one" {
  rm "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the active build"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse holds the dev lock and the container lock while the dry run runs" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  grep -qx "root lock: held" "$PROMOTE_REC"
  grep -qx "container lock: held" "$PROMOTE_REC"
}

@test "the dry run gets the rehearsal id, the approval, dev's root, port and flag, and runs in the foreground" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  marker="$(sed -n 's/^marker: //p' "$PROMOTE_REC")"
  id="$(jq -r .rehearsal <<< "$marker")"
  [[ "$id" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]
  grep -qx "args: dry-run --target dev --rehearsal $id --approve $APPROVE --foreground" "$PROMOTE_REC"
  grep -qx "env: ARB_DEV_ROOT=$ARB_DEV_ROOT PORT=9090 HOLD_FLAG=/home/arbitron/.arbitron/server-hold" "$PROMOTE_REC"
}

@test "the marker names the rehearsal, the build, its digest, the activation and the wrapper" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  marker="$(sed -n 's/^marker: //p' "$PROMOTE_REC")"
  jq -e --arg sha "$SHA" --arg dg "$DIGEST" --arg a "$ACT" \
    '.sha == $sha and .digest == $dg and .activation == $a and (.wrapper_pid | type == "number")
     and (.started_at | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}Z$"))' <<< "$marker"
}

@test "a passing dry run clears the marker" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]; [ ! -e "$M" ]
}

@test "a failure leaving the container stopped keeps the marker, so pull does nothing" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"--recover"* ]]
  [ -e "$M" ]
  run "$SCRIPT" pull
  [[ "$output" == *"maintenance exists; skipping"* ]]
}

@test "a failure leaving the server flag keeps the marker" {
  PROMOTE_RC=3 PROMOTE_DO='printf x > "$ARB_DEV_ROOT/home/.arbitron/server-hold"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
}

@test "a failure leaving another build serving, or another build current, keeps the marker" {
  o="$BATS_TEST_TMPDIR/other"; printf 'other\n' > "$o"
  PROMOTE_RC=3 PROMOTE_DO="ln -sfn '$o' '$ARB_DEV_PROC/101/exe'" run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
  rm -f "$M"; fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$ARB_DEV_ROOT/builds/active.json"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
}

@test "a failure with the expected build serving and no flag clears the marker, and still fails" {
  PROMOTE_RC=3 run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"failed"* ]]
  [ ! -e "$M" ]
  [ -e "$PROMOTE_REC" ]
}

@test "a marker replaced during the dry run is left alone" {
  PROMOTE_DO='printf "{\"rehearsal\":\"someone-else\"}" > "$ARB_DEV_ROOT/maintenance"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer"* ]]
  [ "$(jq -r .rehearsal "$M")" = someone-else ]
}

@test "maintenance off will not clear a rehearsal's marker" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ -e "$M" ]
  run "$SCRIPT" maintenance off
  [ "$status" -ne 0 ]; [[ "$output" == *"--recover"* ]]
  [ -e "$M" ]
}

@test "a marker that appears just before ours is linked in is not replaced" {
  # mktemp (the step before the link) lets another holder in.
  printf '#!/bin/bash\nprintf "raced\\n" > "$ARB_DEV_ROOT/maintenance"\nexec /usr/bin/mktemp "$@"\n' > "$BATS_TEST_TMPDIR/stub/mktemp"
  chmod +x "$BATS_TEST_TMPDIR/stub/mktemp"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"appeared"* ]]
  [ "$(cat "$M")" = raced ]
  [ ! -e "$PROMOTE_REC" ]
  [ -z "$(ls -A "$ARB_DEV_ROOT" | grep '^\.maintenance\.')" ]
}

# --- rehearse --recover ----------------------------------------------------------

ID=0a1b2c3d-0000-4000-8000-123456789abc
# held <id>: dev left behind by a failed rehearsal <id>: its marker, and the
# container stopped.
held() {
  jq -nc --arg id "$1" --arg sha "$SHA" --arg dg "$DIGEST" --arg a "$ACT" \
    '{rehearsal: $id, started_at: "2026-12-09T00:00:00Z", sha: $sha, digest: $dg, activation: $a, wrapper_pid: 1}' > "$M"
  rm -f "$DOCKER_PS_ID"
}
# flag_by <id>: the server flag rehearsal <id> wrote, and its journal entry.
flag_by() {
  printf '{"by":"promote-prod.sh","promotion_id":"%s"}' "$1" > "$FLAG"
  mkdir -p "$ARB_DEV_ROOT/rehearsals/$1"
  jq -n --arg dg "$(sha256sum < "$FLAG" | cut -d' ' -f1)" --arg p "$FLAG" '{flag: {path: $p, digest: $dg, created: true}}' \
    > "$ARB_DEV_ROOT/rehearsals/$1/state.json"
}
# The docker stub starts the container (and its server) on `up`.
started() { cat "$DOCKER_LOG" 2>/dev/null | grep -c ' up -d arbitron' || true; }
up_runs() { printf '%s\n' 'case " $* " in *" up "*) echo abc123 > "$DOCKER_PS_ID" ;; esac' >> "$STUB_DIR/docker.hook"; }
setup_hook() {
  : > "$STUB_DIR/docker.hook"
  sed -i '2a [ -f "$(dirname "$0")/docker.hook" ] && . "$(dirname "$0")/docker.hook"' "$STUB_DIR/docker"
}

# listener <port> <log>: a real TCP listener that logs each connection and
# the first line it receives; its pid in $BATS_TEST_TMPDIR/listener.pid.
listener() {
  python3 -c '
import socket, sys, threading
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1]))); s.listen(8)
log = open(sys.argv[2], "a", buffering=1)
print("ready", flush=True)
while True:
    c, _ = s.accept(); log.write("connect\n"); c.settimeout(2)
    try: log.write("line " + c.recv(4096).split(b"\r\n")[0].decode() + "\n")
    except Exception: pass
    c.close()
' "$1" "$2" > "$BATS_TEST_TMPDIR/listener.out" 2>&1 &
  echo $! > "$BATS_TEST_TMPDIR/listener.pid"
  for _ in $(seq 50); do grep -q ready "$BATS_TEST_TMPDIR/listener.out" 2>/dev/null && return 0; sleep 0.1; done
  return 1
}
free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
teardown() { [ -f "$BATS_TEST_TMPDIR/listener.pid" ] && kill "$(cat "$BATS_TEST_TMPDIR/listener.pid")" 2>/dev/null; true; }

@test "recover with another id is refused" {
  held "$ID"; setup_hook; up_runs
  run "$SCRIPT" rehearse --recover 99999999-0000-4000-8000-000000000000
  [ "$status" -ne 0 ]; [[ "$output" == *"does not name rehearsal"* ]]
  [ -e "$M" ]; [ "$(started)" = 0 ]
}

@test "recover refuses a malformed id" {
  held "$ID"
  run "$SCRIPT" rehearse --recover '../x'
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
}

@test "recover after a stopped container restarts the expected build and clears the marker" {
  held "$ID"; setup_hook; up_runs
  ln -sfn "$(printf 'd%.0s' {1..40})" "$ARB_DEV_ROOT/builds/current"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]
  [ "$(started)" = 1 ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA" ]
  [ ! -e "$M" ]
}

@test "recover with the container running starts nothing and clears the marker" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]; [ "$(started)" = 0 ]; [ ! -e "$M" ]
}

@test "recover removes the flag its rehearsal wrote, unchanged, and clears the marker" {
  held "$ID"; setup_hook; up_runs; flag_by "$ID"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]; [ ! -e "$FLAG" ]; [ ! -e "$M" ]
}

@test "recover leaves a flag it did not write and keeps the marker" {
  held "$ID"; setup_hook; up_runs
  flag_by 99999999-0000-4000-8000-000000000000
  mkdir -p "$ARB_DEV_ROOT/rehearsals/$ID"; cp "$ARB_DEV_ROOT/rehearsals/99999999-0000-4000-8000-000000000000/state.json" "$ARB_DEV_ROOT/rehearsals/$ID/"
  before="$(cat "$FLAG")"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]
  [ "$(cat "$FLAG")" = "$before" ]; [ -e "$M" ]
}

@test "recover leaves its own flag when its bytes changed, or no journal records it" {
  held "$ID"; setup_hook; up_runs; flag_by "$ID"
  printf '{"by":"promote-prod.sh","promotion_id":"%s","x":1}' "$ID" > "$FLAG"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -e "$FLAG" ]; [ -e "$M" ]
  flag_by "$ID"; rm "$ARB_DEV_ROOT/rehearsals/$ID/state.json"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -e "$FLAG" ]; [ -e "$M" ]
  flag_by "$ID"; rm "$FLAG"; ln -s "$BATS_TEST_TMPDIR/elsewhere" "$FLAG"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -L "$FLAG" ]; [ -e "$M" ]
}

@test "recover refuses a staged binary that does not hash to the marker's digest, before starting anything" {
  held "$ID"; setup_hook; up_runs
  printf '#!/bin/sh\necho changed\n' > "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not hash to"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "recover keeps the marker when the restarted server is not the expected build" {
  held "$ID"; setup_hook; up_runs
  o="$BATS_TEST_TMPDIR/other"; printf 'other\n' > "$o"; ln -sfn "$o" "$ARB_DEV_PROC/101/exe"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not build $SHA's"* ]]; [ -e "$M" ]
}

@test "recover keeps the marker when the build is no longer the active one" {
  held "$ID"; setup_hook; up_runs
  rm "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"--force-maintenance"* ]]; [ -e "$M" ]
}

@test "a rehearsal failure after the stop, then pull with a newer build: the active build and container are untouched" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ -e "$M" ]
  : > "$DOCKER_LOG"
  run "$SCRIPT" pull
  [[ "$output" == *"maintenance exists; skipping"* ]]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA" ]
  ! grep -qE ' (up|restart) ' "$DOCKER_LOG"
}

@test "recover with a stand-in on dev's port before it starts: zero connections, nothing started" {
  port="$(free_port)"; export ARB_DEV_PORT="$port"; unset ARB_DEV_HEALTH_URL
  fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  rm -rf "$ARB_DEV_PROC/net"; ln -s /proc/net "$ARB_DEV_PROC/net"    # the host's real table
  log="$BATS_TEST_TMPDIR/standin.log"; : > "$log"
  listener "$port" "$log"
  held "$ID"; setup_hook; up_runs
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"listens on dev's port"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
  [ ! -s "$log" ]
}

@test "recover with a stand-in that binds after the port check: zero writes, and recovery refuses" {
  port="$(free_port)"; export ARB_DEV_PORT="$port"; unset ARB_DEV_HEALTH_URL
  fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  log="$BATS_TEST_TMPDIR/standin.log"; : > "$log"
  held "$ID"; setup_hook; up_runs
  # The stand-in binds as the container starts, so the server cannot; the
  # server's view of the table is the host's real one.
  export -f listener; export BATS_TEST_TMPDIR
  printf 'case " $* " in *" up "*) listener %s %s ;; esac\n' "$port" "$log" >> "$STUB_DIR/docker.hook"
  rm -rf "$ARB_DEV_PROC/101/net"; ln -s /proc/net "$ARB_DEV_PROC/101/net"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not held (only) by the dev container"* ]]
  [ -e "$M" ]
  kill -0 "$(cat "$BATS_TEST_TMPDIR/listener.pid")"    # the stand-in really holds the port
  ! grep -qE '^line (POST|PUT|PATCH|DELETE)' "$log"
  ! grep -q '^connect' "$log"
}

@test "recover refuses a marker without a well-formed build and digest" {
  held "$ID"; setup_hook; up_runs
  jq -c '.sha = "../../etc"' "$M" > "$M.t" && mv "$M.t" "$M"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not record a build and digest"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "recover keeps the marker when the server does not become healthy" {
  held "$ID"; setup_hook; up_runs
  rm -f "$BATS_TEST_TMPDIR/health"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not become healthy"* ]]; [ -e "$M" ]
}

@test "recover leaves a flag that is a link, even to the journaled bytes" {
  held "$ID"; setup_hook; up_runs; flag_by "$ID"
  mv "$FLAG" "$BATS_TEST_TMPDIR/copy"; ln -s "$BATS_TEST_TMPDIR/copy" "$FLAG"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]
  [ -L "$FLAG" ]; [ -e "$BATS_TEST_TMPDIR/copy" ]; [ -e "$M" ]
}

@test "recover keeps the marker when the running server is a build other than the marker's digest" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"
  # builds/<sha> was restaged with other bytes and the container runs them.
  printf '#!/bin/sh\necho restaged\n' > "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not serving"* ]]; [ -e "$M" ]
}

@test "recover with the host's socket table unreadable starts nothing" {
  held "$ID"; setup_hook; up_runs
  rm "$ARB_DEV_PROC/net/tcp"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"unreadable"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}
