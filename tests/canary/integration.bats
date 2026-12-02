#!/usr/bin/env bats
# Integration test for the canary restart scenario against a real,
# disposable server. Skipped unless ARB_CANARY_INTEGRATION=1 and go is on
# PATH (run it with `make test-canary-integration`).
#
# It builds ./cmd/arbitron into a temp dir, starts a scratch server on a free
# loopback port with its own temp home and database in local auth mode
# (under env -i, so no caller ARBITRON_* variable reaches it), and runs the restart scenario with a restart command that
# SIGKILLs that exact server process and starts a replacement on the same
# database and port. The runner ties both pids to the process listening on
# the port and must see the replacement recover and finish the run.

bats_require_minimum_version 1.5.0

enabled() { [ "${ARB_CANARY_INTEGRATION:-0}" = 1 ] && command -v go >/dev/null; }

setup_file() {
  enabled || return 0
  export SCRATCH="$BATS_FILE_TMPDIR/scratch"
  mkdir -p "$SCRATCH/home/.arbitron/data" "$SCRATCH/home/.arbitron/workspaces" "$SCRATCH/home/.arbitron/logs"
  (cd "$BATS_TEST_DIRNAME/../.." && go build -o "$SCRATCH/arbitron" ./cmd/arbitron)
}

setup() {
  enabled || skip "set ARB_CANARY_INTEGRATION=1 (and have go) to run"
  RUNNER="$BATS_TEST_DIRNAME/../../test/canary/run.sh"
  H="$SCRATCH/home/.arbitron"
  PIDFILE="$SCRATCH/server.pid"
  PORT=""
  for _ in $(seq 50); do
    p=$(( 20000 + RANDOM % 20000 ))
    if [ -z "$(ss -Hltn "sport = :$p")" ]; then PORT="$p"; break; fi
  done
  [ -n "$PORT" ]
  cat > "$H/config.yaml" <<YAML
server:
  host: "127.0.0.1"
  port: $PORT
database:
  path: "$H/data/arbitron.db"
workspace:
  path: "$H/workspaces"
logging:
  level: "info"
  file: "$H/logs/arbitron.log"
auth:
  mode: "local"
samples:
  seed: false
YAML
  mkdir -p "$SCRATCH/tmp"

  # start.sh: start the server detached from this shell (so a SIGKILL leaves
  # no zombie behind) and record its pid. env -i: no ARBITRON_* (or other)
  # variable from the caller can override the scratch config (for example
  # point the database at a real one); only PATH, the scratch HOME and
  # TMPDIR are passed. No connections are created, so no master key.
  cat > "$SCRATCH/start.sh" <<EOF
#!/usr/bin/env bash
rm -f '$PIDFILE'
( env -i PATH='$PATH' HOME='$SCRATCH/home' TMPDIR='$SCRATCH/tmp' \\
  setsid bash -c 'echo \$\$ > "\$1"; exec "\$2" serve --config "\$3"' _ \\
  '$PIDFILE' '$SCRATCH/arbitron' '$H/config.yaml' >> '$SCRATCH/server.out' 2>&1 < /dev/null 3>&- 9>&- & )
for _ in \$(seq 100); do [ -s '$PIDFILE' ] && break; sleep 0.1; done
EOF
  # restart.sh: SIGKILL exactly the running server, start a replacement on
  # the same database and port, and report both pids.
  cat > "$SCRATCH/restart.sh" <<EOF
#!/usr/bin/env bash
set -eu
old="\$(cat '$PIDFILE')"
kill -9 "\$old"
for _ in \$(seq 100); do kill -0 "\$old" 2>/dev/null || break; sleep 0.1; done
'$SCRATCH/start.sh'
echo "ARB_CANARY_OLD_PID=\$old"
echo "ARB_CANARY_NEW_PID=\$(cat '$PIDFILE')"
EOF
  chmod +x "$SCRATCH/start.sh" "$SCRATCH/restart.sh"
  "$SCRATCH/start.sh"
  for _ in $(seq 150); do
    curl -q --noproxy '*' -fsS "http://127.0.0.1:$PORT/api/v1/health" >/dev/null 2>&1 && break
    sleep 0.2
  done
  curl -q --noproxy '*' -fsS "http://127.0.0.1:$PORT/api/v1/health" >/dev/null
  # Before any workflow is uploaded: the recorded pid must be the process
  # listening on the scratch port, so nothing else answers the canary.
  [ -s "$PIDFILE" ]
  ss -Hltnp "sport = :$PORT" | grep -q "pid=$(cat "$PIDFILE"),"
}

teardown() {
  enabled || return 0
  [ -s "$PIDFILE" ] && kill -9 "$(cat "$PIDFILE")" 2>/dev/null || true
  # Steps orphaned by the SIGKILL keep waiting on their gates; stop them.
  pkill -f "$SCRATCH/home" 2>/dev/null || true
}

@test "integration: a SIGKILLed server's replacement recovers the interrupted run" {
  OUT="$BATS_TEST_TMPDIR/result.json"
  CANARY_LOCK_FILE="$BATS_TEST_TMPDIR/canary.lock" CANARY_POLL_INTERVAL=1 CANARY_RESTART_SETTLE_SECONDS=15 \
    run "$RUNNER" --base-url "http://127.0.0.1:$PORT" --only restart \
      --restart-cmd "$SCRATCH/restart.sh" --isolated-server --timeout 120 --out "$OUT"
  echo "$output" >&3
  [ -f "$OUT" ] && cat "$OUT" >&3
  [ "$status" -eq 0 ]
  [ "$(jq -r '.scenarios[0].status' "$OUT")" = pass ]
}
