#!/usr/bin/env bats
# The prod path of promote-prod.sh, driven against a real, disposable
# server (tests/ops/promote-disposable.bash): built from this repo once per
# file, on a free loopback port, with its own temp home, database and hold
# flag. Never prod, never dev.

bats_require_minimum_version 1.5.0
load promote-disposable

setup_file() { disposable_build; }
teardown() { disposable_down "$D" 2>/dev/null || true; }

setup() {
  D="$BATS_TEST_TMPDIR/d"
}

@test "the disposable server starts, answers /system/hold with configured: true, and stops" {
  disposable_up "$D"
  r="$(curl -q -sS --noproxy '*' "http://127.0.0.1:$(cat "$D/port")/api/v1/system/hold")"
  jq -e '.configured == true and .held == false' <<< "$r"
  # The three workflows the prod path drives.
  for w in quick sleeper waiter; do
    curl -q -sSf --noproxy '*' -o /dev/null "http://127.0.0.1:$(cat "$D/port")/api/v1/workflows/$w"
  done
  # The waiter is a valid graph (its timer has a predecessor and a successor)...
  curl -q -sSf --noproxy '*' -X POST -H 'Content-Type: application/json' -d '{}' \
    "http://127.0.0.1:$(cat "$D/port")/api/v1/workflows/waiter/validate" | jq -e '.valid == true'
  # ...and really waits: triggered, it reaches waiting on its timer.
  b="http://127.0.0.1:$(cat "$D/port")/api/v1"
  id="$(curl -q -sSf --noproxy '*' -X POST -H 'Content-Type: application/json' -d '{}' "$b/workflows/waiter/trigger" | jq -r '.instanceId // .id')"
  [ -n "$id" ] && [ "$id" != null ]
  for _ in $(seq 100); do
    st="$(curl -q -sS --noproxy '*' "$b/instances/$id" | jq -r .state)"
    [ "$st" = waiting ] && break; /bin/sleep 0.1
  done
  [ "$st" = waiting ]
  # Held: the flag the config names.
  : > "$D/home/.arbitron/maintenance"
  r="$(curl -q -sS --noproxy '*' "http://127.0.0.1:$(cat "$D/port")/api/v1/system/hold")"
  jq -e '.held == true' <<< "$r"
  pid="$(cat "$D/pid")"
  disposable_down "$D"
  ! kill -0 "$pid" 2>/dev/null
}

@test "the systemctl stub stops, shows and restarts the disposable server as arbitron.service" {
  disposable_up "$D"
  sc="$D/bin/systemctl"
  run "$sc" show -p MainPID,ExecStart,Environment arbitron.service
  [ "$status" -eq 0 ]
  [[ "$output" == *"MainPID=$(cat "$D/pid")"* ]]
  [[ "$output" == *"argv[]=$BATS_FILE_TMPDIR/arbitron serve --config $D/config.yaml"* ]]
  "$sc" stop arbitron.service
  run "$sc" show -p MainPID arbitron.service
  [[ "$output" == *"MainPID=0"* ]]
  [ "$(curl -q -s --noproxy '*' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(cat "$D/port")/health")" = 000 ]
  "$sc" start arbitron.service
  [ "$(curl -q -s --noproxy '*' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(cat "$D/port")/health")" = 200 ]
  run "$sc" show -p MainPID other.service
  [ "$status" -ne 0 ]
  grep -qx 'stop arbitron.service' "$D/systemctl.log"
}

@test "fake_proc builds an entry with its exe, descriptors and children, or an unreadable one" {
  r="$BATS_TEST_TMPDIR/proc"
  fake_proc "$r" 41 exe=/opt/x/arbitron fds=/data/a.db,/data/a.db-wal
  [ "$(readlink "$r/41/exe")" = /opt/x/arbitron ]
  [ "$(readlink "$r/41/fd/3")" = /data/a.db ]
  [ "$(readlink "$r/41/fd/4")" = /data/a.db-wal ]
  [ -f "$r/41/task/41/children" ]
  fake_proc "$r" 42 unreadable
  [ "$(id -u)" = 0 ] || ! ls "$r/42" >/dev/null 2>&1
  chmod 755 "$r/42"
}

# --- Task 13: bind_server ------------------------------------------------------------

