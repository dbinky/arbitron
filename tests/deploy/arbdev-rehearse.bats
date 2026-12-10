#!/usr/bin/env bats
# Tests for `arbdev.sh rehearse`: a promotion dry run against dev, run under
# dev's root lock and the container lock, behind its own markers (this
# root's, and one on the shared container), and `rehearse --recover`.
# Docker, /proc and promote-prod.sh are stubbed. Dev's server is a real HTTP
# listener on a free port, so every health request lands somewhere counted,
# and ARB_DEV_HEALTH_URL is a decoy that must never be used here.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../deploy/dev/arbdev.sh"
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root"
  export ARB_DEV_HEALTH_TIMEOUT=2
  STUB_DIR="$BATS_TEST_TMPDIR/stub"; mkdir -p "$STUB_DIR"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log" DOCKER_PS_ID="$BATS_TEST_TMPDIR/docker.psid"
  # The container's init pid is 100 while it runs (DOCKER_PS_ID exists) and
  # 0 while stopped. Its mounts are this root's builds and home unless
  # STUB_HOME names another. A hook file lets a test act on `up`.
  cat > "$STUB_DIR/docker" <<'STUB'
#!/bin/bash
echo "$*" >> "$DOCKER_LOG"
[ -f "$(dirname "$0")/docker.hook" ] && . "$(dirname "$0")/docker.hook"
case "$*" in *State.Pid*) if [ -e "$DOCKER_PS_ID" ]; then echo 100; else echo 0; fi; exit 0 ;; esac
case "$*" in *'"/home/arbitron"'*) echo "${STUB_HOME:-$ARB_DEV_ROOT/home}"; exit 0 ;; esac
case "$*" in inspect*) echo "$ARB_DEV_ROOT/builds"; exit 0 ;; esac
case " $* " in *" ps -q "*) [ -e "$DOCKER_PS_ID" ] && cat "$DOCKER_PS_ID" ;; esac
exit 0
STUB
  chmod +x "$STUB_DIR/docker"
  : > "$STUB_DIR/docker.hook"
  export ARB_DEV_DOCKER="$STUB_DIR/docker"
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  H="$BATS_TEST_TMPDIR/container.hold"
  export ARB_DEV_REPO="$BATS_TEST_TMPDIR/norepo"
  export ARB_DEV_PROC="$BATS_TEST_TMPDIR/proc"
  # This host's own timer units are never read here.
  export ARB_DEV_SYSTEMD_DIR="$BATS_TEST_TMPDIR/units"; mkdir -p "$ARB_DEV_SYSTEMD_DIR"
  # systemd's view of the units: drop-ins from STUB_DROPINS (none by default).
  printf '#!/bin/sh\necho "${STUB_DROPINS:-}"\n' > "$STUB_DIR/sdshow"; chmod +x "$STUB_DIR/sdshow"
  export ARB_DEV_SYSTEMCTL_SHOW="$STUB_DIR/sdshow"
  # A decoy: if anything here used ARB_DEV_HEALTH_URL, this file would log it.
  DECOY="$BATS_TEST_TMPDIR/decoy"; : > "$DECOY"
  export ARB_DEV_HEALTH_URL="file://$DECOY"
  # gh must never be called while dev is held.
  export GH_LOG="$BATS_TEST_TMPDIR/gh.log"
  printf '#!/bin/sh\necho "$*" >> "$GH_LOG"\nexit 9\n' > "$STUB_DIR/gh"; chmod +x "$STUB_DIR/gh"
  export PATH="$STUB_DIR:$PATH"

  # Dev's server: a real HTTP listener answering the health path.
  export ARB_DEV_PORT; ARB_DEV_PORT="$(free_port)"
  DEV_LOG="$BATS_TEST_TMPDIR/dev.log"; : > "$DEV_LOG"
  serve_health "$ARB_DEV_PORT" "$DEV_LOG"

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

  # The stub dry run records its arguments, its environment, its parent, what
  # its descriptors 9 and 7 are and whether either lock could be taken, and
  # the markers; then it does what the test asks (PROMOTE_DO) and exits
  # PROMOTE_RC.
  export PROMOTE_REC="$BATS_TEST_TMPDIR/promote.rec"
  cat > "$STUB_DIR/promote" <<'STUB'
#!/bin/bash
{
  echo "args: $*"
  echo "env: ARB_DEV_ROOT=$ARB_DEV_ROOT PORT=$PORT HOLD_FLAG=$HOLD_FLAG"
  echo "ppid: $PPID"
  echo "fd9: $(readlink /proc/$$/fd/9)"
  echo "fd7: $(readlink /proc/$$/fd/7)"
  if flock -n "$ARB_DEV_ROOT/.arbdev.lock" true; then echo "root lock: free"; else echo "root lock: held"; fi
  if flock -n "$ARB_DEV_CONTAINER_LOCK" true; then echo "container lock: free"; else echo "container lock: held"; fi
  echo "marker: $(cat "$ARB_DEV_ROOT/maintenance" 2>/dev/null)"
  echo "hold: $(cat "${ARB_DEV_CONTAINER_LOCK%.lock}.hold" 2>/dev/null)"
} >> "$PROMOTE_REC"
eval "${PROMOTE_DO:-}"
exit "${PROMOTE_RC:-0}"
STUB
  chmod +x "$STUB_DIR/promote"
  export ARB_DEV_PROMOTE="$STUB_DIR/promote"
}

