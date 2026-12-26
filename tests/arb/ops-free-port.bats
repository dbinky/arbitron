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
