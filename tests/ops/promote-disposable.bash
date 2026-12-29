# promote-disposable.bash: a real, disposable Arbitron server for the
# prod-path tests of promote-prod.sh (tests/ops/promote-run.bats).
#
#   disposable_build          build ./cmd/arbitron once per test file into
#                             $BATS_FILE_TMPDIR/arbitron (call in setup_file)
#   disposable_up <dir>       start it, from <dir> (DISPOSABLE_ENV: extra
#                             NAME=VALUE words for its environment;
#                             DISPOSABLE_DBPATH, DISPOSABLE_HOST: its config's
#                             database.path and server.host;
#                             DISPOSABLE_HOLDFLAG: its queue.holdflagpath,
#                             set empty for a first promotion;
#                             DISPOSABLE_SERVER_EXTRA: lines added to its
#                             server: section;
#                             DISPOSABLE_PRESTART: a command run before the
#                             start, once the config exists): a free loopback port, a temp home
#                             <dir>/home whose config names the hold flag
#                             <dir>/home/.arbitron/maintenance, local auth,
#                             no samples; then load three script-node
#                             workflows: quick, sleeper (sleep 30) and waiter
#                             (timer_delay 20 s). Writes <dir>/port, <dir>/pid,
#                             <dir>/config.yaml and <dir>/bin/systemctl.
#   disposable_down <dir>     stop it (SIGTERM, then SIGKILL after 10 s)
#   fake_proc <root> <pid> [exe=<path>] [fds=<path,...>] [cwd=<path>]
#             [rootdir=<path>] [maps=<path,...>] [unreadable]
#                             a /proc entry under <root>: maps lists
#                             file-backed mappings (their inode read from the
#                             file); unreadable makes the entry unreadable
#
# <dir>/bin/systemctl is a stub that drives this one server as the unit
# arbitron.service: `start`, `stop`, and `show -p MainPID,ExecStart,Environment`
# (MainPID=0 when stopped). Every call is logged to <dir>/systemctl.log.
# The server runs under env -i (PATH, HOME, TMPDIR only), so no caller
# ARBITRON_* variable can point it at a real database; its PATH starts with
# stub model CLIs (claude, codex, opencode, pi) that fail at once.

disposable_build() {
  [ -x "$BATS_FILE_TMPDIR/arbitron" ] && return 0
  command -v go >/dev/null || { echo "go is required to build the disposable server" >&2; return 1; }
  (cd "$BATS_TEST_DIRNAME/../.." && go build -o "$BATS_FILE_TMPDIR/arbitron" ./cmd/arbitron)
}

# disposable_api <dir> <method> <path> [body]: prints "<code> <body>".
disposable_api() {
  local d="$1" m="$2" p="$3" out code
  out="$(mktemp "$d/api.XXXXXX")"
  if [ $# -ge 4 ]; then
    code="$(curl -q -sS --noproxy '*' -o "$out" -w '%{http_code}' -X "$m" -H 'Content-Type: application/json' \
      --data-binary "$4" "http://$(cat "$d/host"):$(cat "$d/port")$p")" || code=000
  else
    code="$(curl -q -sS --noproxy '*' -o "$out" -w '%{http_code}' -X "$m" "http://$(cat "$d/host"):$(cat "$d/port")$p")" || code=000
  fi
  printf '%s %s' "$code" "$(cat "$out")"; rm -f "$out"
}

# _disposable_free_port: a port from 20000 up to, not including, 32768 or the
# low end of the ephemeral range (whichever is lower) that is the local port of
# no TCP socket, in any state. Outgoing connections hold ephemeral ports
# without listening, so a list of listeners is not enough.
_disposable_free_port() {
  local p lo _rest high hex table rc used readable
  read -r lo _rest < /proc/sys/net/ipv4/ip_local_port_range && [[ "$lo" =~ ^[0-9]+$ ]] ||
    { echo "cannot read the ephemeral port range" >&2; return 1; }
  high=$(( lo < 32768 ? lo : 32768 ))
  [ "$high" -gt 20000 ] || { echo "no ports between 20000 and the ephemeral range ($lo)" >&2; return 1; }
  for _ in $(seq 50); do
    p=$(( 20000 + RANDOM % (high - 20000) ))
    printf -v hex '%04X' "$p"
    used=0 readable=0
    for table in /proc/net/tcp /proc/net/tcp6; do
      # awk exits 0: no row holds the port; 10: one does; else: not read.
      rc=0
      awk -v port="$hex" 'FNR > 1 { split($2, a, ":"); if (a[2] == port) found = 1 } END { if (found) exit 10 }' \
        "$table" 2>/dev/null || rc=$?
      case "$rc" in
        0) readable=1 ;;
        10) readable=1 used=1 ;;
      esac
    done
    [ "$readable" = 1 ] || { echo "cannot read /proc/net/tcp or /proc/net/tcp6" >&2; return 1; }
    if [ "$used" = 0 ]; then echo "$p"; return 0; fi
  done
  return 1
}