teardown() {
  local f
  chmod -R u+rwx "$BATS_TEST_TMPDIR/root/home" 2>/dev/null
  for f in "$BATS_TEST_TMPDIR"/*.pid; do [ -f "$f" ] && kill "$(cat "$f")" 2>/dev/null; done
  true
}

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }

# serve_health <port> <log> [name]: a real HTTP server that answers 200 to
# GET /api/v1/health and logs each request line; pid in <name>.pid.
serve_health() {
  local name="${3:-dev}"
  python3 -c '
import http.server, sys
log = open(sys.argv[2], "a", buffering=1)
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def handle_one_request(self):
        super().handle_one_request()
    def do_GET(self):
        log.write("GET " + self.path + "\n")
        self.send_response(200 if self.path == "/api/v1/health" else 404); self.end_headers()
    def do_POST(self): log.write("POST " + self.path + "\n"); self.send_response(500); self.end_headers()
s = http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), H)
print("ready", flush=True); s.serve_forever()
' "$1" "$2" > "$BATS_TEST_TMPDIR/$name.out" 2>&1 &
  echo $! > "$BATS_TEST_TMPDIR/$name.pid"
  for _ in $(seq 50); do grep -q ready "$BATS_TEST_TMPDIR/$name.out" 2>/dev/null && return 0; sleep 0.1; done
  return 1
}

# listener <port> <log>: a real TCP listener (a stand-in) that logs each
# connection and the first line it receives; pid in standin.pid.
listener() {
  python3 -c '
import socket, sys
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1]))); s.listen(8)
log = open(sys.argv[2], "a", buffering=1)
print("ready", flush=True)
while True:
    c, _ = s.accept(); log.write("connect\n"); c.settimeout(2)
    try: log.write("line " + c.recv(4096).split(b"\r\n")[0].decode() + "\n")
    except Exception: pass
    c.close()
' "$1" "$2" > "$BATS_TEST_TMPDIR/standin.out" 2>&1 &
  echo $! > "$BATS_TEST_TMPDIR/standin.pid"
  for _ in $(seq 50); do grep -q ready "$BATS_TEST_TMPDIR/standin.out" 2>/dev/null && return 0; sleep 0.1; done
  return 1
}

# fake_server <exe>: the container's init (100) has one `arbitron serve` (101)
# running <exe>, in the host's network namespace, owning the listener on dev's
# port. The host's own table ($PROC/net) starts with nothing listening.
TCP_HDR='  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode'
listen_line() {
  printf '   0: %s:%s %s:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 %s 1 0 100 0 0 10 0\n' \
    "$1" "$(printf '%04X' "${3:-$ARB_DEV_PORT}")" "$(printf '0%.0s' $(seq ${#1}))" "$2"
}
fake_server() {
  local p="$ARB_DEV_PROC"
  rm -rf "$p"; mkdir -p "$p/100/task/100" "$p/101/fd" "$p/101/net" "$p/101/ns" "$p/self/ns" "$p/net"
  echo "101 " > "$p/100/task/100/children"
  printf '/opt/arbitron/builds/current/arbitron\0serve\0' > "$p/101/cmdline"
  ln -s "$1" "$p/101/exe"
  # The server's own view: its home is this root's home.
  mkdir -p "$p/101/root/home"; ln -s "$ARB_DEV_ROOT/home" "$p/101/root/home/arbitron"
  ln -s 'socket:[55555]' "$p/101/fd/7"
  ln -s 'net:[4026531840]' "$p/self/ns/net"; ln -s 'net:[4026531840]' "$p/101/ns/net"
  printf '%s\n' "$TCP_HDR" > "$p/101/net/tcp6"
  { printf '%s\n' "$TCP_HDR"; listen_line 00000000 55555; } > "$p/101/net/tcp"
  printf '%s\n' "$TCP_HDR" > "$p/net/tcp"; printf '%s\n' "$TCP_HDR" > "$p/net/tcp6"
}

rec() { sed -n "s/^$1: //p" "$PROMOTE_REC"; }
health_requests() { grep -c '^GET /api/v1/health$' "$DEV_LOG" || true; }

# --- rehearse --approve ------------------------------------------------------------

@test "rehearse refuses when a dev marker exists" {
  printf 'held by hand\n' > "$M"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"maintenance exists: dev is already held"* ]]
  [ "$(cat "$M")" = "held by hand" ]
  [ ! -e "$PROMOTE_REC" ]; [ ! -e "$H" ]
}

@test "rehearse refuses while another root's rehearsal holds the shared container" {
  printf '{"rehearsal":"other","root":"/elsewhere"}\n' > "$H"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"held by rehearsal other of root /elsewhere"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses a malformed approval or a missing one, touching nothing" {
  run "$SCRIPT" rehearse --approve ABC
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
  run "$SCRIPT" rehearse
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
  [ ! -e "$M" ]; [ ! -e "$H" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses unless the current build is the active one" {
  rm "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the active build"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses a staged binary that is a link" {
  mv "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$BATS_TEST_TMPDIR/real"
  ln -s "$BATS_TEST_TMPDIR/real" "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"without links"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "the dry run inherits dev's lock and the container lock on 9 and 7, and both are held" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  [ "$(rec fd9)" = "$ARB_DEV_ROOT/.arbdev.lock" ]
  [ "$(rec fd7)" = "$ARB_DEV_CONTAINER_LOCK" ]
  [ "$(rec 'root lock')" = held ]; [ "$(rec 'container lock')" = held ]
}

@test "the dry run gets the rehearsal id, the approval, dev's root, port and flag, and runs in the foreground" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  id="$(jq -r .rehearsal <<< "$(rec marker)")"
  [[ "$id" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]
  [ "$(rec args)" = "dry-run --target dev --rehearsal $id --approve $APPROVE --foreground" ]
  [ "$(rec env)" = "ARB_DEV_ROOT=$ARB_DEV_ROOT PORT=$ARB_DEV_PORT HOLD_FLAG=/home/arbitron/.arbitron/server-hold" ]
}

@test "both markers name the rehearsal, this root, the build, its digest, the activation and the wrapper (the dry run's parent)" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  for k in marker hold; do
    jq -e --arg sha "$SHA" --arg dg "$DIGEST" --arg a "$ACT" --arg root "$ARB_DEV_ROOT" --argjson pp "$(rec ppid)" \
      '.sha == $sha and .digest == $dg and .activation == $a and .root == $root and .wrapper_pid == $pp
       and (.started_at | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}Z$"))' <<< "$(rec "$k")"
  done
  [ "$(rec marker)" = "$(rec hold)" ]
}

@test "a passing dry run clears both markers, and rehearse sends dev no request" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]; [ ! -e "$M" ]; [ ! -e "$H" ]
  [ ! -s "$DEV_LOG" ]
}

@test "a failure leaving the container stopped keeps both markers, so pull and canary do nothing, here or from another root" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"--recover"* ]]
  [ -e "$M" ]; [ -e "$H" ]
  : > "$DOCKER_LOG"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]; [[ "$output" == *"maintenance exists; skipping"* ]]
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]; [[ "$output" == *"skipping"* ]]
  ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root-b" run "$SCRIPT" pull
  [ "$status" -eq 0 ]; [[ "$output" == *"held by rehearsal"*"skipping"* ]]
  ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root-b" run "$SCRIPT" deploy "$SHA"
  [ "$status" -ne 0 ]; [[ "$output" == *"held by rehearsal"* ]]
  [ ! -e "$GH_LOG" ]
  [ "$(grep -cE ' (up|restart) ' "$DOCKER_LOG" || true)" = 0 ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA" ]
}

@test "a failure leaving the server flag keeps the markers" {
  PROMOTE_RC=3 PROMOTE_DO='printf x > "$ARB_DEV_ROOT/home/.arbitron/server-hold"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]; [ -e "$H" ]
}

@test "a failure leaving another build serving, another build current, no listener, or another root's home keeps the markers" {
  o="$BATS_TEST_TMPDIR/other"; printf 'other\n' > "$o"
  PROMOTE_RC=3 PROMOTE_DO="ln -sfn '$o' '$ARB_DEV_PROC/101/exe'" run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
  rm -f "$M" "$H"; fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$ARB_DEV_ROOT/builds/active.json"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
  rm -f "$M" "$H"; jq -n --arg sha "$SHA" --arg b "$(sha256sum < "$ARB_DEV_ROOT/builds/$SHA/BUILD.json" | cut -d' ' -f1)" --arg a "$ACT" \
    '{sha: $sha, build: $b, activation: $a}' > "$ARB_DEV_ROOT/builds/active.json"
  # The server runs but has not bound dev's port.
  PROMOTE_RC=3 PROMOTE_DO="rm -f '$ARB_DEV_PROC/101/fd/7'" run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
  rm -f "$M" "$H"; fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  STUB_HOME=/elsewhere/home PROMOTE_RC=3 run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
}

@test "a failure with the expected build serving and no flag clears both markers, and still fails" {
  PROMOTE_RC=3 run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"failed"* ]]
  [ ! -e "$M" ]; [ ! -e "$H" ]
  [ -e "$PROMOTE_REC" ]
}

@test "a marker replaced during the dry run is left alone, and so is the hold" {
  PROMOTE_DO='printf "{\"rehearsal\":\"someone-else\"}" > "$ARB_DEV_ROOT/maintenance"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer the ones it made"* ]]
  [ "$(jq -r .rehearsal "$M")" = someone-else ]; [ -e "$H" ]
}

@test "a hold rewritten during the dry run (same name, new bytes) is left alone" {
  PROMOTE_DO='jq -c ".x = 1" "${ARB_DEV_CONTAINER_LOCK%.lock}.hold" > /tmp/h.$$ && cat /tmp/h.$$ > "${ARB_DEV_CONTAINER_LOCK%.lock}.hold"; rm -f /tmp/h.$$' \
    run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer the ones it made"* ]]
  [ -e "$M" ]; [ "$(jq -r .x "$H")" = 1 ]
}

@test "maintenance on keeps a rehearsal's marker byte for byte, and off will not clear it" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ -e "$M" ]; before="$(cat "$M")"
  run "$SCRIPT" maintenance on
  [ "$status" -eq 0 ]; [[ "$output" == *"left as it is"* ]]
  [ "$(cat "$M")" = "$before" ]
  run "$SCRIPT" maintenance off
  [ "$status" -ne 0 ]; [[ "$output" == *"--recover"* ]]
  [ "$(cat "$M")" = "$before" ]
}

@test "a marker that appears just before ours is linked in is not replaced" {
  # mktemp (the step before each link) lets another holder in.
  printf '#!/bin/bash\ncase "$*" in *.maintenance.*) printf "raced\\n" > "$ARB_DEV_ROOT/maintenance" ;; esac\nexec /usr/bin/mktemp "$@"\n' > "$STUB_DIR/mktemp"
  chmod +x "$STUB_DIR/mktemp"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"appeared"* ]]
  [ "$(cat "$M")" = raced ]
  [ ! -e "$H" ]                          # the hold it took is given back
  [ ! -e "$PROMOTE_REC" ]
  [ -z "$(ls -A "$ARB_DEV_ROOT" | grep '^\.maintenance\.')" ]
}

@test "a hold that appears just before ours is linked in is not replaced" {
  printf '#!/bin/bash\ncase "$*" in *.hold.*) printf "raced\\n" > "${ARB_DEV_CONTAINER_LOCK%%.lock}.hold" ;; esac\nexec /usr/bin/mktemp "$@"\n' > "$STUB_DIR/mktemp"
  chmod +x "$STUB_DIR/mktemp"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"appeared"* ]]
  [ "$(cat "$H")" = raced ]; [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

# --- rehearse --recover ----------------------------------------------------------

ID=0a1b2c3d-0000-4000-8000-123456789abc
# held <id>: dev left behind by a failed rehearsal <id> of this root: both
# markers, and the container stopped.
held() {
  jq -nc --arg id "$1" --arg sha "$SHA" --arg dg "$DIGEST" --arg a "$ACT" --arg root "$ARB_DEV_ROOT" \
    '{rehearsal: $id, root: $root, started_at: "2026-12-09T00:00:00Z", sha: $sha, digest: $dg, activation: $a, wrapper_pid: 1}' > "$M"
  cp "$M" "$H"
  rm -f "$DOCKER_PS_ID"
}
# flag_by <id>: the server flag rehearsal <id> wrote, and its journal entry.
flag_by() {
  printf '{"by":"promote-prod.sh","promotion_id":"%s"}' "$1" > "$FLAG"
  mkdir -p "$ARB_DEV_ROOT/rehearsals/$1"
  jq -n --arg dg "$(sha256sum < "$FLAG" | cut -d' ' -f1)" --arg p "$FLAG" '{flag: {path: $p, digest: $dg, created: true}}' \
    > "$ARB_DEV_ROOT/rehearsals/$1/state.json"
}
started() { cat "$DOCKER_LOG" 2>/dev/null | grep -c ' up -d arbitron' || true; }
# up_runs: `compose up` starts the container (its server then runs).
up_runs() { printf '%s\n' 'case " $* " in *" up "*) echo abc123 > "$DOCKER_PS_ID" ;; esac' >> "$STUB_DIR/docker.hook"; }

@test "recover with another id is refused" {
  held "$ID"; up_runs
  run "$SCRIPT" rehearse --recover 99999999-0000-4000-8000-000000000000
  [ "$status" -ne 0 ]; [[ "$output" == *"does not name rehearsal"* ]]
  [ -e "$M" ]; [ "$(started)" = 0 ]
}

@test "recover refuses when the container hold is missing, another rehearsal's, or another root's" {
  held "$ID"; up_runs
  rm "$H"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not name rehearsal $ID of this root"* ]]
  jq -c '.rehearsal = "x"' "$M" > "$H"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"of this root"* ]]
  jq -c '.root = "/elsewhere"' "$M" > "$H"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"of this root"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "recover refuses a malformed id" {
  held "$ID"
  run "$SCRIPT" rehearse --recover '../x'
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
}

@test "recover after a stopped container restarts the expected build, checks health only at dev's verified port, and clears both markers" {
  held "$ID"; up_runs
  ln -sfn "$(printf 'd%.0s' {1..40})" "$ARB_DEV_ROOT/builds/current"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]
  [ "$(started)" = 1 ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA" ]
  [ ! -e "$M" ]; [ ! -e "$H" ]
  [ "$(health_requests)" -ge 1 ]
  [ "$(grep -cv '^GET /api/v1/health$' "$DEV_LOG" || true)" = 0 ]
}

@test "recover with the container running starts nothing and clears both markers" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]; [ "$(started)" = 0 ]; [ ! -e "$M" ]; [ ! -e "$H" ]
}

@test "recover keeps the markers when the server does not answer its health check" {
  held "$ID"; up_runs
  kill "$(cat "$BATS_TEST_TMPDIR/dev.pid")"; rm "$BATS_TEST_TMPDIR/dev.pid"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"did not become healthy"* ]]; [ -e "$M" ]; [ -e "$H" ]
}

@test "recover waits, without traffic, for the server to bind before its first health request" {
  held "$ID"; up_runs
  # The server binds a second after the container starts.
  rm "$ARB_DEV_PROC/101/fd/7"
  printf 'case " $* " in *" up "*) ( sleep 1; echo BOUND >> "%s"; ln -s "socket:[55555]" "%s/101/fd/7" ) & ;; esac\n' "$DEV_LOG" "$ARB_DEV_PROC" >> "$STUB_DIR/docker.hook"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]; [ ! -e "$M" ]
  [ "$(head -1 "$DEV_LOG")" = BOUND ]          # no request before the server bound
}

@test "recover removes the flag its rehearsal wrote, unchanged, and clears the markers" {
  held "$ID"; up_runs; flag_by "$ID"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]; [ ! -e "$FLAG" ]; [ ! -e "$M" ]; [ ! -e "$H" ]
}

@test "recover leaves a flag it did not write and keeps the markers" {
  held "$ID"; up_runs
  flag_by 99999999-0000-4000-8000-000000000000
  mkdir -p "$ARB_DEV_ROOT/rehearsals/$ID"; cp "$ARB_DEV_ROOT/rehearsals/99999999-0000-4000-8000-000000000000/state.json" "$ARB_DEV_ROOT/rehearsals/$ID/"
  before="$(cat "$FLAG")"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]
  [ "$(cat "$FLAG")" = "$before" ]; [ -e "$M" ]; [ -e "$H" ]
}

@test "recover leaves its own flag when its bytes changed, no journal records it, or it is a link" {
  held "$ID"; up_runs; flag_by "$ID"
  printf '{"by":"promote-prod.sh","promotion_id":"%s","x":1}' "$ID" > "$FLAG"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -e "$FLAG" ]; [ -e "$M" ]
  flag_by "$ID"; rm "$ARB_DEV_ROOT/rehearsals/$ID/state.json"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -e "$FLAG" ]; [ -e "$M" ]
  flag_by "$ID"; mv "$FLAG" "$BATS_TEST_TMPDIR/copy"; ln -s "$BATS_TEST_TMPDIR/copy" "$FLAG"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -L "$FLAG" ]; [ -e "$BATS_TEST_TMPDIR/copy" ]; [ -e "$M" ]
}

@test "recover leaves a flag replaced after it was read (another file at the path)" {
  held "$ID"; up_runs; flag_by "$ID"
  # stat is the last look before the unlink: the flag is swapped for a copy
  # with the same bytes first.
  printf '#!/bin/bash\ncase "$*" in "-c %%d:%%i:%%s:%%Z.%%z -- "*server-hold) cp "%s" "%s.n"; mv -f "%s.n" "%s" ;; esac\nexec /usr/bin/stat "$@"\n' "$FLAG" "$FLAG" "$FLAG" "$FLAG" > "$STUB_DIR/stat"
  chmod +x "$STUB_DIR/stat"
  run "$SCRIPT" rehearse --recover "$ID"
  rm -f "$STUB_DIR/stat"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]; [ -e "$FLAG" ]; [ -e "$M" ]
}

@test "recover refuses a staged binary that does not hash to the marker's digest, before starting anything or sending anything" {
  held "$ID"; up_runs
  printf '#!/bin/sh\necho changed\n' > "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"hashing to the marker's digest"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]; [ ! -s "$DEV_LOG" ]
}

@test "recover refuses a staged binary that is a link, even to the marker's bytes" {
  held "$ID"; up_runs
  mv "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$BATS_TEST_TMPDIR/real"
  ln -s "$BATS_TEST_TMPDIR/real" "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not a regular file"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "with the container running a restaged build of the same sha, recover sends nothing and leaves the flag" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"; flag_by "$ID"
  printf '#!/bin/sh\necho restaged\n' > "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"hashing to the marker's digest"* ]]
  [ ! -s "$DEV_LOG" ]; [ -e "$FLAG" ]; [ -e "$M" ]
}

@test "recover keeps the markers when the restarted server is not the expected build, and sends it nothing" {
  held "$ID"; up_runs
  o="$BATS_TEST_TMPDIR/other"; printf 'other\n' > "$o"; ln -sfn "$o" "$ARB_DEV_PROC/101/exe"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not build $SHA's"* ]]; [ -e "$M" ]
  [ ! -s "$DEV_LOG" ]
}

@test "recover keeps the markers when the build is no longer the active one" {
  held "$ID"; up_runs
  rm "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"--force-maintenance"* ]]; [ -e "$M" ]
}

@test "recover keeps the markers when the container mounts another root's home" {
  held "$ID"; up_runs
  STUB_HOME=/elsewhere/home run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not run from this root's builds and home"* ]]; [ -e "$M" ]; [ -e "$H" ]
  [ ! -s "$DEV_LOG" ]
}

@test "recover refuses a marker without a well-formed build and digest" {
  held "$ID"; up_runs
  jq -c '.sha = "../../etc"' "$M" > "$M.t" && mv "$M.t" "$M"; cp "$M" "$H"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not record a build and digest"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "recover with either host socket table unreadable starts nothing" {
  held "$ID"; up_runs
  rm "$ARB_DEV_PROC/net/tcp6"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"tcp6 is unreadable"* ]]
  printf '%s\n' "$TCP_HDR" > "$ARB_DEV_PROC/net/tcp6"; rm "$ARB_DEV_PROC/net/tcp"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"tcp is unreadable"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "recover starts nothing while something listens on Docker's healthcheck port" {
  held "$ID"; up_runs
  { printf '%s\n' "$TCP_HDR"; listen_line 0100007F 77777 9090; } > "$ARB_DEV_PROC/net/tcp"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"port 9090, where Docker's healthcheck probes"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "recover with a stand-in on dev's port before it starts: zero connections, nothing started" {
  port="$(free_port)"; export ARB_DEV_PORT="$port"
  fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  rm -rf "$ARB_DEV_PROC/net"; ln -s /proc/net "$ARB_DEV_PROC/net"    # the host's real table
  log="$BATS_TEST_TMPDIR/standin.log"; : > "$log"
  listener "$port" "$log"
  held "$ID"; up_runs
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"listens on dev's port $port"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
  [ ! -s "$log" ]
}

@test "recover with a stand-in that binds after the port check: no request reaches it, and recovery refuses" {
  port="$(free_port)"; export ARB_DEV_PORT="$port"
  fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  log="$BATS_TEST_TMPDIR/standin.log"; : > "$log"
  held "$ID"; up_runs
  # The stand-in binds as the container starts, so the server cannot; the
  # server's view of the table is the host's real one.
  export -f listener; export BATS_TEST_TMPDIR
  printf 'case " $* " in *" up "*) listener %s %s ;; esac\n' "$port" "$log" >> "$STUB_DIR/docker.hook"
  rm -rf "$ARB_DEV_PROC/101/net"; ln -s /proc/net "$ARB_DEV_PROC/101/net"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"not held (only) by the dev container"* ]]
  [ -e "$M" ]
  kill -0 "$(cat "$BATS_TEST_TMPDIR/standin.pid")"    # the stand-in really holds the port
  [ ! -s "$log" ]
}

@test "nothing here ever uses ARB_DEV_HEALTH_URL" {
  held "$ID"; up_runs
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]
  ARB_DEV_HEALTH_URL="http://127.0.0.1:1/never" run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  held "$ID"; up_runs
  ARB_DEV_HEALTH_URL="http://127.0.0.1:1/never" run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]
}

@test "a socket-table read error is never taken as a free port" {
  held "$ID"; up_runs
  printf '#!/bin/bash\ncase "$*" in *net/tcp*) exit 2 ;; esac\nexec /usr/bin/awk "$@"\n' > "$STUB_DIR/awk"; chmod +x "$STUB_DIR/awk"
  run "$SCRIPT" rehearse --recover "$ID"
  rm -f "$STUB_DIR/awk"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot read the host's socket tables"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]
}

@test "a build restaged as the container starts is refused before any request (bytes under builds/ change only under the dev lock)" {
  held "$ID"; up_runs
  # The staged bytes change and the server runs the new ones: it matches
  # what is staged now, but not the rehearsal's digest.
  printf 'case " $* " in *" up "*) printf "#!/bin/sh\\necho new\\n" > "%s" ;; esac\n' "$ARB_DEV_ROOT/builds/$SHA/arbitron" >> "$STUB_DIR/docker.hook"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not hash to the rehearsal's digest"* ]]
  [ ! -s "$DEV_LOG" ]; [ -e "$M" ]
}

@test "a marker rewritten during recovery is left as it is" {
  held "$ID"; up_runs
  printf 'case " $* " in *" up "*) jq -c ".note = 1" "%s" > "%s.n" && cat "%s.n" > "%s" ;; esac\n' "$M" "$M" "$M" "$M" >> "$STUB_DIR/docker.hook"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"maintenance changed; left as it is"* ]]
  [ "$(jq -r .note "$M")" = 1 ]
}

@test "a flag that is a FIFO is refused without blocking" {
  held "$ID"; up_runs; flag_by "$ID"
  rm "$FLAG"; mkfifo "$FLAG"
  run timeout 30 "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [ "$status" -ne 124 ]; [[ "$output" == *"not this rehearsal's"* ]]
  [ -p "$FLAG" ]; [ -e "$M" ]
}

# --- review round 2 ---------------------------------------------------------------

@test "recover leaves a flag rewritten in place after it was read" {
  held "$ID"; up_runs; flag_by "$ID"
  # The last look at the path finds the same inode with new bytes.
  printf '#!/bin/bash\ncase "$*" in "-c %%d:%%i:%%s:%%Z.%%z -- "*server-hold) sleep 1.1; printf "{\\"promotion_id\\":\\"operator\\"}" > "%s" ;; esac\nexec /usr/bin/stat "$@"\n' "$FLAG" > "$STUB_DIR/stat"
  chmod +x "$STUB_DIR/stat"
  run "$SCRIPT" rehearse --recover "$ID"
  rm -f "$STUB_DIR/stat"
  [ "$status" -ne 0 ]; [[ "$output" == *"not this rehearsal's"* ]]
  [ "$(jq -r .promotion_id "$FLAG")" = operator ]; [ -e "$H" ]
}

@test "recover refuses markers that disagree, before starting anything" {
  held "$ID"; up_runs
  other="$(printf 'e%.0s' {1..40})"; mkdir -p "$ARB_DEV_ROOT/builds/$other"; cp "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$ARB_DEV_ROOT/builds/$other/"
  jq -c --arg o "$other" '.sha = $o' "$H" > "$M"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"disagree"* ]]
  [ "$(started)" = 0 ]; [ -e "$M" ]; [ -e "$H" ]
}

@test "recover finishes from the container hold alone (an interrupted wrapper or recovery)" {
  held "$ID"; up_runs; rm "$M"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]; [ ! -e "$H" ]; [ ! -e "$M" ]
  # and a sole hold still fences pull here
  held "$ID"; rm "$M"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]; [[ "$output" == *"held by rehearsal $ID"*"skipping"* ]]
}

@test "a marker replaced just after it is published is never adopted" {
  # ln publishes the marker, then another holder replaces it.
  printf '#!/bin/bash\n/usr/bin/ln "$@" || exit $?\ncase "${!#}" in */maintenance) rm -f "${!#}"; printf "{\\"rehearsal\\":\\"other\\"}\\n" > "${!#}" ;; esac\n' > "$STUB_DIR/ln"
  chmod +x "$STUB_DIR/ln"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  rm -f "$STUB_DIR/ln"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer the ones it made"* ]]
  [ "$(jq -r .rehearsal "$M")" = other ]
}