# bs <args>: bind_server as promote-prod.sh runs it, under set -euo pipefail,
# in its own process (the environment bound exported reaches it).
bs() {
  bash -c 'set -euo pipefail; PROMOTE_SOURCE_ONLY=1 . "$1"; shift; bind_server "$@"' \
    _ "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh" "$@"
}

bound() { # bound: the disposable server up, and promote-prod.sh sourced against it
  disposable_up "$D"
  export PROMOTE_SYSTEMCTL="$D/bin/systemctl" PROMOTE_PROC=/proc PROMOTE_ROOT="$BATS_TEST_TMPDIR/promote"
  mkdir -p "$PROMOTE_ROOT"
  PROMOTE_SOURCE_ONLY=1 source "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  DG="$(sha256sum < "$BATS_FILE_TMPDIR/arbitron" | cut -d' ' -f1)"
  FLAG="$D/home/.arbitron/maintenance"
  RES="$BATS_FILE_TMPDIR/arbitron" # this tree's build: its config resolve binds the server
}

@test "bind_server binds the disposable server: its binary, flag, database and address" {
  bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]
  jq -e --arg pid "$(cat "$D/pid")" --argjson port "$(cat "$D/port")" --arg db "$D/home/.arbitron/data/arbitron.db" --arg f "$FLAG" \
    '.pid == ($pid | tonumber) and .port == $port and .db.path == $db and (.db.id | test("^[0-9]+:[0-9]+$")) and .flag == $f' <<< "$output"
}

@test "bind_server refuses a server running another binary" {
  bound
  run bs arbitron.service "$(printf 'c%.0s' {1..64})" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the expected server binary"* ]]
}

@test "bind_server refuses a server whose database file was replaced" {
  bound
  db="$D/home/.arbitron/data/arbitron.db"
  mv "$db" "$db.moved"; cp "$db.moved" "$db"
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not hold"* ]]; [[ "$output" != *"$db"* ]]
}

@test "bind_server refuses a flag that is not the one the orchestrators watch" {
  bound
  run bs arbitron.service "$DG" "$D/home/.arbitron/other-flag" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"hold flag path"* ]]
}

@test "bind_server binds the database the server's environment chooses, as its loader decides" {
  DISPOSABLE_ENV="ARBITRON_DATABASE_PATH=$BATS_TEST_TMPDIR/d/home/.arbitron/data/env.db" bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]
  jq -e --arg db "$D/home/.arbitron/data/env.db" '.db.path == $db' <<< "$output"
}

@test "bind_server refuses a database path that names a SQLite sidecar, by its contents" {
  bound
  db="$D/home/.arbitron/data/arbitron.db"; [ -e "$db-wal" ]
  # A link by name, and a hard link under an ordinary name: both are the
  # WAL the server holds open, and neither is its database.
  ln -s "$db-wal" "$BATS_TEST_TMPDIR/live.db"
  ln "$db-wal" "$D/home/.arbitron/data/alias.db"
  for p in "$BATS_TEST_TMPDIR/live.db" "$D/home/.arbitron/data/alias.db"; do
    w="$BATS_TEST_TMPDIR/walres"
    printf '#!/bin/sh\n"%s" "$@" | jq -c --arg p "%s" ".database.path = \\$p"\n' "$RES" "$p" > "$w"; chmod +x "$w"
    run bs arbitron.service "$DG" "$FLAG" "$w"
    [ "$status" -ne 0 ]; [[ "$output" == *"not a SQLite database"* ]]
  done
  rm "$D/home/.arbitron/data/alias.db"
}

@test "bind_server refuses a server that restarted while it was bound" {
  bound
  sleep 300 3>&- & other=$!
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  # The health probe answers ok after another process became the unit's.
  printf '#!/bin/bash\ncase "$*" in */api/v1/health*) echo %s > "%s/pid"; printf "{\\"status\\":\\"ok\\"}"; exit 0 ;; esac\nexec %s "$@"\n' "$other" "$D" "$real" > "$st/curl"; chmod +x "$st/curl"
  mine="$(cat "$D/pid")"
  PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  # Teardown stops the server the pid file names: put it back.
  echo "$mine" > "$D/pid"; kill "$other"
  [ "$status" -ne 0 ]; [[ "$output" == *"changed while"* ]]
}