# _disposable_start <dir>: start the server detached (setsid, no inherited
# descriptors) and wait for /health.
_disposable_start() {
  local d="$1" h="$1/home/.arbitron" t
  rm -f "$d/pid"
  # The model CLIs fail at once: the server's model probes (at boot and on
  # its catalog schedule) must not run real models, nor outlive a drain.
  mkdir -p "$d/nomodels"
  for t in claude codex opencode pi; do printf '#!/bin/sh\nexit 1\n' > "$d/nomodels/$t"; chmod +x "$d/nomodels/$t"; done
  # shellcheck disable=SC2016 # expanded by the inner bash, not here
  # shellcheck disable=SC2086 # DISPOSABLE_ENV: extra NAME=VALUE words, on purpose
  ( cd "$d" && env -i PATH="$d/nomodels:$PATH" HOME="$d/home" TMPDIR="$d/tmp" ${DISPOSABLE_ENV:-} \
      setsid bash -c 'echo $$ > "$1"; exec "$2" serve --config "$3"' _ \
      "$d/pid" "$BATS_FILE_TMPDIR/arbitron" "$d/config.yaml" >> "$d/server.out" 2>&1 < /dev/null 3>&- 9>&- & )
  for _ in $(seq 100); do [ -s "$d/pid" ] && break; /bin/sleep 0.1; done
  [ -s "$d/pid" ] || { echo "the disposable server did not start" >&2; return 1; }
  for _ in $(seq 300); do
    [ "$(curl -q -s --noproxy '*' -o /dev/null -w '%{http_code}' "http://$(cat "$d/host"):$(cat "$d/port")/health")" = 200 ] && return 0
    kill -0 "$(cat "$d/pid")" 2>/dev/null || break
    /bin/sleep 0.1
  done
  echo "the disposable server did not answer /health; its log:" >&2; tail -20 "$d/server.out" >&2
  return 1
}

_disposable_stop() {
  local d="$1" pid
  [ -s "$d/pid" ] || return 0
  pid="$(cat "$d/pid")"
  kill "$pid" 2>/dev/null || { rm -f "$d/pid"; return 0; }
  for _ in $(seq 100); do kill -0 "$pid" 2>/dev/null || break; /bin/sleep 0.1; done
  kill -0 "$pid" 2>/dev/null && kill -9 "$pid" 2>/dev/null
  for _ in $(seq 50); do kill -0 "$pid" 2>/dev/null || break; /bin/sleep 0.1; done
  rm -f "$d/pid"
}

# _disposable_workflow <dir> <name> <manifest-json> [<file> <content>]
_disposable_workflow() {
  local d="$1" r
  r="$(disposable_api "$d" POST /api/v1/workflows "$3")"
  [ "${r%% *}" = 201 ] || { echo "cannot create workflow $2: $r" >&2; return 1; }
  if [ $# -ge 5 ]; then
    r="$(disposable_api "$d" PUT "/api/v1/workflows/$2/files/$4" "$5")"
    [ "${r%% *}" = 200 ] || { echo "cannot write $2/$4: $r" >&2; return 1; }
  fi
}

disposable_up() {
  local d="$1" h="$1/home/.arbitron" port
  mkdir -p "$h/data" "$h/workspaces" "$h/logs" "$d/tmp" "$d/bin"
  port="$(_disposable_free_port)" || { echo "no free port" >&2; return 1; }
  echo "$port" > "$d/port"
  echo "${DISPOSABLE_HOST:-127.0.0.1}" > "$d/host"
  cat > "$d/config.yaml" <<YAML
server:
  host: "${DISPOSABLE_HOST:-127.0.0.1}"
  port: $port${DISPOSABLE_SERVER_EXTRA:+
$DISPOSABLE_SERVER_EXTRA}
database:
  path: "${DISPOSABLE_DBPATH:-$h/data/arbitron.db}"
workspace:
  path: "$h/workspaces"
logging:
  level: "info"
  file: "$h/logs/arbitron.log"
auth:
  mode: "local"
samples:
  seed: false
queue:
  holdflagpath: "${DISPOSABLE_HOLDFLAG-$h/maintenance}"
YAML
  # The config predates the start by whole seconds (promote-prod.sh refuses a
  # config changed in the server's start second): wait for the clock to pass
  # its change time by two seconds (ctime cannot be set back, and a process
  # start time derived from the boot time can read up to a second early).
  # DISPOSABLE_PRESTART: a command run here, once the config exists (for a
  # test that must link it before the start, which changes its ctime).
  if [ -n "${DISPOSABLE_PRESTART:-}" ]; then eval "$DISPOSABLE_PRESTART" || return 1; fi
  local c; c="$(stat -c %Z "$d/config.yaml")"
  while [ "$(date +%s)" -le "$((c + 1))" ]; do /bin/sleep 0.1; done
  _disposable_systemctl "$d"
  _disposable_start "$d" || return 1
  local script='{"name":"%s","description":"promote-prod.sh disposable test workflow","author":"promote-run","inputs":[],"nodes":[{"id":"run","type":"script","entrypoint":true,"label":"Run","config":{"scriptFile":"run.sh","timeoutSeconds":120}}],"edges":[]}'
  # shellcheck disable=SC2059
  _disposable_workflow "$d" quick "$(printf "$script" quick)" run.sh $'#!/bin/sh\necho "{}"' || return 1
  # shellcheck disable=SC2059
  _disposable_workflow "$d" sleeper "$(printf "$script" sleeper)" run.sh $'#!/bin/sh\nsleep 30\necho "{}"' || return 1
  _disposable_workflow "$d" waiter '{"name":"waiter","description":"promote-prod.sh disposable test workflow","author":"promote-run","inputs":[],"nodes":[{"id":"start","type":"transform","entrypoint":true,"label":"Start","config":{"operations":[{"variable":"x","operation":"set","value":"1"}]}},{"id":"wait","type":"timer_delay","label":"Wait","config":{"durationSeconds":"20"}},{"id":"done","type":"transform","label":"Done","config":{"operations":[{"variable":"x","operation":"set","value":"1"}]}}],"edges":[{"source":"start","target":"wait"},{"source":"wait","target":"done"}]}' || return 1
}

disposable_down() { _disposable_stop "$1"; }

# _disposable_systemctl <dir>: the stub, as arbitron.service.
_disposable_systemctl() {
  local d="$1" lib
  lib="$(cd "$BATS_TEST_DIRNAME" && pwd)/promote-disposable.bash"
  cat > "$d/bin/systemctl" <<EOF
#!/usr/bin/env bash
# systemctl stub for the disposable server (arbitron.service only).
printf '%s\n' "\$*" >> '$d/systemctl.log'
export BATS_FILE_TMPDIR='$BATS_FILE_TMPDIR' BATS_TEST_DIRNAME='$BATS_TEST_DIRNAME'
. '$lib'
d='$d'
args=("\$@")
while [ "\${args[0]:-}" = --user ] || [ "\${args[0]:-}" = --system ] || [ "\${args[0]:-}" = --no-pager ]; do args=("\${args[@]:1}"); done
case "\${args[0]:-}" in
  start) [ "\${args[1]:-}" = arbitron.service ] || exit 5; [ -s "\$d/pid" ] && kill -0 "\$(cat "\$d/pid")" 2>/dev/null && exit 0; _disposable_start "\$d" ;;
  stop) [ "\${args[1]:-}" = arbitron.service ] || exit 5; _disposable_stop "\$d" ;;
  show)
    # The unit is the one word not taken by -p, wherever it stands.
    unit=""; i=1
    while [ "\$i" -lt "\${#args[@]}" ]; do
      case "\${args[\$i]}" in -p) i=\$((i + 2)); continue ;; -p*|--property=*) ;; *) unit="\${args[\$i]}" ;; esac
      i=\$((i + 1))
    done
    [ "\$unit" = arbitron.service ] || exit 1
    pid=0; [ -s "\$d/pid" ] && kill -0 "\$(cat "\$d/pid")" 2>/dev/null && pid="\$(cat "\$d/pid")"
    echo "MainPID=\$pid"
    ts="n/a"; [ "\$pid" != 0 ] && ts="\$(LC_ALL=C ps -o lstart= -p "\$pid")"
    [ -s "\$d/ts" ] && ts="\$(cat "\$d/ts")"
    echo "ExecMainStartTimestamp=\$ts"
    echo "NeedDaemonReload=no"
    echo "EnvironmentFiles="
    echo "UnsetEnvironment="
    echo "PassEnvironment="
    echo "User="
    echo "ExecStart={ path=\$BATS_FILE_TMPDIR/arbitron ; argv[]=\$BATS_FILE_TMPDIR/arbitron serve --config \$d/config.yaml ; ignore_errors=no }"
    echo "Environment=HOME=\$d/home" ;;
  *) echo "systemctl stub: unsupported: \$*" >&2; exit 2 ;;