@test "health requests never go through a proxy or a curl config" {
  held "$ID"; up_runs
  pport="$(free_port)"; plog="$BATS_TEST_TMPDIR/proxy.log"; : > "$plog"
  serve_health "$pport" "$plog" proxy
  # A config file that sends every connection elsewhere, read unless -q.
  mkdir -p "$BATS_TEST_TMPDIR/curlhome"
  printf 'connect-to = "::127.0.0.1:%s"\n' "$pport" > "$BATS_TEST_TMPDIR/curlhome/.curlrc"
  http_proxy="http://127.0.0.1:$pport" HTTP_PROXY="http://127.0.0.1:$pport" no_proxy= NO_PROXY= \
    CURL_HOME="$BATS_TEST_TMPDIR/curlhome" HOME="$BATS_TEST_TMPDIR/curlhome" \
    run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]
  [ ! -s "$plog" ]; [ "$(health_requests)" -ge 1 ]
}

@test "a flag lookup that fails counts as held: the wrapper keeps its markers, recovery refuses" {
  PROMOTE_RC=3 PROMOTE_DO='chmod a-x "$ARB_DEV_ROOT/home/.arbitron"' run "$SCRIPT" rehearse --approve "$APPROVE"
  chmod u+x "$ARB_DEV_ROOT/home/.arbitron"
  [ "$status" -ne 0 ]; [ -e "$M" ]; [ -e "$H" ]
  rm -f "$M" "$H"; held "$ID"; echo abc123 > "$DOCKER_PS_ID"
  printf 'case " $* " in *" ps -q "*) chmod a-x "%s" ;; esac\n' "$ARB_DEV_ROOT/home/.arbitron" >> "$STUB_DIR/docker.hook"
  run "$SCRIPT" rehearse --recover "$ID"
  chmod u+x "$ARB_DEV_ROOT/home/.arbitron"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot look up the server flag"* ]]; [ -e "$H" ]
}