@test "bind_server refuses a server restarted under the same pid while it was bound" {
  bound
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  # Same main pid, later start: another process (pid reuse).
  printf '#!/bin/bash\ncase "$*" in */api/v1/health*) echo "Thu 2099-01-01 00:00:00 UTC" > "%s/ts"; printf "{\\"status\\":\\"ok\\"}"; exit 0 ;; esac\nexec %s "$@"\n' "$D" "$real" > "$st/curl"; chmod +x "$st/curl"
  PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  rm -f "$D/ts"
  [ "$status" -ne 0 ]; [[ "$output" == *"changed while"* ]]
}

@test "bind_server refuses a database path that names nothing, and does not print it" {
  bound
  w="$BATS_TEST_TMPDIR/nores"
  printf '#!/bin/sh\n"%s" "$@" | jq -c ".database.path = \\"/srv/zq4-none.db\\""\n' "$RES" > "$w"; chmod +x "$w"
  run bs arbitron.service "$DG" "$FLAG" "$w"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot find the server's database"* ]]; [[ "$output" != *zq4* ]]
}

@test "bind_server refuses a database path that is a FIFO, without waiting on it" {
  bound
  mkfifo "$BATS_TEST_TMPDIR/fifo.db"
  w="$BATS_TEST_TMPDIR/fifores"
  printf '#!/bin/sh\n"%s" "$@" | jq -c --arg p "%s" ".database.path = \\$p"\n' "$RES" "$BATS_TEST_TMPDIR/fifo.db" > "$w"; chmod +x "$w"
  run timeout 60 bash -c 'set -euo pipefail; PROMOTE_SOURCE_ONLY=1 . "$1"; bind_server arbitron.service "$2" "$3" "$4"' _ "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh" "$DG" "$FLAG" "$w"
  [ "$status" -ne 0 ]; [ "$status" -ne 124 ]; [[ "$output" == *"not a SQLite database"* ]]; [[ "$output" != *Traceback* ]]
}

@test "bind_server refuses a pid reused within the same second while it was bound" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  # systemd's start time (whole seconds) is unchanged; the kernel's, in
  # clock ticks, is one tick later: another process under the same pid.
  m="$BATS_TEST_TMPDIR/proc/$pid/stat"
  printf '#!/bin/bash\ncase "$*" in */api/v1/health*) s="$(cat %s)"; h="${s%%)*})"; set -- ${s##*) }; t=("$@"); t[19]=$((t[19] + 1)); printf "%%s %%s\\n" "$h" "${t[*]}" > %s; printf "{\\"status\\":\\"ok\\"}"; exit 0 ;; esac\nexec %s "$@"\n' "$m" "$m" "$real" > "$st/curl"; chmod +x "$st/curl"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"changed while"* ]]
}

@test "bind_server refuses a server whose process exited while it was bound, even under a reused pid" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  # The mirrored stat is a live process's own; it exits during health.
  sleep 300 3>&- & other=$!
  ln -sfn "/proc/$other/stat" "$BATS_TEST_TMPDIR/proc/$pid/stat"
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  # After it exits, the path shows a stat identical to the first (a reused
  # pid with the same start): only the descriptor held since the start
  # can tell.
  c="$BATS_TEST_TMPDIR/stat.copy"; l="$BATS_TEST_TMPDIR/proc/$pid/stat"
  printf '#!/bin/bash\ncase "$*" in */api/v1/health*) cat /proc/%s/stat > %s; kill %s; while kill -0 %s 2>/dev/null; do /bin/sleep 0.1; done; ln -sfn %s %s; printf "{\\"status\\":\\"ok\\"}"; exit 0 ;; esac\nexec %s "$@"\n' "$other" "$c" "$other" "$other" "$c" "$l" "$real" > "$st/curl"; chmod +x "$st/curl"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  kill "$other" 2>/dev/null || true
  [ "$status" -ne 0 ]; [[ "$output" == *"changed while"* ]]
}

@test "a successful binding never puts the database path on a command line" {
  bound
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v jq)"
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >> "%s/jq-argv.log"\nexec %s "$@"\n' "$BATS_TEST_TMPDIR" "$real" > "$st/jq"; chmod +x "$st/jq"
  PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]; jq -e '.db.path | endswith("arbitron.db")' <<< "$output"
  ! grep -q 'arbitron.db' "$BATS_TEST_TMPDIR/jq-argv.log"
}