esac
EOF
  chmod +x "$d/bin/systemctl"
}

fake_proc() {
  local root="$1" pid="$2" a i=0 f p
  local e="$root/$pid"
  shift 2
  mkdir -p "$e/fd" "$e/task/$pid"
  : > "$e/task/$pid/children"; : > "$e/maps"
  ln -sfn / "$e/root"; ln -sfn / "$e/cwd"
  for a in "$@"; do
    case "$a" in
      exe=*) ln -sfn "${a#exe=}" "$e/exe" ;;
      fds=*) IFS=, read -r -a f <<< "${a#fds=}"
             for p in "${f[@]}"; do i=$((i + 1)); ln -sfn "$p" "$e/fd/$((i + 2))"; done ;;
      cwd=*) ln -sfn "${a#cwd=}" "$e/cwd" ;;
      rootdir=*) ln -sfn "${a#rootdir=}" "$e/root" ;;
      maps=*) IFS=, read -r -a f <<< "${a#maps=}"
              for p in "${f[@]}"; do
                printf '7f0000000000-7f0000001000 r--s 00000000 fd:01 %s                       %s\n' "$(stat -L -c %i -- "$p")" "$p" >> "$e/maps"
              done ;;
      unreadable) chmod 000 "$e" ;;
      *) echo "fake_proc: unknown $a" >&2; return 1 ;;
    esac
  done
}