@test "recover of a stopped container checks dev's hold-flag config first" {
  held "$ID"; up_runs
  sed -i '/holdflagpath/d' "$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"holdflagpath"* ]]
  [ "$(started)" = 0 ]; [ -e "$H" ]
}

@test "rehearse refuses while the installed timers run for another root, and runs when they are this root's" {
  for n in pull canary; do
    printf '[Service]\nEnvironment="ARB_DEV_ROOT=/elsewhere"\nExecStart="/x/arbdev.sh" %s\n' "$n" > "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-$n.service"
  done
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"runs for another root"* ]]
  [ ! -e "$M" ]; [ ! -e "$H" ]; [ ! -e "$PROMOTE_REC" ]
  for n in pull canary; do
    printf '[Service]\nEnvironment="ARB_DEV_ROOT=%s"\nExecStart="%s" %s\n' "$ARB_DEV_ROOT" "$SCRIPT" "$n" > "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-$n.service"
  done
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
}

@test "a decoy health URL on a real port is never asked" {
  dport="$(free_port)"; dlog="$BATS_TEST_TMPDIR/decoy.log"; : > "$dlog"
  serve_health "$dport" "$dlog" decoy
  export ARB_DEV_HEALTH_URL="http://127.0.0.1:$dport/api/v1/health"
  held "$ID"; up_runs
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -eq 0 ]
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  [ ! -s "$dlog" ]
}