@test "bind_server refuses a server whose process exited but is not yet reaped (a zombie)" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  # A parent that never waits: its child, once killed, stays a zombie.
  bash -c 'sleep 300 3>&- & echo $! > "$1"; exec sleep 600 3>&-' _ "$BATS_TEST_TMPDIR/zpid" 3>&- & parent=$!
  while [ ! -s "$BATS_TEST_TMPDIR/zpid" ]; do /bin/sleep 0.1; done; z="$(cat "$BATS_TEST_TMPDIR/zpid")"
  ln -sfn "/proc/$z/stat" "$BATS_TEST_TMPDIR/proc/$pid/stat"
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  printf '#!/bin/bash\ncase "$*" in */api/v1/health*) kill %s; until grep -q "^[^ ]* (.*) Z " /proc/%s/stat; do /bin/sleep 0.1; done; printf "{\\"status\\":\\"ok\\"}"; exit 0 ;; esac\nexec %s "$@"\n' "$z" "$z" "$real" > "$st/curl"; chmod +x "$st/curl"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  kill "$parent" 2>/dev/null || true
  [ "$status" -ne 0 ]; [[ "$output" == *"changed while"* ]]
}

@test "bind_server binds a server whose process name holds a newline" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  m="$BATS_TEST_TMPDIR/proc/$pid/stat"; s="$(cat "$m")"
  printf '%s (arbi\ntron) %s\n' "${s%% *}" "${s##*) }" > "$m"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]
}

@test "bind_server first stops when the server's environment cannot be read" {
  DISPOSABLE_HOLDFLAG="" bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"
  # Readable while resolve runs, unreadable when the scan reads it.
  printf '#!/bin/sh\n"%s" "$@"; s=$?; chmod 000 "%s"; exit $s\n' "$RES" "$BATS_TEST_TMPDIR/proc/$pid/environ" > "$st/res"; chmod +x "$st/res"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$st/res" first
  chmod 600 "$BATS_TEST_TMPDIR/proc/$pid/environ"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot read the server's environment"* ]]
}

@test "bind_server refuses a port out of range, and a first promotion's named flag is not quoted" {
  bound
  w="$BATS_TEST_TMPDIR/portres"
  printf '#!/bin/sh\n"%s" "$@" | jq -c ".server.port = 65536"\n' "$RES" > "$w"; chmod +x "$w"
  run bs arbitron.service "$DG" "$FLAG" "$w"
  [ "$status" -ne 0 ]; [[ "$output" == *"not a port"* ]]
  run bs arbitron.service "$DG" "$FLAG" "$RES" first
  [ "$status" -ne 0 ]; [[ "$output" == *"already names a hold flag"* ]]; [[ "$output" != *"$FLAG"* ]]
}

@test "bind_server refuses a stopped unit" {
  bound
  "$D/bin/systemctl" stop arbitron.service
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"not running"* ]]
}

# proc_mirror <pid> <proc-dir> <root>: <proc-dir>/<pid>, the real server's
# entry (its binary, arguments, environment, working directory, namespaces,
# descriptors and sockets) with <root> as its root; <proc-dir>/<pid>/net holds copies to edit.
proc_mirror() {
  local e="$2/$1"
  mkdir -p "$e/net"
  ln -s "/proc/$1/exe" "$e/exe"; ln -s "/proc/$1/fd" "$e/fd"; ln -s "$3" "$e/root"
  cat "/proc/$1/cmdline" > "$e/cmdline"; cat "/proc/$1/environ" > "$e/environ"
  cat "/proc/$1/net/tcp" > "$e/net/tcp"; cat "/proc/$1/net/tcp6" > "$e/net/tcp6"
  mkdir -p "$e/ns"; ln -s "$(readlink "/proc/$1/ns/net")" "$e/ns/net"; ln -s "$(readlink "/proc/$1/ns/mnt")" "$e/ns/mnt"
  ln -s "/proc/$1/cwd" "$e/cwd"; cat "/proc/$1/stat" > "$e/stat"
}

@test "bind_server refuses a port another socket listens on too" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  hex="$(printf '%04X' "$(cat "$D/port")")"
  # Beside the server's own listener, a second one it does not hold.
  awk -v h="$hex" '{ print } FNR > 1 && $4 == "0A" && $2 ~ (":" h "$") { $10 = "999999999"; print }' \
    "/proc/$pid/net/tcp" > "$BATS_TEST_TMPDIR/proc/$pid/net/tcp"
  [ "$(grep -c " 999999999 " "$BATS_TEST_TMPDIR/proc/$pid/net/tcp")" = 1 ]
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not held (only) by the running server"* ]]
}

