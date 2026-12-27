#!/usr/bin/env bats
# The port helper of the disposable server (tests/ops/promote-disposable.bash):
# a port below the ephemeral range that no TCP socket holds.

load ../ops/promote-disposable

teardown() { stop_socket_pair; }

# ephemeral_low: the low end of the kernel's ephemeral port range.
ephemeral_low() {
  local lo _rest
  read -r lo _rest < /proc/sys/net/ipv4/ip_local_port_range
  echo "$lo"
}

# local_states <port> <table>...: the state of every row whose local port is <port>.
local_states() {
  local hex
  hex="$(printf '%04X' "$1")"
  shift
  awk -v port="$hex" 'FNR > 1 { split($2, a, ":"); if (a[2] == port) print $4 }' "$@"
}

# start_socket_pair <inet|inet6> <port>: a loopback connection whose client is
# bound to <port>, both ends held open. Returns 1 if the port cannot be bound.
start_socket_pair() {
  local ready="$BATS_TEST_TMPDIR/ready-$1-$2"
  python3 -I -c '
import socket, sys, time
family, host = {"inet": (socket.AF_INET, "127.0.0.1"), "inet6": (socket.AF_INET6, "::1")}[sys.argv[1]]
server = socket.socket(family)
server.bind((host, 0))
server.listen(1)
client = socket.socket(family)
client.bind((host, int(sys.argv[2])))
client.connect((host, server.getsockname()[1]))
peer = server.accept()[0]
open(sys.argv[3], "w").close()
time.sleep(60)
' "$1" "$2" "$ready" 3>&- &
  SOCKET_PID=$!
  for _ in $(seq 100); do
    [ -e "$ready" ] && return 0
    kill -0 "$SOCKET_PID" 2>/dev/null || break
    /bin/sleep 0.1
  done
  stop_socket_pair
  return 1
}

stop_socket_pair() {
  [ -n "${SOCKET_PID:-}" ] || return 0
  kill "$SOCKET_PID" 2>/dev/null || true
  wait "$SOCKET_PID" 2>/dev/null || true
  SOCKET_PID=""
}

@test "the free port is below the ephemeral range and not held by any socket" {
  load "$BATS_TEST_DIRNAME/../../tests/ops/promote-disposable.bash"
  low="$(ephemeral_low)"
  [ "$low" -gt 21000 ] || skip "the ephemeral range starts at $low, leaving too few ports above 20000"
  out="$BATS_TEST_TMPDIR/port"
  tables=(/proc/net/tcp)
  [ ! -r /proc/net/tcp6 ] || tables+=(/proc/net/tcp6)
  RANDOM=1
  for _ in $(seq 200); do
    _disposable_free_port > "$out"
    port="$(cat "$out")"
    [ "$(wc -l < "$out")" -eq 1 ]
    [[ "$port" =~ ^[0-9]+$ ]]
    echo "port $port, ephemeral low $low"
    [ "$port" -ge 20000 ]
    [ "$port" -lt "$low" ]
    [ "$port" -lt 32768 ]
    [ -z "$(local_states "$port" "${tables[@]}")" ]
  done
}

@test "a port held by a connected socket that is not listening is not returned" {
  low="$(ephemeral_low)"
  high=$((low < 32768 ? low : 32768))
  [ "$high" -gt 20000 ]
  out="$BATS_TEST_TMPDIR/port"
  families=(inet)
  [ ! -r /proc/net/tcp6 ] || ! grep -q ' lo$' /proc/net/if_inet6 2>/dev/null || families+=(inet6)
  seed=0
  for family in "${families[@]}"; do
    table=/proc/net/tcp
    [ "$family" = inet ] || table=/proc/net/tcp6
    held=""
    while [ -z "$held" ]; do
      seed=$((seed + 1))
      [ "$seed" -le 500 ]
      RANDOM=$seed
      r=$RANDOM
      [ "$r" -lt $((high - 20000)) ] || continue
      p=$((20000 + r))
      [ -z "$(local_states "$p" "$table")" ] || continue
      ! start_socket_pair "$family" "$p" || held="$p"
    done
    states="$(local_states "$held" "$table")"
    grep -qx 01 <<< "$states"  # established
    ! grep -qx 0A <<< "$states" || false  # not listening
    RANDOM=$seed
    _disposable_free_port > "$out"
    port="$(cat "$out")"
    echo "$family: held $held, returned $port"
    [[ "$port" =~ ^[0-9]+$ ]]
    [ "$port" -ge 20000 ]
    [ "$port" -lt "$high" ]
    [ "$port" -ne "$held" ]
    stop_socket_pair
  done
}

# The stand-ins below replace what the helper reads: the range file (read), the
# socket tables (awk) and the draw (RANDOM). free_port defines read and awk in a
# subshell only: bats reports a failure with them, and hangs on a stand-in.

# fake_range <low>: the helper reads <low> as the low end of the ephemeral range.
fake_range() { FAKE_LOW="$1"; }

# fake_tables: the helper scans $BATS_TEST_TMPDIR/tcp and .../tcp6 in place of
# the kernel's tables. A file that is not there is a table that cannot be read.
fake_tables() { FAKE_TABLES=1; }