# swap_server: a second `arbitron serve` (102) with the same binary that has
# not bound dev's port; `swap` makes it the container's server.
swap_server() {
  local p="$ARB_DEV_PROC"
  mkdir -p "$p/102/fd" "$p/102/ns"
  printf '/opt/arbitron/builds/current/arbitron\0serve\0' > "$p/102/cmdline"
  ln -sfn "$ARB_DEV_ROOT/builds/$SHA/arbitron" "$p/102/exe"
  ln -sfn 'net:[4026531840]' "$p/102/ns/net"; cp -r "$p/101/net" "$p/102/net"
  mkdir -p "$p/102/root/home"; ln -sfn "$ARB_DEV_ROOT/home" "$p/102/root/home/arbitron"
}

@test "a server that changes between its checks gets no request" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"; swap_server
  # The container's second server lookup finds the new process.
  printf 'case "$*" in *State.Pid*) n=$(( $(cat "%s/pidcalls" 2>/dev/null || echo 0) + 1 )); echo $n > "%s/pidcalls"; [ $n -ge 2 ] && echo "102 " > "%s/100/task/100/children" ;; esac\n' \
    "$BATS_TEST_TMPDIR" "$BATS_TEST_TMPDIR" "$ARB_DEV_PROC" >> "$STUB_DIR/docker.hook"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [ -e "$H" ]
  [ ! -s "$DEV_LOG" ]
}