@test "bind_server refuses a server whose /health does not answer 200" {
  bound
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  printf '#!/bin/bash\ncase "$*" in */health*) printf 503; exit 0 ;; esac\nexec %s "$@"\n' "$real" > "$st/curl"; chmod +x "$st/curl"
  PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"does not answer its API health"* ]]
}

@test "bind_server refuses a server on another address than loopback or any" {
  DISPOSABLE_HOST=127.0.0.2 bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not loopback or any address"* ]]; [[ "$output" != *127.0.0.2* ]]
}

@test "bind_server refuses a relative or unplain database path" {
  DISPOSABLE_DBPATH=home/.arbitron/data/rel.db bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not absolute"* ]]; [[ "$output" != *rel.db* ]]
  disposable_down "$D"; rm -rf "$D"
  DISPOSABLE_DBPATH="$BATS_TEST_TMPDIR/d/home/.arbitron/data/../data/arbitron.db" bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"is not a plain path"* ]]; [[ "$output" != *"../data"* ]]
}

# --- Task 13: exclusive use --------------------------------------------------------

# ex_ready: a prod-like layout (binary, config, database with -wal and -shm,
# workspace root), a fake /proc with the server as pid 500, and a systemctl
# stub that serves units from $UNITS/<system|user>/<name> (installed) with
# $UNITS/<manager>/loaded listing the loaded ones. arbitron.service (system)
# names the binary and config.
ex_ready() {
  X="$BATS_TEST_TMPDIR/x"; mkdir -p "$X/bin" "$X/data" "$X/ws/inst1"
  printf 'bin\n' > "$X/bin/arbitron"; printf 'cfg\n' > "$X/config.yaml"
  for f in arbitron.db arbitron.db-wal arbitron.db-shm; do printf '%s\n' "$f" > "$X/data/$f"; done
  export PROMOTE_PROC="$BATS_TEST_TMPDIR/proc"
  fake_proc "$PROMOTE_PROC" 500 exe="$X/bin/arbitron" fds="$X/data/arbitron.db,$X/data/arbitron.db-wal,$X/data/arbitron.db-shm" cwd="$X/ws" maps="$X/data/arbitron.db-shm"
  fake_proc "$PROMOTE_PROC" 600 exe=/usr/bin/bash cwd=/tmp
  UNITS="$BATS_TEST_TMPDIR/units"; mkdir -p "$UNITS/system" "$UNITS/user"
  printf '[Service]\nExecStart=%s serve --config %s\n' "$X/bin/arbitron" "$X/config.yaml" > "$UNITS/system/arbitron.service"
  printf '[Service]\nExecStart=/usr/bin/sshd -D\n' > "$UNITS/system/sshd.service"
  printf 'arbitron.service\nsshd.service\n' > "$UNITS/system/loaded"; : > "$UNITS/user/loaded"
  st="$BATS_TEST_TMPDIR/exstub"; mkdir -p "$st"
  cat > "$st/systemctl" <<SH
#!/bin/bash
m=system; a=(); types=",service,"
for x in "\$@"; do case "\$x" in --user) m=user ;; --system) m=system ;; --no-pager|--no-legend|--plain|--all) ;; --type=*) types=",\${x#--type=}," ;; *) a+=("\$x") ;; esac; done
case "\${a[0]}" in
  list-unit-files) [ "\${EX_LIST_FAIL:-}" = "\$m" ] && exit 1; for f in "$UNITS/\$m"/*.*; do [ -f "\$f" ] && [[ "\$types" == *",\${f##*.},"* ]] && { grep -qxF "\$(basename "\$f")" "$UNITS/\$m/masked" 2>/dev/null && echo "\$(basename "\$f") masked enabled" || echo "\$(basename "\$f") enabled enabled"; }; done; true ;;
  list-units) while read -r u l; do [ -n "\$u" ] && [[ "\$types" == *",\${u##*.},"* ]] && echo "\$u \${l:-loaded} active running x"; done < "$UNITS/\$m/loaded" ;;
  show) [ "\${a[1]}" = -p ] && [ "\${a[2]}" = Names ] && echo "Names=\$(cat "$UNITS/\$m/names/\${a[3]}" 2>/dev/null || echo "\${a[3]}")" ;;
  cat) f="$UNITS/\$m/\${a[1]}"; [ -f "\$f" ] || f="$UNITS/\$m/rt/\${a[1]}"; [ -f "\$f" ] || exit 1; echo "# \$f"; cat "\$f" ;;
  *) exit 2 ;;
esac
SH
  chmod +x "$st/systemctl"
  export PROMOTE_SYSTEMCTL="$st/systemctl"
  PROMOTE_SOURCE_ONLY=1 source "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  EX=(arbitron.service system "$X/bin/arbitron" "$X/config.yaml" "$X/data/arbitron.db" "$X/ws")
}

@test "a running server that is the only holder and its unit the only launch path passes" {
  ex_ready
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
}

@test "a stopped server with no holder passes; any holder while stopped is refused" {
  ex_ready
  rm -rf "$PROMOTE_PROC/500"
  run exclusive_use stopped 0 "${EX[@]}"
  [ "$status" -eq 0 ]
  fake_proc "$PROMOTE_PROC" 500 fds="$X/data/arbitron.db"
  run exclusive_use stopped 0 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 500"* ]]
}

@test "another unit naming the database is refused" {
  ex_ready
  printf '[Service]\nExecStart=/usr/bin/sqlite3 %s .dump\n' "$X/data/arbitron.db" > "$UNITS/system/dump.service"
  echo dump.service >> "$UNITS/system/loaded"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"dump.service"* ]]
}

@test "an installed but unloaded second service naming the database is refused" {
  ex_ready
  printf '[Service]\nExecStart=/usr/bin/sqlite3 %s .dump\n' "$X/data/arbitron.db" > "$UNITS/system/arbitron-old.service"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"unit arbitron-old.service also names $X/data/arbitron.db: another launch path"* ]]
}

@test "a unit that cannot be read fails the check" {
  ex_ready
  echo ghost.service >> "$UNITS/system/loaded"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"ghost.service"* ]]
}

@test "a second holder of the WAL is refused" {
  ex_ready
  fake_proc "$PROMOTE_PROC" 700 fds="$X/data/arbitron.db-wal"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 700"* ]]
  # The same file under another name (a hard link) is the same file.
  rm -rf "$PROMOTE_PROC/700"; ln "$X/data/arbitron.db" "$BATS_TEST_TMPDIR/alias.db"
  fake_proc "$PROMOTE_PROC" 701 fds="$BATS_TEST_TMPDIR/alias.db"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 701"* ]]
}

@test "a process with its cwd, its root or a mapping under the workspace root is refused" {
  ex_ready
  fake_proc "$PROMOTE_PROC" 800 cwd="$X/ws/inst1"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 800"* ]]
  rm -rf "$PROMOTE_PROC/800"; printf 'x' > "$X/ws/inst1/lib.so"
  fake_proc "$PROMOTE_PROC" 801 maps="$X/ws/inst1/lib.so"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 801"* ]]
  rm -rf "$PROMOTE_PROC/801"
  fake_proc "$PROMOTE_PROC" 802 rootdir="$X/ws"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 802"* ]]
  rm -rf "$PROMOTE_PROC/802"
  fake_proc "$PROMOTE_PROC" 803 fds="$X/ws/inst1/lib.so"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 803"* ]]
  # A sibling directory whose name only starts like the root is not under it.
  rm -rf "$PROMOTE_PROC/803"; mkdir -p "$X/ws2"
  fake_proc "$PROMOTE_PROC" 804 cwd="$X/ws2"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
}

@test "an unreadable process entry fails the check" {
  ex_ready
  [ "$(id -u)" != 0 ] || skip "root reads every entry"
  fake_proc "$PROMOTE_PROC" 900 unreadable
  run exclusive_use running 500 "${EX[@]}"
  chmod 755 "$PROMOTE_PROC/900"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 900"* ]]
}

@test "a unit list that cannot be read fails the check" {
  ex_ready
  EX_LIST_FAIL=system run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot list the system units"* ]]
}

@test "exclusive_use takes running with a pid, or stopped with 0, nothing else" {
  ex_ready
  for a in "running 0" "stopped 500" "paused 500" "running x"; do
    run exclusive_use $a "${EX[@]}"
    [ "$status" -ne 0 ]; [[ "$output" == *"bad mode"* ]]
  done
}

@test "another process mapping the database's shared memory is refused" {
  ex_ready
  fake_proc "$PROMOTE_PROC" 805 maps="$X/data/arbitron.db-shm"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 805"* ]]
}

@test "bind_server binds a first promotion's server, which names no flag, to the prospective flag" {
  DISPOSABLE_HOLDFLAG="" bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]
  run bs arbitron.service "$DG" "$FLAG" "$RES" first
  [ "$status" -eq 0 ]; jq -e --arg f "$FLAG" '.flag == $f' <<< "$output"
}

@test "bind_server first refuses a server that already names a flag" {
  bound
  run bs arbitron.service "$DG" "$FLAG" "$RES" first
  [ "$status" -ne 0 ]; [[ "$output" == *"already names a hold flag"* ]]
}

@test "bind_server refuses a server in another network namespace" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  ln -sfn 'net:[1]' "$BATS_TEST_TMPDIR/proc/$pid/ns/net"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"another network namespace"* ]]
}

@test "config_walk refuses a link whose target ends in a newline" {
  PROMOTE_SOURCE_ONLY=1 source "$BATS_TEST_DIRNAME/../../scripts/ops/promote-prod.sh"
  c="$BATS_TEST_TMPDIR/cfg"; mkdir -p "$c"
  printf 'a\n' > "$c/c.yaml"; printf 'b\n' > "$c/c.yaml"$'\n'
  ln -s "c.yaml"$'\n' "$c/link.yaml"
  run config_walk "$c/link.yaml" "$(( $(date +%s) + 100 ))"
  [ "$status" -ne 0 ]; [[ "$output" == *"newline"* ]]
  run config_walk "$c/c.yaml" "$(( $(date +%s) + 100 ))"
  [ "$status" -eq 0 ]; [ "$output" = "$c/c.yaml" ]
  ln -s c.yaml "$c/plain.yaml"
  run config_walk "$c/plain.yaml" "$(( $(date +%s) + 100 ))"
  [ "$status" -eq 0 ]; [ "$output" = "$c/c.yaml" ]
}

@test "exclusive_use refuses a missing database even when a sidecar exists" {
  ex_ready
  rm "$X/data/arbitron.db"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot find the database"* ]]
}

@test "exclusive_use refuses a process whose descriptors cannot be listed" {
  ex_ready
  [ "$(id -u)" != 0 ] || skip "root lists every entry"
  fake_proc "$PROMOTE_PROC" 910
  chmod 100 "$PROMOTE_PROC/910/fd"
  run exclusive_use running 500 "${EX[@]}"
  chmod 755 "$PROMOTE_PROC/910/fd"
  [ "$status" -ne 0 ]; [[ "$output" == *"pid 910"* ]]
}

@test "exclusive_use asks only the system manager, and every unit type that runs a command" {
  ex_ready
  printf '[Socket]\nExecStartPre=/usr/bin/sqlite3 %s .dump\n' "$X/data/arbitron.db" > "$UNITS/system/dump.socket"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"dump.socket"* ]]
  rm "$UNITS/system/dump.socket"
  # A user unit is not consulted (a root run has no user manager).
  printf '[Service]\nWorkingDirectory=%s\n' "$X/ws" > "$UNITS/user/ws.service"; echo ws.service > "$UNITS/user/loaded"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
}

@test "exclusive_use skips units systemd cannot find and masked units, never an unreadable installed one" {
  ex_ready
  echo "plymouth-quit-wait.service not-found" >> "$UNITS/system/loaded"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
  printf '[Service]\nExecStart=/usr/bin/sqlite3 %s\n' "$X/data/arbitron.db" > "$UNITS/system/old.service"
  echo old.service > "$UNITS/system/masked"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
  rm "$UNITS/system/masked"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"old.service"* ]]
}

@test "exclusive_use counts the unit's own aliases as the unit" {
  ex_ready
  cp "$UNITS/system/arbitron.service" "$UNITS/system/arbitron-prod.service"
  mkdir -p "$UNITS/system/names"; echo "arbitron.service arbitron-prod.service" > "$UNITS/system/names/arbitron.service"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
  echo arbitron.service > "$UNITS/system/names/arbitron.service"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"arbitron-prod.service"* ]]
}

@test "exclusive_use matches whole paths, not a sibling that shares a prefix" {
  ex_ready
  printf '[Service]\nExecStart=%s-exporter --listen :9\n' "$X/bin/arbitron" > "$UNITS/system/exporter.service"
  printf '[Service]\nWorkingDirectory=%s2\n' "$X/ws" > "$UNITS/system/ws2.service"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -eq 0 ]
  for body in "ExecStart=$X/bin/arbitron version" "ExecStart=\"$X/bin/arbitron\"" "ExecStart=/bin/sh -c '$X/bin/arbitron;'" "ReadWritePaths=$X/ws/inst1"; do
    printf '[Service]\n%s\n' "$body" > "$UNITS/system/two.service"
    run exclusive_use running 500 "${EX[@]}"
    [ "$status" -ne 0 ]; [[ "$output" == *"two.service"* ]]
  done
}

@test "exclusive_use asks for loaded sockets, timers and paths too" {
  ex_ready
  for t in socket timer path; do
    # Loaded only (no unit file listed): a transient or runtime unit.
    mkdir -p "$UNITS/system/rt"; printf '[Unit]\nX=%s\n' "$X/data/arbitron.db" > "$UNITS/system/rt/rt.$t"
    echo "rt.$t" >> "$UNITS/system/loaded"
    run exclusive_use running 500 "${EX[@]}"
    [ "$status" -ne 0 ]; [[ "$output" == *"rt.$t"* ]]
    sed -i "/^rt.$t\$/d" "$UNITS/system/loaded"
  done
}

@test "bind_server first refuses a server whose environment sets the hold flag empty" {
  DISPOSABLE_HOLDFLAG="" DISPOSABLE_ENV="ARBITRON_QUEUE_HOLDFLAGPATH=" bound
  run bs arbitron.service "$DG" "$FLAG" "$RES" first
  [ "$status" -ne 0 ]; [[ "$output" == *"environment sets the hold flag"* ]]
}

@test "bind_server takes the address from the environment when it sets one" {
  DISPOSABLE_ENV="ARBITRON_SERVER_HOST=127.0.0.1" bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]
}

@test "bind_server refuses a server that serves TLS directly" {
  DISPOSABLE_SERVER_EXTRA='  tls:
    enabled: false' bound
  run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]
  # A server whose loader reports TLS on is refused (resolve's answer, as a
  # wrapper around this tree's build reports it).
  w="$BATS_TEST_TMPDIR/tlsres"
  printf '#!/bin/sh\n"%s" "$@" | jq -c ".server.tls = true"\n' "$RES" > "$w"; chmod +x "$w"
  run bs arbitron.service "$DG" "$FLAG" "$w"
  [ "$status" -ne 0 ]; [[ "$output" == *"serves TLS directly"* ]]
}

@test "bind_server reads the API's health, not the dashboard's" {
  bound
  st="$BATS_TEST_TMPDIR/stub"; mkdir -p "$st"; real="$(command -v curl)"
  # The dashboard answers 200 with HTML everywhere; the API health is gone.
  for body in '<html></html>' '{"status":"down"}' '{"status":"down"}{"status":"ok"}'; do
    printf '#!/bin/bash\ncase "$*" in */api/v1/health*) printf %%s %q; exit 0 ;; esac\nexec %s "$@"\n' "$body" "$real" > "$st/curl"; chmod +x "$st/curl"
    PATH="$st:$PATH" run bs arbitron.service "$DG" "$FLAG" "$RES"
    [ "$status" -ne 0 ]; [[ "$output" == *"does not answer its API health"* ]]
  done
}

@test "bind_server binds a server on a kernel with no IPv6 table" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  rm "$BATS_TEST_TMPDIR/proc/$pid/net/tcp6"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -eq 0 ]
  rm "$BATS_TEST_TMPDIR/proc/$pid/net/tcp"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]
}

@test "bind_server refuses a server whose network namespace cannot be read" {
  bound
  pid="$(cat "$D/pid")"
  proc_mirror "$pid" "$BATS_TEST_TMPDIR/proc" /
  rm "$BATS_TEST_TMPDIR/proc/$pid/ns/net"
  PROMOTE_PROC="$BATS_TEST_TMPDIR/proc" run bs arbitron.service "$DG" "$FLAG" "$RES"
  [ "$status" -ne 0 ]; [[ "$output" == *"network namespace"* ]]
}

@test "exclusive_use refuses when it cannot read the unit's own names" {
  ex_ready
  mkdir -p "$UNITS/system/names"; echo other.service > "$UNITS/system/names/arbitron.service"
  run exclusive_use running 500 "${EX[@]}"
  [ "$status" -ne 0 ]; [[ "$output" == *"cannot read the system unit arbitron.service's names"* ]]
}