# table <tcp|tcp6> [<local-port> <remote-port> <state>]...: write a socket table.
table() {
  local f="$BATS_TEST_TMPDIR/$1"
  shift
  echo "  sl  local_address rem_address   st" > "$f"
  while [ $# -ge 3 ]; do
    printf '   0: 0100007F:%04X 0100007F:%04X %s\n' "$1" "$2" "$3" >> "$f"
    shift 3
  done
}

# fixed_draw <n>: every draw of RANDOM is <n>.
fixed_draw() {
  unset RANDOM
  RANDOM="$1"
}

# free_port: run the helper, leaving its status in rc and its streams in files.
free_port() {
  rc=0
  (
    [ -z "${FAKE_LOW+set}" ] || read() { printf -v "$2" '%s' "$FAKE_LOW"; }
    [ -z "${READ_FAILS:-}" ] || read() { return 1; }
    [ -z "${FAKE_TABLES:-}" ] || awk() {
      local args=("$@") status=0
      args[-1]="$BATS_TEST_TMPDIR/${args[-1]##*/}"
      command awk "${args[@]}" || status=$?
      echo >> "$BATS_TEST_TMPDIR/scans"
      # After BUSY_SCANS scans the draw moves on (see counted_draws).
      [ -z "${BUSY_SCANS:-}" ] || [ "$(wc -l < "$BATS_TEST_TMPDIR/scans")" -lt "$BUSY_SCANS" ] || RANDOM=11
      return "$status"
    }
    _disposable_free_port
  ) > "$BATS_TEST_TMPDIR/port" 2> "$BATS_TEST_TMPDIR/err" || rc=$?
  port="$(cat "$BATS_TEST_TMPDIR/port")"
  err="$(cat "$BATS_TEST_TMPDIR/err")"
  echo "rc $rc, port '$port', stderr '$err'"
}

@test "an ephemeral range that cannot be read fails without a port" {
  READ_FAILS=1
  free_port
  [ "$rc" -eq 1 ]
  [ -z "$port" ]
  [ "$err" = "cannot read the ephemeral port range" ]
}

@test "an ephemeral range that is not a number fails without a port" {
  for bad in "" abc -1 "32768x"; do
    fake_range "$bad"
    free_port
    [ "$rc" -eq 1 ]
    [ -z "$port" ]
    [ "$err" = "cannot read the ephemeral port range" ]
  done
}

@test "an ephemeral range starting at or below 20000 leaves no port" {
  for low in 20000 1024; do
    fake_range "$low"
    free_port
    [ "$rc" -eq 1 ]
    [ -z "$port" ]
    [ "$err" = "no ports between 20000 and the ephemeral range ($low)" ]
  done
}

@test "the draw covers 20000 up to the lower of 32768 and the ephemeral low, exclusive" {
  fake_tables
  table tcp
  table tcp6
  # <ephemeral low> <draw> <port>
  for row in "20001 0 20000" "20001 32767 20000" \
    "25000 4999 24999" "25000 5000 20000" \
    "32768 12767 32767" "60999 12767 32767" "60999 12768 20000"; do
    set -- $row
    fake_range "$1"
    fixed_draw "$2"
    free_port
    [ "$rc" -eq 0 ]
    [ "$port" = "$3" ]
  done
}

@test "a port that is the local port of a row in either table, in any state, is refused" {
  fake_tables
  fixed_draw 10 # port 20010, hex 4E2A
  for name in tcp tcp6; do
    for state in 01 02 06 08 0A; do
      table tcp
      table tcp6
      table "$name" 20009 80 01 20010 80 "$state"
      free_port
      [ "$rc" -eq 1 ]
      [ -z "$port" ]
    done
  done
}

@test "a port that is only the remote port of a row is returned" {
  fake_tables
  fixed_draw 10
  table tcp 40000 20010 01
  table tcp6 40001 20010 01
  free_port
  [ "$rc" -eq 0 ]
  [ "$port" = 20010 ]
}

@test "one unreadable socket table leaves the other one deciding" {
  fake_tables
  fixed_draw 10
  for name in tcp tcp6; do
    rm -f "$BATS_TEST_TMPDIR/tcp" "$BATS_TEST_TMPDIR/tcp6"
    table "$name"
    free_port
    [ "$rc" -eq 0 ]
    [ "$port" = 20010 ]
    table "$name" 20010 80 01
    free_port
    [ "$rc" -eq 1 ]
    [ -z "$port" ]
  done
}

@test "no readable socket table fails without a port" {
  fake_tables
  free_port
  [ "$rc" -eq 1 ]
  [ -z "$port" ]
  [ "$err" = "cannot read /proc/net/tcp or /proc/net/tcp6" ]
}

# counted_draws <n>: the first <n> draws are port 20010, later ones 20011. Each
# draw scans two tables, so the awk stand-in moves the draw after 2n scans.
counted_draws() {
  fake_tables
  BUSY_SCANS=$(($1 * 2))
  table tcp 20010 80 01
  table tcp6
  fixed_draw 10
}

@test "a port free on the fiftieth draw is returned" {
  counted_draws 49
  free_port
  [ "$rc" -eq 0 ]
  [ "$port" = 20011 ]
}

@test "fifty held draws fail without a port" {
  counted_draws 50
  free_port
  [ "$rc" -eq 1 ]
  [ -z "$port" ]
  [ "$(wc -l < "$BATS_TEST_TMPDIR/scans")" -eq 100 ]
}

@test "disposable_up stops before writing a config when no port is free" {
  _disposable_free_port() { return 1; }
  d="$BATS_TEST_TMPDIR/server"
  rc=0
  disposable_up "$d" 2> "$BATS_TEST_TMPDIR/err" || rc=$?
  [ "$rc" -eq 1 ]
  [ "$(cat "$BATS_TEST_TMPDIR/err")" = "no free port" ]
  [ ! -e "$d/config.yaml" ]
  [ ! -e "$d/port" ]
  [ ! -e "$d/pid" ]
}