@test "a server that changes during the health request is not credited" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"; swap_server
  # curl gets its answer from the verified server, which is then replaced.
  printf '#!/bin/bash\n/usr/bin/curl "$@"; rc=$?\necho "102 " > "%s/100/task/100/children"\nexit $rc\n' "$ARB_DEV_PROC" > "$STUB_DIR/curl"
  chmod +x "$STUB_DIR/curl"
  run "$SCRIPT" rehearse --recover "$ID"
  rm -f "$STUB_DIR/curl"
  # Refused at the health wait itself, not later at the clean check.
  [ "$status" -ne 0 ]; [[ "$output" == *"not held (only) by the dev container"* ]]; [ -e "$H" ]
}

# --- review round 3 ---------------------------------------------------------------

@test "a server whose flag directory is another one than this root's (a replaced home) gets no request" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"
  # The running server still has the old home; the path now names a copy.
  old="$BATS_TEST_TMPDIR/old-home"; cp -a "$ARB_DEV_ROOT/home" "$old"
  ln -sfn "$old" "$ARB_DEV_PROC/101/root/home/arbitron"
  printf '{"promotion_id":"%s"}' "$ID" > "$old/.arbitron/server-hold"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"sees another directory"* ]]
  [ -e "$H" ]; [ ! -s "$DEV_LOG" ]
}

@test "markers that differ only in a trailing newline disagree" {
  held "$ID"; up_runs
  printf '\n' >> "$M"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"disagree"* ]]
  [ "$(started)" = 0 ]
}

@test "rehearse refuses while this root's timers run tooling that does not honour the container hold" {
  legacy="$BATS_TEST_TMPDIR/legacy/arbdev.sh"; mkdir -p "${legacy%/*}"
  sed '/^held_reason()/,/^}/d' "$SCRIPT" > "$legacy"
  for n in pull canary; do
    printf '[Service]\nEnvironment="ARB_DEV_ROOT=%s"\nExecStart="%s" %s\n' "$ARB_DEV_ROOT" "$legacy" "$n" > "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-$n.service"
  done
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not honour a rehearsal's container hold"* ]]
  [ ! -e "$M" ]; [ ! -e "$H" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "a hold replaced while it is read is refused before anything starts" {
  held "$ID"; up_runs
  # cp copies the hold, then another holder replaces it (a new file).
  printf '#!/bin/bash\n/usr/bin/cp "$@" || exit $?\ncase "$*" in *container.hold*) rm -f "%s"; printf "{\\"rehearsal\\":\\"%s\\",\\"root\\":\\"%s\\",\\"note\\":1}\\n" > "%s" ;; esac\n' "$H" "$ID" "$ARB_DEV_ROOT" "$H" > "$STUB_DIR/cp"
  chmod +x "$STUB_DIR/cp"
  run "$SCRIPT" rehearse --recover "$ID"
  rm -f "$STUB_DIR/cp"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not name rehearsal $ID of this root"* ]]
  [ "$(started)" = 0 ]; [ "$(jq -r .note "$H")" = 1 ]
}

@test "the timer check reads unit paths through systemd quoting (a root with % in its name)" {
  odd="$BATS_TEST_TMPDIR/r%oot x"; mkdir -p "$odd"; cp "$SCRIPT" "$odd/arbdev.sh"
  q="${odd//%/%%}"
  for n in pull canary; do
    printf '[Service]\nEnvironment="ARB_DEV_ROOT=%s"\nExecStart="%s/arbdev.sh" %s\n' "$ARB_DEV_ROOT" "$q" "$n" > "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-$n.service"
  done
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
}

# --- review round 4 ---------------------------------------------------------------

this_root_units() {
  for n in pull canary; do
    printf '[Service]\nEnvironment="ARB_DEV_ROOT=%s"\nExecStart="%s" %s\n' "$ARB_DEV_ROOT" "$SCRIPT" "$n" > "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-$n.service"
  done
}

@test "rehearse refuses timer units with a drop-in, as systemd reports it or as a directory beside them" {
  this_root_units
  STUB_DROPINS=/etc/systemd/system/arbitron-dev-pull.service.d/pin.conf run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"has a drop-in"* ]]; [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
  mkdir -p "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service.d"; : > "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service.d/pin.conf"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"has a drop-in"* ]]; [ ! -e "$M" ]
}

@test "rehearse refuses when systemd cannot report the drop-ins" {
  this_root_units
  printf '#!/bin/sh\nexit 1\n' > "$STUB_DIR/sdshow"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot read"*"drop-ins"* ]]; [ ! -e "$M" ]
}

@test "a linked .arbitron (or home) is never trusted: no request, the hold kept" {
  held "$ID"; echo abc123 > "$DOCKER_PS_ID"
  mv "$ARB_DEV_ROOT/home/.arbitron" "$BATS_TEST_TMPDIR/state"; ln -s "$BATS_TEST_TMPDIR/state" "$ARB_DEV_ROOT/home/.arbitron"
  run "$SCRIPT" rehearse --recover "$ID"
  [ "$status" -ne 0 ]; [[ "$output" == *"sees another directory"* ]]
  [ -e "$H" ]; [ ! -s "$DEV_LOG" ]
}

@test "a refused recovery leaves no snapshot files behind" {
  held "$ID"
  export TMPDIR="$BATS_TEST_TMPDIR/owner's tmp"; mkdir -p "$TMPDIR"
  run "$SCRIPT" rehearse --recover 99999999-0000-4000-8000-000000000000
  [ "$status" -ne 0 ]
  [ -z "$(ls -A "$TMPDIR")" ]
}

@test "a dry run killed after promote-prod.sh made its flag is recovered: recover finds the journal promote-prod.sh wrote" {
  # The child is the real promote-prod.sh's flag_create, in the journal
  # dry-run uses, then the child dies with the container stopped.
  export REAL_PROMOTE="$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh" SHA
  PROMOTE_RC=9 PROMOTE_DO='id="$(jq -r .rehearsal "$ARB_DEV_ROOT/maintenance")"
    export PROMOTE_DIR="$ARB_DEV_ROOT/rehearsals/$id"; mkdir -p "$PROMOTE_DIR"
    PROMOTE_SOURCE_ONLY=1 . "$REAL_PROMOTE"
    flag_create "$ARB_DEV_ROOT/home/.arbitron/server-hold" "$id" "$SHA" "dev rehearsal $id"
    rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]; [ -e "$H" ]; [ -e "$FLAG" ]
  id="$(jq -r .rehearsal "$M")"
  [ "$(jq -r .promotion_id "$FLAG")" = "$id" ]
  up_runs
  run "$SCRIPT" rehearse --recover "$id"
  [ "$status" -eq 0 ]; [ ! -e "$FLAG" ]; [ ! -e "$M" ]; [ ! -e "$H" ]
}
