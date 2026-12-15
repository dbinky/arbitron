#!/usr/bin/env bash
# shellcheck disable=SC2016 # single-quoted jq filters use jq variables, not shell ones
# promote-prod.sh: promote one approved build to prod under the pause
# protocol, or rehearse that promotion on dev.
#
#   promote-prod.sh run      --target <prod|disposable:<dir>> --approve <sha256>
#                            [--first-promotion <sha256>] [--foreground]
#   promote-prod.sh dry-run  --target dev --rehearsal <id> --approve <sha256>
#                            [--foreground]   (only from `arbdev.sh rehearse`)
#   promote-prod.sh recover  --target <prod|disposable:<dir>> [--foreground]
#   promote-prod.sh watch    --target <prod|disposable:<dir>> [--foreground]
#
# This is the first version: the build-only path (design §9b steps 1-7 and
# 9-11). It never acts on prod: `run` and `recover` against prod refuse until
# the change-set version has passed its dev rehearsal and the window is
# exclusive (decisions 0052, 0053 deployed). A change set is refused.
# The disposable target exists for the tests, which drive the full prod path
# against a throwaway server.
#
# On a stop after pausing it resumes nothing, keeps the hold flag, and reports
# every run it paused, and every paused or ended run beneath them, to the
# owner (decision 0088). That report is best effort (0107): SIGKILL or power
# loss can leave it missing or incomplete; the hold flag and the journal's
# pause intents are the backstop, and the owner then lists paused runs by hand.
#
# Design: docs/designs/2026-12-09-promote-prod.md.

PROMOTE_ROOT="${PROMOTE_ROOT:-$HOME/.arbitron/promotions}"
SYSTEMCTL="${PROMOTE_SYSTEMCTL:-systemctl}"
TRANSIENT_UNIT=arbitron-promote.service

die() { echo "promote-prod: $*" >&2; exit 1; }
usage() { die "usage: promote-prod.sh <run|dry-run|recover|watch> --target <prod|dev|disposable:<dir>> [options]"; }

# refuse_prod: this version never acts on prod; checked before the lock and
# before any journal is read.
refuse_prod() {
  die "refusing to act on prod: this version is build-only and waits for (1) the change-set version and its passing dev change-set rehearsal, and (2) an exclusive-window: the database-owner lock (decision 0052) and the promotion-token fence on pause and resume (0053), both implemented and deployed"
}

# --- the journal ---------------------------------------------------------------
# $PROMOTE_DIR/state.json records each operation before it is done: written to
# state.json.tmp, synced, renamed over state.json, and the directory synced. A
# death at any point leaves the previous state or the new one, whole.

# journal_write <json>: replace state.json with <json>, durably. <json> must
# be exactly one JSON object; anything else, and any failing step, dies with
# state.json untouched.
journal_write() {
  local tmp="$PROMOTE_DIR/state.json.tmp"
  [ "$(jq -cs 'length == 1 and (.[0] | type) == "object"' <<< "$1" 2>/dev/null)" = true ] ||
    die "journal: refusing to write a state that is not one JSON object"
  printf '%s\n' "$1" > "$tmp" || die "journal: cannot write $tmp"
  sync "$tmp" || die "journal: cannot sync $tmp"
  mv -f "$tmp" "$PROMOTE_DIR/state.json" || die "journal: cannot rename $tmp"
  sync "$PROMOTE_DIR" || die "journal: cannot sync $PROMOTE_DIR"
}

# journal_cur: the current state, or {} before the first write. A state.json
# that is not exactly one JSON object dies: it is never treated as empty.
journal_cur() {
  local f="$PROMOTE_DIR/state.json"
  if [ ! -e "$f" ]; then echo '{}'; return 0; fi
  jq -cse 'if length == 1 and (.[0] | type) == "object" then .[0] else error("bad") end' "$f" 2>/dev/null ||
    die "journal: $f is not one JSON object; stop for the owner"
}

# journal_next <jq-filter> [jq args...]: the current state passed through the
# filter, on stdout; dies if either step fails.
journal_next() {
  local cur filter="$1"; shift
  cur="$(journal_cur)" || exit 1
  jq -c "$@" "$filter" <<< "$cur" 2>/dev/null || die "journal: cannot update the state"
}

# journal_set <phase> <json-object>: merge <json-object> into the state (deep
# merge; arrays are replaced) and record <phase>.
journal_set() {
  local next
  [ "$(jq -cs 'length == 1 and (.[0] | type) == "object"' <<< "$2" 2>/dev/null)" = true ] ||
    die "journal: '$2' is not one JSON object"
  next="$(journal_next '(. * $patch) + {phase: $phase}' --arg phase "$1" --argjson patch "$2")" || exit 1
  journal_write "$next"
}

# journal_get <jq-path>: one value from the state, raw.
journal_get() {
  local cur
  cur="$(journal_cur)" || exit 1
  jq -r "$1" <<< "$cur"
}

# intent <op> <instance>: record that <op> is about to be sent for <instance>.
intent() {
  local next
  next="$(journal_next '.intents = ((.intents // []) + [{kind: "intent", op: $op, instance: $i, at: $at}])' \
    --arg op "$1" --arg i "$2" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)")" || exit 1
  journal_write "$next"
}

# answer <op> <instance> <http-code> <body-digest>: record the answer to <op>.
answer() {
  local next
  next="$(journal_next '.intents = ((.intents // []) + [{kind: "answer", op: $op, instance: $i, code: ($code | tonumber? // $code), body: $body, at: $at}])' \
    --arg op "$1" --arg i "$2" --arg code "$3" --arg body "$4" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)")" || exit 1
  journal_write "$next"
}

# --- bindings --------------------------------------------------------------------

# bind_tools: the tools the promotion relies on are present, and sqlite3 can
# back up a database it opens read-only through a URI (step 5's backup).
bind_tools() {
  local t probe
  for t in jq curl sqlite3 flock sha256sum python3; do
    command -v "$t" >/dev/null 2>&1 || die "$t is not on PATH"
  done
  probe="$(mktemp -d)"
  if ! { sqlite3 "$probe/src.db" 'CREATE TABLE t(x); INSERT INTO t VALUES (1);' &&
         sqlite3 "file:$probe/src.db?mode=ro" ".backup $probe/copy.db" &&
         [ "$(sqlite3 "$probe/copy.db" 'PRAGMA integrity_check; SELECT count(*) FROM t;' | tr '\n' ' ')" = "ok 1 " ]; } >/dev/null 2>&1; then
    rm -rf "$probe"
    die "sqlite3 cannot back up a database opened read-only by URI (file:<db>?mode=ro, .backup)"
  fi
  rm -rf "$probe"
}

# bind_artifact <builds-dir> <sha> <approved-digest>: the server binary of
# build <sha> hashes to its one line in the build's kept SHA256SUMS and to the
# digest the owner approved. Prints the digest.
bind_artifact() {
  local d="$1/$2" approved="$3" dg
  [[ "$approved" =~ ^[0-9a-f]{64}$ ]] || die "the approved digest must be a lowercase sha256 (64 hex)"
  [ -f "$d/arbitron" ] || die "build $2 has no server binary"
  [ -f "$d/SHA256SUMS" ] || die "build $2 has no kept SHA256SUMS"
  dg="$(sha256sum < "$d/arbitron" | cut -d' ' -f1)"
  [ "$(grep -c '  arbitron$' "$d/SHA256SUMS")" = 1 ] && grep -qxF "$dg  arbitron" "$d/SHA256SUMS" ||
    die "build $2's server binary does not match its one line in the kept SHA256SUMS"
  [ "$dg" = "$approved" ] || die "build $2's server binary ($dg) is not the approved build ($approved)"
  echo "$dg"
}

# bind_canaries <builds-dir> <sha>: build <sha> is the active build (its
# active.json names it and its BUILD.json unchanged), and its canary reports
# include a passing post-deploy run and a passing timer run, strictly later
# by the second, both of the current activation and naming that sha and
# build. Report names start with their UTC time (YYYYMMDDTHHMMSSZ).
bind_canaries() {
  local b="$1" sha="$2" build act snap
  build="$(sha256sum < "$b/$sha/BUILD.json" | cut -d' ' -f1)" || die "build $sha has no BUILD.json"
  # One snapshot of the activation, checked again once the reports are read:
  # a redeploy in between fails the binding instead of crediting the old pair.
  snap="$(cat "$b/active.json" 2>/dev/null)" || die "dev has no active build (active.json)"
  jq -e --arg sha "$sha" --arg b "$build" '.sha == $sha and .build == $b and (.activation | type == "string" and length > 0)' \
    <<< "$snap" >/dev/null 2>&1 || die "build $sha is not the active build on dev (active.json)"
  act="$(jq -r .activation <<< "$snap")"
  local f t first_post="" pass by
  for f in "$b/$sha"/canary/*.json; do
    [ -f "$f" ] || continue
    t="$(basename "$f")"; t="${t:0:16}"
    [[ "$t" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || continue
    jq -e --arg sha "$sha" --arg b "$build" --arg act "$act" \
      '.pass == true and .sha == $sha and .build == $b and .activation == $act' "$f" >/dev/null 2>&1 || continue
    by="$(jq -r .started_by "$f")"
    if [ "$by" = post-deploy ] && { [ -z "$first_post" ] || [[ "$t" < "$first_post" ]]; }; then first_post="$t"; fi
  done
  [ -n "$first_post" ] || die "build $sha has no passing post-deploy canary of its current activation"
  pass=""
  for f in "$b/$sha"/canary/*.json; do
    [ -f "$f" ] || continue
    t="$(basename "$f")"; t="${t:0:16}"
    [[ "$t" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] && [[ "$t" > "$first_post" ]] || continue
    jq -e --arg sha "$sha" --arg b "$build" --arg act "$act" \
      '.pass == true and .sha == $sha and .build == $b and .activation == $act and .started_by == "timer"' "$f" >/dev/null 2>&1 && pass=1
  done
  [ -n "$pass" ] || die "build $sha has no passing timer canary of its current activation after its post-deploy canary"
  [ "$(cat "$b/active.json" 2>/dev/null)" = "$snap" ] || die "dev's activation changed while its canaries were read; run again"
}

# bind_rehearsal <digest>: dev has a passing dry-run record for exactly this
# binary digest, of dev's current activation and completed strictly after it
# (a redeploy of the same bytes is a new activation, and its old rehearsals
# no longer count). Records are the regular files rehearsals/<id>.json; a
# link or any other name is ignored. Prints the rehearsal id.
# is_utc_stamp <s>: s is a timestamp as the writers emit it (date -u
# +%Y-%m-%dT%H:%M:%SZ); date -d would read "" or "today" as a time.
is_utc_stamp() { [[ "$1" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; }

bind_rehearsal() {
  local dg="$1" snap act at f id done_at best="" best_at=""
  snap="$(cat "$ARB_DEV_ROOT/builds/active.json" 2>/dev/null)" || die "dev has no active build (active.json)"
  # One JSON object per record: jq reads every value in a file, and the
  # last one would decide.
  read -r act at <<< "$(jq -sr 'if length == 1 then "\(.[0].activation // "" | tostring) \(.[0].activated_at // "" | tostring)" else "" end' <<< "$snap" 2>/dev/null)"
  [ -n "$act" ] && is_utc_stamp "$at" && at="$(date -u -d "$at" +%s 2>/dev/null)" ||
    die "dev's active build names no activation and time (active.json)"
  for f in "$ARB_DEV_ROOT"/rehearsals/*.json; do
    [ -f "$f" ] && [ ! -L "$f" ] || continue
    id="$(basename "$f" .json)"
    done_at="$(jq -sr --arg dg "$dg" --arg act "$act" --arg id "$id" \
      'if length == 1 and (.[0] | type == "object" and .pass == true and .digest == $dg and .activation == $act
         and .rehearsal == $id and (.completed_at | type == "string")) then .[0].completed_at else error end' \
      "$f" 2>/dev/null)" || continue
    is_utc_stamp "$done_at" && done_at="$(date -u -d "$done_at" +%s 2>/dev/null)" || continue
    [ "$done_at" -gt "$at" ] || continue
    if [ -z "$best" ] || [ "$done_at" -gt "$best_at" ]; then best="$id" best_at="$done_at"; fi
  done
  [ -n "$best" ] || die "no passing rehearsal of $dg on dev's current activation (run: arbdev.sh rehearse --approve $dg)"
  [ "$(cat "$ARB_DEV_ROOT/builds/active.json" 2>/dev/null)" = "$snap" ] || die "dev's activation changed while its rehearsals were read; run again"
  printf '%s\n' "$best"
}

# --- the flag --------------------------------------------------------------------

# The hold flag path is resolved exactly as the server resolves it, or not at
# all: anything this script cannot establish dies as "unresolved", which is
# never the same as a flag proven absent (printed as nothing).
#   - config file: --config in ExecStart, else ARBITRON_CONFIG, else
#     $HOME/.arbitron/config.yaml (cmd/arbitron/configpath.go);
#   - then any ARBITRON_<x> variable whose lowercased <x> is
#     queue_holdflagpath overrides the file, even when empty
#     (adapter/config/loader.go);
#   - the unit's environment is Environment=, then each EnvironmentFile= in
#     order overriding it (systemd).
unresolved() { die "cannot establish the server's hold flag path: $*; stop for the owner"; }

# server_settings <pid> <server-digest> <resolver> <start-epoch>: the running
# server <pid>'s settings, as its own loader resolves them. Prints the JSON
# of `arbitron config resolve`, or dies. All of these must hold:
#   - /proc/<pid>/exe hashes to <server-digest>, started as `... serve [args]`;
#   - the process shares this script's mount namespace and root, so every
#     path names the same file for both;
#   - <resolver> (the approved build) runs `config resolve` with the
#     process's arguments after `serve`, its environment and its working
#     directory, and does not refuse; the server's own loader decides, and
#     this script parses no config and no environment. exec_as_server hands
#     the resolver the process's own environment block, byte for byte and in
#     its order (no shell rebuilds it, and none of it is ever an argument);
#     resolve's words are not repeated (they may name a path the server's
#     environment chose);
#   - no reported string holds a newline or a NUL (command substitution
#     drops a NUL), and the config is an absolute path whose every link hop
#     predates <start-epoch> (config_walk).
server_settings() {
  local pid="$1" dg="$2" resolver="$3" start="$4" P="${PROMOTE_PROC:-/proc}" args out cfg
  [[ "$dg" =~ ^[0-9a-f]{64}$ ]] || unresolved "no server digest to bind the running server to"
  [ "$(sha256sum < "$P/$pid/exe" 2>/dev/null | cut -d' ' -f1)" = "$dg" ] ||
    unresolved "the running server (pid $pid) is not the expected server binary"
  mapfile -d '' -t args < "$P/$pid/cmdline" || unresolved "cannot read the running server's arguments"
  [ -r "$P/$pid/environ" ] || unresolved "cannot read the running server's environment"
  [ "${args[1]:-}" = serve ] || unresolved "the running server was not started as 'arbitron serve'"
  [ -n "$(readlink "$P/$pid/ns/mnt" 2>/dev/null)" ] && [ "$(readlink "$P/$pid/ns/mnt")" = "$(readlink /proc/self/ns/mnt)" ] ||
    unresolved "the running server is in another mount namespace than this script"
  # The kernel names a chrooted process's root by the path it entered,
  # even a bind mount of / (same device and inode, other mounts beneath).
  # Its bytes are compared whole: $( ) would strip a trailing newline.
  local root; root="$(readlink "$P/$pid/root" 2>/dev/null && printf x)"
  [ "$root" = $'/\nx' ] || unresolved "the running server's root is not / (it runs under a chroot)"
  [ "$(stat -L -c %d:%i -- "$P/$pid/root" 2>/dev/null)" = "$(stat -L -c %d:%i -- /)" ] ||
    unresolved "the running server has another root than this script"
  out="$(exec_as_server "$P/$pid" "$resolver" 2>/dev/null)" ||
    unresolved "config resolve refused the running server's settings (run it as the server would, by hand, to see why)"
  jq -se 'length == 1 and (.[0] | type == "object")' <<< "$out" >/dev/null 2>&1 ||
    unresolved "config resolve did not print one JSON object"
  jq -e '[.. | strings | select(test("\n"))] | length == 0' <<< "$out" >/dev/null ||
    unresolved "a resolved setting contains a newline"
  jq -e '[.. | strings | select(test("\u0000"))] | length == 0' <<< "$out" >/dev/null ||
    unresolved "a resolved setting contains a NUL"
  cfg="$(jq -r '.config' <<< "$out")"
  [[ "$cfg" == /* ]] || unresolved "the config path $cfg is relative to the server's working directory"
  config_walk "$cfg" "$start" >/dev/null || exit 1
  printf '%s\n' "$out"
}

# exec_as_server <proc-dir> <resolver>: runs `<resolver> config resolve` with
# the arguments after `serve` from <proc-dir>/cmdline, exactly the
# environment block in <proc-dir>/environ (repeats, order and names no shell
# could hold, all kept), in <proc-dir>/cwd. execve(2) is called directly:
# a shell would rebuild the environment, and env(1) would put it on a
# command line.
exec_as_server() {
  python3 -I -c '
import ctypes, os, sys
d, res = sys.argv[1], os.fsencode(sys.argv[2])
with open(d + "/environ", "rb") as f: env = f.read().split(b"\0")[:-1]
with open(d + "/cmdline", "rb") as f: args = f.read().split(b"\0")[:-1]
os.chdir(d + "/cwd")
def block(xs):
    return (ctypes.c_char_p * (len(xs) + 1))(*xs, None)
libc = ctypes.CDLL(None, use_errno=True)
libc.execve(res, block([res, b"config", b"resolve"] + args[2:]), block(env))
sys.exit(127)
' "$1" "$2"
}

# proc_start_ticks <proc-dir>: the process's start time since boot, in clock
# ticks (field 22 of stat; the fields after the last ')' start at field 3,
# since the command name may hold spaces and parentheses).
proc_start_ticks() {
  local s f
  s="$(cat -- "$1/stat" 2>/dev/null)" || return 1
  read -r -a f <<< "${s##*) }"
  [[ "${f[19]:-}" =~ ^[0-9]+$ ]] || return 1
  printf '%s\n' "${f[19]}"
}

# db_identity: reads a path on stdin (never an argument: the path is the
# server's setting) and opens it once, without blocking (a FIFO never
# hangs it). It prints device:inode of that one open file if it is a
# regular file that begins with the SQLite database header, so the identity and
# the contents are the same file's. Exit 2: it cannot be opened; 3: it is
# not a SQLite database.
db_identity() {
  python3 -I -c '
import os, stat, sys
p = sys.stdin.buffer.read()
try:
    fd = os.open(p, os.O_RDONLY | os.O_NONBLOCK | os.O_NOCTTY)
except OSError:
    sys.exit(2)
st = os.fstat(fd)
if not stat.S_ISREG(os.fstat(fd).st_mode) or os.pread(fd, 16, 0) != b"SQLite format 3\0":
    sys.exit(3)
print("%d:%d" % (st.st_dev, st.st_ino))
'
}

# env_sets_flag <environ-file>: 0 if one entry names the hold flag as the
# loader reads names (the exact prefix ARBITRON_ stripped, the rest
# lowercased with _ as a dot; adapter/config/loader.go), 1 if none does, 2
# if the environment cannot be read whole (an open or read error). The bytes
# are read in python: a shell read cannot tell an I/O error from the end,
# and a final entry need not end in a NUL. The rest of the name is matched
# ASCII-only, never by a locale's lowercasing; no value is ever an argument.
env_sets_flag() {
  python3 -I -c '
import re, sys
try:
    with open(sys.argv[1], "rb") as f:
        data = f.read()
except BaseException:
    sys.exit(2)
for e in data.split(b"\0"):
    n = e.split(b"=", 1)[0]
    if n.startswith(b"ARBITRON_") and re.fullmatch(rb"queue[_.]holdflagpath", n[9:], re.I):
        sys.exit(0)
sys.exit(1)
' "$1"
}

# server_started <show>: the unit's ExecMainStartTimestamp, in epoch seconds.
server_started() {
  local ts
  ts="$(sed -n 's/^ExecMainStartTimestamp=//p' <<< "$1")"
  # date -d "" is midnight today, and n/a means systemd has no record.
  case "$ts" in ""|n/a) unresolved "cannot read when the running server started" ;; esac
  date -d "$ts" +%s 2>/dev/null || unresolved "cannot read when the running server started"
}

# config_walk <config> <start-epoch>: the file the running server read as
# <config>, walked hop by hop through its links (at most 40): only a hop's
# last component may be a link (a directory link switched since the start
# would select another file unseen), and each hop, and the file itself,
# predates the start. The server shares this script's mount namespace and
# root (server_settings), so the host's view is its view. Prints it.
config_walk() {
  local cfg="$1" start="$2" hop="$1" hops=0 t
  while :; do
    [ "$(readlink -f -- "$(dirname -- "$hop")")" = "$(dirname -- "$hop")" ] ||
      unresolved "the config path $hop passes through a link or a .. in its directory; name the real directory"
    file_predates "$hop" "$start" lstat || exit 1
    [ -L "$hop" ] || break
    hops=$((hops + 1)); [ "$hops" -le 40 ] || unresolved "the config path $cfg passes through too many links"
    # Keep the target's bytes: $( ) would strip a trailing newline and pick
    # another file.
    t="$(readlink -- "$hop" && printf x)" || unresolved "cannot read the link $hop"
    t="${t%x}"; t="${t%$'\n'}"
    case "$t" in *$'\n'*) unresolved "the link $hop names a target with a newline" ;; esac
    case "$t" in /*) ;; *) t="$(dirname -- "$hop")/$t" ;; esac
    hop="$t"
  done
  file_predates "$hop" "$start" stat || exit 1
  printf '%s\n' "$hop"
}

# bind_server <unit> <server-digest> <expected-flag> <resolver> [first]: the
# unit's running server, bound. All of these must hold, or it dies:
#   - the unit runs (MainPID > 0), and server_settings binds its settings
#     through <resolver>'s `config resolve` (its binary, arguments,
#     environment and working directory; one mount namespace and root; a
#     config that predates its start);
#   - the hold flag it resolves is <expected-flag> (check_flag_path); with
#     `first`, it resolves none and its environment sets no flag variable
#     (the config line the first promotion writes must decide);
#   - database.path is absolute and plain, and the server holds that file
#     open (device and inode, through its own descriptor);
#   - it serves no TLS directly, and its port is held (only) by the server,
#     on a loopback or any address, in this script's network namespace, and
#     its API health answers ok there.
# Prints {pid, port, flag, config, db: {path, id}} as JSON.
bind_server() {
  local unit="$1" dg="$2" want="$3" resolver="$4" first="${5:-}" P="${PROMOTE_PROC:-/proc}" show pid start ticks rj flag cfg db id f held="" port host e
  show="$("$SYSTEMCTL" show "$unit" -p MainPID -p ExecMainStartTimestamp)" || die "cannot read unit $unit"
  pid="$(sed -n 's/^MainPID=//p' <<< "$show")"
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || die "unit $unit is not running (no main process)"
  start="$(server_started "$show")" || exit 1
  ticks="$(proc_start_ticks "$P/$pid")" || die "cannot read when the running server's process started"
  # Held open, unread, until the binding ends: this descriptor stays the
  # process's own, so if it exits, reading fails even under a reused pid.
  local sfd s; exec {sfd}< "$P/$pid/stat" || die "cannot read when the running server's process started"
  rj="$(server_settings "$pid" "$dg" "$resolver" "$start")" || exit 1
  flag="$(jq -r '.queue.holdflagpath' <<< "$rj")"
  if [ "$first" = first ]; then
    # A first promotion's server runs unheld: it names no flag yet, and the
    # flag it will name is the prospective one, written in its config. A
    # flag variable in its environment (even empty) would override that.
    [ -z "$flag" ] || die "a first promotion's server already names a hold flag"
    local r=0; env_sets_flag "$P/$pid/environ" || r=$?
    case "$r" in
      0) die "a first promotion's server environment sets the hold flag (empty or not)" ;;
      1) ;;
      *) die "cannot read the server's environment to check it sets no hold flag" ;;
    esac
    flag="$want"
  fi
  check_flag_path "$flag" "$want"
  cfg="$(jq -r '.config' <<< "$rj")"
  db="$(jq -r '.database.path' <<< "$rj")"
  [[ "$db" == /* ]] || die "the server's database.path is not absolute"
  case "$db/" in */../*|*/./*|*//*) die "the server's database.path is not a plain path" ;; esac
  local rc=0; id="$(printf '%s' "$db" | db_identity)" || rc=$?
  case "$rc" in
    0) ;;
    2) die "cannot find the server's database (database.path)" ;;
    *) die "the server's database.path is not a SQLite database (a WAL, journal or other file)" ;;
  esac
  for f in "$P/$pid"/fd/*; do [ "$(stat -L -c %d:%i -- "$f" 2>/dev/null)" = "$id" ] && held=1; done
  [ -n "$held" ] || die "the running server does not hold its database.path open (replaced, or moved aside)"
  jq -e '.server.tls == false' <<< "$rj" >/dev/null || die "the running server serves TLS directly; this version probes plain HTTP"
  host="$(jq -r '.server.host' <<< "$rj")"; port="$(jq -r '.server.port' <<< "$rj")"
  [[ "$port" =~ ^[1-9][0-9]{0,4}$ ]] && [ "$port" -le 65535 ] || die "the server's port '$port' is not a port"
  case "$host" in ""|127.0.0.1|localhost|0.0.0.0) ;; *) die "the server's host is not loopback or any address" ;; esac
  # The port table and /health must be the same network's: the server's
  # namespace is this script's.
  local ns me
  ns="$(readlink "$P/$pid/ns/net" 2>/dev/null)" && me="$(readlink /proc/self/ns/net 2>/dev/null)" &&
    [ "$ns" = "$me" ] ||
    die "the running server is in another network namespace than this script"
  server_holds_port "$pid" "$port"
  # The API's health, not /health (the dashboard answers any path). It is
  # unauthenticated in local mode; org mode needs the promotion's token
  # (0053), so until then an org-mode server fails here.
  curl -q -sSf --noproxy '*' --max-time 10 "http://127.0.0.1:$port/api/v1/health" 2>/dev/null |
    jq -se 'length == 1 and .[0].status == "ok"' >/dev/null 2>&1 ||
    die "the running server does not answer its API health on port $port"
  # The answer must be this process's: the unit's main process is still
  # the one bound, and so is its start in clock ticks (a pid reused by a
  # restart starts later, even within systemd's whole second).
  # The whole record (a process name may hold a newline); a zombie (Z) or
  # dead (X) process is not the server.
  s=""; IFS= read -r -d '' -u "$sfd" s 2>/dev/null || true; exec {sfd}<&-
  read -r -a f <<< "${s##*) }"
  case "${f[0]:-}" in Z|X|"") s="" ;; esac
  [ "$("$SYSTEMCTL" show "$unit" -p MainPID -p ExecMainStartTimestamp)" = "$show" ] &&
    [ -n "$s" ] && [ "${f[19]:-}" = "$ticks" ] ||
    die "unit $unit's server changed while it was bound"
  # The paths come from resolve's JSON on stdin, never as arguments.
  jq -c --argjson pid "$pid" --argjson port "$port" --arg f "$flag" --arg id "$id" \
    '{pid: $pid, port: $port, flag: $f, config: .config, db: {path: .database.path, id: $id}}' <<< "$rj"
}

# server_holds_port <pid> <port>: <port> is listened on in the server's
# network namespace, on a loopback or any address, and every listener on it
# is one of the server's own sockets.
server_holds_port() {
  local P="${PROMOTE_PROC:-/proc}" f l inodes=" " hex
  local -a tables=("$P/$1/net/tcp")
  # A kernel without IPv6 has no tcp6 table; tcp is always there.
  [ ! -e "$P/$1/net/tcp6" ] || tables+=("$P/$1/net/tcp6")
  hex="$(printf '%04X' "$2")"
  for f in "$P/$1"/fd/*; do
    l="$(readlink "$f" 2>/dev/null)" || continue
    case "$l" in "socket:["*"]") l="${l#socket:[}"; inodes+="${l%]} " ;; esac
  done
  awk -v ino="$inodes" -v want="$hex" '
    FNR > 1 && $4 == "0A" { n = split($2, a, ":"); if (a[n] != want) next
      if (index(ino, " " $10 " ") == 0) other = 1
      else if (a[1] == "00000000" || a[1] == "0100007F" || a[1] == "00000000000000000000000000000000" || a[1] == "00000000000000000000000001000000") mine = 1 }
    END { exit !(mine && !other) }' "${tables[@]}" 2>/dev/null ||
    die "port $2 is not held (only) by the running server"
}

# exclusive_use <running|stopped> <main-pid|0> <unit> <system|user> <binary>
# <config> <database> <workspace-root> (decision 0042): nothing but the unit
# can start this server or touch its state.
# These are sanity checks, not the guarantee: a scan sees only literal
# paths and what it can read. Making the window exclusive is the owner's
# decision request (the design's "Exclusive use"); until it is answered,
# run against prod refuses.
#   - The launch path: no other system unit (service, socket, timer or
#     path), loaded or only installed, names the binary, the config, the
#     database or the workspace root (`systemctl cat`, drop-ins included).
#     A unit list or unit that cannot be read fails the check. User
#     managers are not asked (root has none to ask).
#   - The holders: every process in /proc, through its descriptors, its
#     working directory, its root and its file-backed mappings: the database,
#     its -wal and -shm (by device and inode), and any path under the
#     workspace root. While running, the only holder may be <main-pid>;
#     while stopped, there may be none. An unreadable entry fails the check.
# names_path <text> <path>: <text> names <path> whole: the path, or a path
# under it, and not a sibling that only shares its prefix
# (/bin/arbitron-exporter does not name /bin/arbitron).
names_path() {
  local rest="$1" tail
  while [[ "$rest" == *"$2"* ]]; do
    rest="${rest#*"$2"}"; tail="${rest:0:1}"
    [[ -z "$tail" || "$tail" == / || ! "$tail" =~ [[:alnum:]._~+-] ]] && return 0
  done
  return 1
}

exclusive_use() {
  local mode="$1" main="$2" unit="$3" mgr="$4" P="${PROMOTE_PROC:-/proc}" m names n body path own files loaded
  local -a paths=("$5" "$6" "$7" "$8")
  case "$mode:$main" in running:[1-9]*|stopped:0) ;; *) die "exclusive_use: bad mode $mode with pid $main" ;; esac
  m=system
  {
    # Skipped: units systemd cannot find (an absent optional dependency) and
    # masked ones (they cannot start); never one that is installed but
    # unreadable.
    files="$("$SYSTEMCTL" "--$m" list-unit-files --type=service,socket,timer,path --no-legend --plain 2>/dev/null)" &&
      loaded="$("$SYSTEMCTL" "--$m" list-units --all --type=service,socket,timer,path --no-legend --plain 2>/dev/null)" ||
      die "cannot list the $m units"
    names="$( { awk '$2 != "masked" { print $1 }' <<< "$files"
                awk '$2 != "not-found" && $2 != "masked" { print $1 }' <<< "$loaded"; } | sort -u)"
    # The unit's own names (its aliases) are the unit.
    own=" $("$SYSTEMCTL" "--$m" show -p Names "$unit" 2>/dev/null | sed -n 's/^Names=//p') "
    [[ "$own" == *" $unit "* ]] || die "cannot read the $m unit $unit's names"
    while IFS= read -r n; do
      [ -n "$n" ] || continue
      [ "$mgr" != "$m" ] || [[ "$own" != *" $n "* ]] || continue
      body="$("$SYSTEMCTL" "--$m" cat "$n" 2>/dev/null)" || die "cannot read the $m unit $n"
      for path in "${paths[@]}"; do
        ! names_path "$body" "$path" || die "the $m unit $n also names $path: another launch path"
      done
    done <<< "$names"
  }
  local ws ids=" " f id e pid t line mp
  ws="$(readlink -f -- "$8")" || die "cannot resolve the workspace root $8"
  id="$(stat -L -c %d:%i -- "$7" 2>/dev/null)" || die "cannot find the database $7"
  ids+="$id "
  for f in "$7-wal" "$7-shm"; do
    id="$(stat -L -c %d:%i -- "$f" 2>/dev/null)" && ids+="$id "
  done
  under() { [ "$1" = "$ws" ] || [[ "$1" == "$ws"/* ]]; }
  holds() {
    # Stopped means main is 0, which is never a pid: no holder is allowed.
    [ "$1" = "$main" ] && return 0
    die "pid $1 holds $2 (only the server may, and only while it runs)"
  }
  for e in "$P"/[0-9]*; do
    pid="${e##*/}"
    [[ "$pid" =~ ^[0-9]+$ ]] || continue
    [ -e "$e" ] || continue
    [ -r "$e" ] && [ -x "$e" ] && [ -r "$e/maps" ] && [ -r "$e/fd" ] && [ -x "$e/fd" ] ||
      { [ -e "$e" ] || continue; die "cannot read process entry pid $pid: run as root, or stop for the owner"; }
    for f in "$e"/fd/*; do
      t="$(readlink -- "$f" 2>/dev/null)" || continue
      under "$t" && holds "$pid" "$t under the workspace root"
      id="$(stat -L -c %d:%i -- "$f" 2>/dev/null)" || continue
      [[ "$ids" == *" $id "* ]] && holds "$pid" "the database ($t)"
    done
    for f in cwd root; do
      t="$(readlink -- "$e/$f" 2>/dev/null)" || continue
      under "$t" && holds "$pid" "its $f $t under the workspace root"
    done
    while IFS= read -r line; do
      mp="$(awk '{ $1 = $2 = $3 = $4 = $5 = ""; sub(/^ +/, ""); print }' <<< "$line")"
      mp="${mp% (deleted)}"
      [[ "$mp" == /* ]] || continue
      under "$mp" && holds "$pid" "a mapping of $mp under the workspace root"
      id="$(stat -L -c %d:%i -- "$mp" 2>/dev/null)" || continue
      [[ "$ids" == *" $id "* ]] && holds "$pid" "a mapping of the database ($mp)"
    done < "$e/maps"
  done
  return 0
}

# file_predates <file> <epoch> <lstat|stat>: <file>'s mtime and ctime (of the
# link itself, or of what it names) are before <epoch>, by whole seconds.
file_predates() {
  local m t
  if [ "$3" = lstat ]; then m="$(stat -c '%Y %Z' -- "$1")"; else m="$(stat -L -c '%Y %Z' -- "$1")"; fi ||
    unresolved "cannot read $1"
  for t in $m; do
    if [ "$t" -gt "$2" ]; then unresolved "$1 changed after the running server started; it may not be what the server uses"; fi
    if [ "$t" = "$2" ]; then unresolved "$1 changed in the same second the running server started; restart the server once more so the order is certain"; fi
  done
}

# check_flag_path <path> <expected>: <path> is absolute, has no literal ~, and
# is exactly <expected> (the path the dispatcher and orchestrators watch).
check_flag_path() {
  case "$1" in
    *"~"*) die "the hold flag path has a literal ~; it must be absolute" ;;
    /*) ;;
    *) die "the hold flag path is not absolute" ;;
  esac
  [ "$1" = "$2" ] || die "the hold flag path is not $2, the path the orchestrators watch"
}

# first_promotion_gate <hold-report> <running-digest> <first-digest>
# <prospective-flag> <expected-flag>: the one promotion that runs without the
# server hold is gated positively. The server answers configured: false (a
# boolean, nothing else), the running binary is exactly the digest the owner
# named with --first-promotion, and the flag line the promotion will write
# passes the flag rules (the line to be written, not the absent one).
first_promotion_gate() {
  jq -se 'length == 1 and (.[0] | type == "object" and .configured == false)' <<< "$1" >/dev/null 2>&1 ||
    die "not a first promotion: the server does not answer configured: false"
  [[ "$3" =~ ^[0-9a-f]{64}$ ]] || die "--first-promotion needs the running binary's sha256 digest"
  [ "$2" = "$3" ] || die "the running binary is not the digest named by --first-promotion"
  check_flag_path "$4" "$5"
}

# flag_create <path> <promotion-id> <build> <reason>: record the flag, then
# create it exclusively (never replacing a file, directory or link at the
# path), then record that it exists. A journal that already records a flag
# refuses: a retry must never overwrite the digest of a flag it may own.
flag_create() {
  local path="$1" body tmp dg phase
  [ "$(journal_get '.flag // empty')" = "" ] || die "this promotion's journal already records a hold flag; stop for the owner"
  if [ -e "$path" ] || [ -L "$path" ]; then die "a hold flag already exists at $path; never replacing it"; fi
  body="$(jq -cn --arg by "${USER:-$(id -un)}" --arg reason "$4" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    --arg build "$3" --arg id "$2" '{by: $by, reason: $reason, started_at: $at, build: $build, promotion_id: $id}')"
  dg="$(printf '%s\n' "$body" | sha256sum | cut -d' ' -f1)"
  phase="$(journal_get '.phase // "hold"')" || exit 1
  journal_set "$phase" "$(jq -cn --arg p "$path" --arg id "$2" --arg d "$dg" \
    '{flag: {path: $p, promotion_id: $id, digest: $d, created: false}}')"
  tmp="$(mktemp "$(dirname "$path")/.flag.XXXXXX")" || die "cannot create a temporary flag beside $path"
  printf '%s\n' "$body" > "$tmp" && sync "$tmp" || { rm -f "$tmp"; die "cannot write the temporary flag"; }
  if ! ln -T "$tmp" "$path" 2>/dev/null; then
    rm -f "$tmp"
    die "a hold flag already exists at $path; never replacing it"
  fi
  rm -f "$tmp"
  sync "$(dirname "$path")" || die "cannot sync $(dirname "$path")"
  journal_set "$phase" '{"flag": {"created": true}}'
}

# flag_remove_own <path> <promotion-id>: remove the flag only when <path> is
# the one this promotion's journal recorded, it is a regular file carrying
# <promotion-id> and exactly the bytes this promotion wrote (read through one
# open descriptor), and the path still names that same file (device and
# inode) just before it is unlinked. A flag replaced by hand in the last
# instant between that check and the unlink is the residual window the
# exclusive-use decision covers.
flag_remove_own() {
  local path="$1" fd meta snap dg id
  [ "$path" = "$(journal_get '.flag.path // empty')" ] || die "$path is not the hold flag this promotion recorded; leaving it"
  [ -f "$path" ] && [ ! -L "$path" ] || die "no hold flag at $path to remove (or it is not a regular file)"
  exec {fd}< "$path" || die "cannot open the hold flag $path"
  # Identity plus size and change time, from the open file; the raw bytes
  # copied once and both the digest and the id read from that copy.
  meta="$(stat -L -c '%d:%i:%s:%Z.%z' "/proc/self/fd/$fd")"
  snap="$(mktemp)" || { exec {fd}<&-; die "cannot snapshot the hold flag"; }
  cat <&"$fd" > "$snap" || { rm -f "$snap"; exec {fd}<&-; die "cannot read the hold flag $path"; }
  dg="$(sha256sum < "$snap" | cut -d' ' -f1)"
  id="$(jq -r .promotion_id < "$snap" 2>/dev/null)"
  rm -f "$snap"
  if [ "$id" != "$2" ]; then
    exec {fd}<&-; die "the hold flag at $path is not this promotion's ($2); leaving it"
  fi
  if [ "$dg" != "$(journal_get .flag.digest)" ]; then
    exec {fd}<&-; die "the hold flag at $path changed since this promotion wrote it; leaving it"
  fi
  if [ "$(stat -c '%d:%i:%s:%Z.%z' "$path" 2>/dev/null)" != "$meta" ]; then
    exec {fd}<&-; die "the hold flag at $path was replaced or written while it was checked; leaving it"
  fi
  if ! rm -- "$path"; then
    exec {fd}<&-; die "cannot remove the hold flag $path"
  fi
  exec {fd}<&-
  sync "$(dirname "$path")" || die "cannot sync $(dirname "$path")"
}

# --- dev (dry-run only) -------------------------------------------------------------
# Dev's address is never taken from a setting. It is derived from the
# listening socket of the dev container's own `arbitron serve` (read through
# /proc), whose binary must hash to the approved digest. dev_bind records
# that server (DEV_PID, DEV_PORT, DEV_DIGEST), and every request goes through
# dev_req, which checks before and after it that the container's server is
# still that process, still runs the approved bytes and alone holds the port.

DOCKER="${PROMOTE_DOCKER:-docker}"
PROC="${ARB_PROC:-/proc}"
DEV_HOME=/home/arbitron
DEV_CONFIG="$DEV_HOME/.arbitron/config.yaml"
DEV_PID="" DEV_PORT="" DEV_DIGEST=""
# The dev container, by name until the preconditions bind its immutable id;
# from then on every inspect, stop and start names that id.
DEV_CTR=arbitron-dev

# dev_server_pid: the one `arbitron serve` among the children of the dev
# container's init.
dev_server_pid() {
  local init kids k a0 a1 found=""
  init="$("$DOCKER" inspect -f '{{.State.Pid}}' "$DEV_CTR" 2>/dev/null)" || die "cannot read the dev container's process"
  [[ "$init" =~ ^[1-9][0-9]*$ ]] || die "the dev container is not running"
  kids="$(cat "$PROC/$init"/task/*/children 2>/dev/null || true)"
  for k in $kids; do
    { IFS= read -r -d '' a0 && IFS= read -r -d '' a1; } < "$PROC/$k/cmdline" 2>/dev/null || continue
    if [ "$(basename "$a0")" = arbitron ] && [ "$a1" = serve ]; then
      [ -z "$found" ] || die "more than one arbitron serve in the dev container"
      found="$k"
    fi
  done
  [ -n "$found" ] || die "no arbitron serve process in the dev container"
  echo "$found"
}

# dev_server_is <pid> <digest>: <pid> shares this host's network namespace
# and its executable hashes to <digest> (the approved bytes, not whatever is
# staged now).
dev_server_is() {
  local ns
  ns="$(readlink "$PROC/$1/ns/net" 2>/dev/null)" && [ "$ns" = "$(readlink "$PROC/self/ns/net" 2>/dev/null)" ] ||
    die "the dev server is not in this host's network namespace"
  [ "$(sha256sum < "$PROC/$1/exe" 2>/dev/null | cut -d' ' -f1)" = "$2" ] ||
    die "the dev server's binary is not the approved build ($2)"
}

# dev_listen_port <pid>: the TCP port <pid> listens on that takes IPv4
# loopback (0.0.0.0, 127.0.0.1 or ::), held by no other socket. With PORT
# set (the rehearsal passes dev's port) it must be one of those; otherwise
# there must be exactly one.
dev_listen_port() {
  local f l inodes=" " ports p
  for f in "$PROC/$1"/fd/*; do
    l="$(readlink "$f" 2>/dev/null)" || continue
    case "$l" in "socket:["*"]") l="${l#socket:[}"; inodes+="${l%]} " ;; esac
  done
  ports="$(awk -v ino="$inodes" '
    FNR > 1 && $4 == "0A" { n = split($2, a, ":"); p = a[n]
      if (index(ino, " " $10 " ") == 0) other[p] = 1
      else if (a[1] == "00000000" || a[1] == "0100007F" || a[1] == "00000000000000000000000000000000") lo[p] = 1 }
    END { for (p in lo) if (!(p in other)) print p }' "$PROC/$1/net/tcp" "$PROC/$1/net/tcp6" 2>/dev/null)" ||
    die "cannot read the dev server's sockets"
  if [ -n "${PORT:-}" ]; then
    [[ "$PORT" =~ ^[1-9][0-9]{0,4}$ ]] || die "PORT '$PORT' is not a port"
    p="$(printf '%04X' "$PORT")"
    grep -qx "$p" <<< "$ports" || die "port $PORT is not held (only) by the dev container's arbitron serve"
    echo "$PORT"; return 0
  fi
  [ "$(grep -c . <<< "$ports")" = 1 ] || die "the dev server does not listen on exactly one loopback port held only by it"
  printf '%d\n' "0x$ports"
}

# dev_verify: the container's server is still DEV_PID, runs DEV_DIGEST and
# alone holds DEV_PORT.
dev_verify() {
  [ -n "$DEV_PID" ] || die "no dev server bound"
  [ "$( (dev_server_pid) 2>/dev/null)" = "$DEV_PID" ] || die "the dev server changed; not sending to it"
  dev_server_is "$DEV_PID" "$DEV_DIGEST"
  [ "$( (dev_listen_port "$DEV_PID") 2>/dev/null)" = "$DEV_PORT" ] || die "dev's port $DEV_PORT is no longer held only by its server"
}

# dev_api <method> <url> [body]: one request; prints "<http-code> <body>"
# (000 when there is no answer). Never through a proxy or a curl config.
dev_api() {
  local out code
  out="$(mktemp)"
  code="$(curl -q --noproxy '*' -sS -m 10 -o "$out" -w '%{http_code}' -X "$1" \
    ${3+-H 'Content-Type: application/json' --data-binary "$3"} "$2" 2>/dev/null)" || code="${code:-000}"
  printf '%s %s' "$code" "$(cat "$out")"; rm -f "$out"
}

# dev_req <method> <path> [body]: dev_api to the bound server, verified
# before and after.
dev_req() {
  local r
  dev_verify
  r="$(dev_api "$1" "http://127.0.0.1:$DEV_PORT$2" "${@:3}")"
  dev_verify
  printf '%s' "$r"
}

# dev_bind <sha> <digest>: find the dev container's server, require it to
# run <digest> and listen alone on one loopback port, record it, and require
# its health to report build <sha>'s version. Run it directly (not in a
# command substitution) so the binding stays; again after every start.
dev_bind() {
  local r v pid port
  pid="$(dev_server_pid)" || exit 1
  dev_server_is "$pid" "$2"
  port="$(dev_listen_port "$pid")" || exit 1
  DEV_PID="$pid" DEV_PORT="$port" DEV_DIGEST="$2"
  r="$(dev_req GET /api/v1/health)" || exit 1
  v="$(jq -r '.version // empty' <<< "${r#* }" 2>/dev/null)"
  [ "${r%% *}" = 200 ] || die "dev's server did not answer its health (${r%% *})"
  [ "$v" = "main-${1:0:12}" ] || die "dev's server reports version '$v', not build $1's (main-${1:0:12})"
}

# dev_endpoint <sha> <digest>: dev_bind, printing the endpoint.
dev_endpoint() { dev_bind "$1" "$2"; echo "http://127.0.0.1:$DEV_PORT"; }


# dev_container_ok: the dev container runs the image arbdev.sh picks (the
# local layer when <root>/local-image/Dockerfile exists), with its builds and
# home mounts bound to this root's.
dev_container_ok() {
  local want img src d
  if [ -f "$ARB_DEV_ROOT/local-image/Dockerfile" ]; then want=arbitron-dev-tools:local; else want=arbitron-dev-tools:latest; fi
  img="$("$DOCKER" inspect -f '{{.Config.Image}}' "$DEV_CTR" 2>/dev/null)" || die "cannot inspect the dev container"
  [ "$img" = "$want" ] || die "the dev container runs image '$img', not $want"
  for d in /opt/arbitron/builds:builds "$DEV_HOME:home"; do
    src="$("$DOCKER" inspect -f "{{range .Mounts}}{{if eq .Destination \"${d%%:*}\"}}{{.Source}}{{end}}{{end}}" "$DEV_CTR" 2>/dev/null)" ||
      die "cannot inspect the dev container's mounts"
    [ -n "$src" ] && { [ "$src" = "$ARB_DEV_ROOT/${d#*:}" ] || [ "$src" = "$(cd "$ARB_DEV_ROOT/${d#*:}" && pwd -P)" ]; } ||
      die "the dev container's ${d%%:*} mount is '$src', not this root's ${d#*:}"
  done
}

# yaml_db_path <config>: database.path from dev's config, strictly: one plain
# block `database:` section, one `  path:` line in it, a quoted or plain
# scalar. Anything else dies.
yaml_db_path() { yaml_scalar "$1" database path only; }

# yaml_scalar <config> <section> <key> [only]: the value of <section>.<key>,
# from one plain block `<section>:` section holding exactly one `  <key>:`
# line (with `only`, holding nothing else). The value is plain, or quoted
# with no escape; any other form dies.
yaml_scalar() {
  local c="$1" sec="$2" key="$3" body lines line
  body="$(cat -- "$c" 2>/dev/null)" || die "cannot read the config $c"
  [ "$(grep -ciE "^[\"']?${sec}[\"']?[[:space:]]*:" <<< "$body" || true)" = 1 ] &&
    grep -qE "^$sec:[[:space:]]*(#.*)?\$" <<< "$body" || die "$c has no single plain $sec: section"
  lines="$(awk -v s="$sec" '$0 ~ "^" s ":[ \t]*(#.*)?$" { d = 1; next } /^[^ \t#]/ { d = 0 } d && /^[ \t]+[^ \t#]/' <<< "$body")"
  if [ "${4:-}" = only ]; then
    [ "$(grep -c . <<< "$lines")" = 1 ] && [[ "$lines" == "  $key:"* ]] || die "$c's $sec: section is not exactly one $key line"
    line="$lines"
  else
    line="$(grep -E "^  $key:" <<< "$lines" || true)"
    [ "$(grep -c . <<< "$line")" = 1 ] || die "$c's $sec: section does not have exactly one $key line"
    ! grep -qiE "^[[:space:]]+[\"']?${key}[\"']?[[:space:]]*:" <<< "$(grep -vE "^  $key:" <<< "$lines")" ||
      die "$c's $sec: section names $key more than once"
  fi
  line="${line#  "$key":}"; line="${line#"${line%%[![:space:]]*}"}"
  if [[ "$line" =~ ^\"([^\"\\]*)\"[[:space:]]*(#.*)?$ ]] || [[ "$line" =~ ^\'([^\']*)\'[[:space:]]*(#.*)?$ ]] ||
     [[ "$line" =~ ^([^[:space:]\"\'\#\&\*\!\|\>\{\[][^[:space:]]*)([[:space:]]+#.*)?[[:space:]]*$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  else
    die "$c's $sec.$key is in a form this script does not parse"
  fi
}

# dev_database <pid>: the database the dev server <pid> uses. Its config is
# dev's own: `arbitron serve` with no arguments or exactly `--config
# $DEV_CONFIG` (as the image's entrypoint runs it), HOME the home mount, and
# no ARBITRON_CONFIG or ARBITRON_DATABASE* in its environment. The path in
# that config lies in the home mount; the file the server holds open on one
# of its descriptors is that host file (device and inode, read through the
# descriptor itself), and the path names it in the server's own view too.
# Prints {path, host, id} as JSON.
dev_database() {
  local pid="$1" args=() a env path host here there f held=""
  while IFS= read -r -d '' a; do args+=("$a"); done < "$PROC/$pid/cmdline" || true
  [ "${#args[@]}" -ge 2 ] || die "cannot read the dev server's command line"
  case "${#args[@]}:${args[*]:2}" in
    2:) ;;
    4:"--config $DEV_CONFIG") [ "${args[3]}" = "$DEV_CONFIG" ] || die "the dev server's --config is not $DEV_CONFIG" ;;
    3:"--config=$DEV_CONFIG") ;;
    *) die "the dev server is not a plain 'arbitron serve' with dev's config (${args[*]})" ;;
  esac
  env="$(tr '\0' '\n' < "$PROC/$pid/environ" 2>/dev/null)" || die "cannot read the dev server's environment"
  ! grep -qiE '^ARBITRON_(CONFIG|DATABASE)' <<< "$env" && grep -qx "HOME=$DEV_HOME" <<< "$env" &&
    [ "$(grep -c '^HOME=' <<< "$env")" = 1 ] || die "the dev server's environment chooses its own config, database or home"
  path="$(yaml_db_path "$ARB_DEV_ROOT/home/.arbitron/config.yaml")" || exit 1
  case "$path" in "$DEV_HOME"/*) ;; *) die "dev's database.path '$path' is not in the home mount ($DEV_HOME)" ;; esac
  case "$path/" in */../*|*/./*|*//*) die "dev's database.path '$path' is not a plain path" ;; esac
  host="$ARB_DEV_ROOT/home${path#"$DEV_HOME"}"
  here="$(stat -L -c %d:%i -- "$host" 2>/dev/null)" || die "cannot find dev's database at $host"
  for f in "$PROC/$pid"/fd/*; do [ "$(stat -L -c %d:%i -- "$f" 2>/dev/null)" = "$here" ] && held=1; done
  [ -n "$held" ] || die "the dev server does not hold $host open (replaced, or moved aside)"
  there="$(stat -L -c %d:%i -- "$PROC/$pid/root$path" 2>/dev/null)" && [ "$here" = "$there" ] ||
    die "the dev server's $path is another file than $host"
  jq -cn --arg p "$path" --arg h "$host" --arg i "$here" '{path: $p, host: $h, id: $i}'
}

# dev_nonterminal: the ids of dev's instances in a non-terminal state, read
# to the last page (dismissed ones included). Dies unless every page is a
# list of instances.
dev_nonterminal() {
  local off=0 r n
  while :; do
    r="$(dev_req GET "/api/v1/instances?includeDismissed=true&limit=100&offset=$off")" || exit 1
    [ "${r%% *}" = 200 ] || die "cannot list dev's instances (${r%% *})"
    n="$(jq -e 'if type == "array" and all(.[]; (.id | type == "string") and (.state | type == "string")) then length else error("bad") end' <<< "${r#* }" 2>/dev/null)" ||
      die "dev's instance list is not a list of instances"
    jq -r '.[] | select(.state | IN("completed", "failed", "cancelled") | not) | "\(.id) (\(.state))"' <<< "${r#* }"
    [ "$n" -ge 100 ] || return 0
    off=$((off + 100))
  done
}

# flag_absent <path>: no file, link or directory at <path>; a lookup that
# fails for any other reason dies (it is never taken as absent).
flag_absent() {
  local out
  if out="$(stat -c %F -- "$1" 2>&1)"; then die "a server flag already exists at $1; dev is held by someone else"; fi
  [[ "$out" == *"No such file or directory"* ]] || die "cannot look up the server flag $1"
}

PROBE_WF=ARB-promote-probe
# The probe's script: the script executor parses stdout as JSON.
PROBE_SCRIPT='#!/bin/sh
echo "{}"'

# dev_install_probe: ARB-promote-probe, a one-script-node workflow the
# rehearsal triggers while held, exists on dev with exactly its script:
# created when absent, its script (re)written when missing or different,
# never triggered here. A workflow of another shape refuses.
dev_install_probe() {
  local r code m
  r="$(dev_req GET "/api/v1/workflows/$PROBE_WF")" || exit 1; code="${r%% *}"
  case "$code" in
    200)
      jq -e '(.nodes | length) == 1 and .nodes[0].id == "probe" and .nodes[0].type == "script" and .nodes[0].config.scriptFile == "probe.sh"' <<< "${r#* }" >/dev/null 2>&1 ||
        die "dev's $PROBE_WF is not the one-script-node probe; fix or delete it by hand" ;;
    404)
      m='{"name":"ARB-promote-probe","description":"promote-prod.sh dry run: triggered while held, it must stay queued and complete once released. No LLM calls.","author":"promote-prod","inputs":[],"nodes":[{"id":"probe","type":"script","entrypoint":true,"label":"Probe","config":{"scriptFile":"probe.sh","timeoutSeconds":60}}],"edges":[]}'
      r="$(dev_req POST /api/v1/workflows "$m")" || exit 1
      [ "${r%% *}" = 201 ] || die "cannot create $PROBE_WF on dev (${r%% *})" ;;
    *) die "cannot look up $PROBE_WF on dev ($code)" ;;
  esac
  r="$(dev_req GET "/api/v1/workflows/$PROBE_WF/files/probe.sh")" || exit 1
  if [ "${r%% *}" != 200 ] || [ "${r#* }" != "$PROBE_SCRIPT" ]; then
    r="$(dev_req PUT "/api/v1/workflows/$PROBE_WF/files/probe.sh" "$PROBE_SCRIPT")" || exit 1
    [ "${r%% *}" = 200 ] || die "cannot write $PROBE_WF's script on dev (${r%% *})"
  fi
}

# dev_preconditions <rehearsal-id> <approved-digest>: before anything is held
# or stopped. This root's marker names the rehearsal; the build binds (its
# artifact and its canaries); the container, its server and endpoint are
# dev's own; no server flag; the database is bound by device and inode; no
# non-terminal instance; the probe workflow is in place. Records it all in
# the journal; prints the sha. Leaves dev bound (DEV_*).
dev_preconditions() {
  local id="$1" m="$ARB_DEV_ROOT/maintenance" sha dg db nt
  jq -e --arg id "$id" --arg r "$ARB_DEV_ROOT" '.rehearsal == $id and .root == $r' "$m" >/dev/null 2>&1 ||
    die "$m does not name rehearsal $id of this root (a foreign marker); nothing done"
  sha="$(jq -r .sha "$m")"
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "$m names no build"
  dg="$(bind_artifact "$ARB_DEV_ROOT/builds" "$sha" "$2")" || exit 1
  bind_canaries "$ARB_DEV_ROOT/builds" "$sha"
  DEV_CTR="$("$DOCKER" inspect -f '{{.Id}}' arbitron-dev 2>/dev/null)" && [[ "$DEV_CTR" =~ ^[0-9a-f]{64}$ ]] ||
    die "cannot read the dev container's id"
  dev_container_ok
  dev_bind "$sha" "$dg"
  flag_absent "$(dev_flag)"
  db="$(dev_database "$DEV_PID")" || exit 1
  nt="$(dev_nonterminal)" || exit 1
  [ -z "$nt" ] || die "dev has non-terminal instances the rehearsal did not create: $(tr '\n' ' ' <<< "$nt")"
  dev_install_probe
  journal_set precheck "$(jq -cn --arg id "$id" --arg sha "$sha" --arg dg "$dg" --argjson port "$DEV_PORT" --argjson db "$db" \
    --arg ctr "$DEV_CTR" '{rehearsal: $id, sha: $sha, digest: $dg, port: $port, db: $db, container: $ctr}')"
  echo "$sha"
}

# Drain spacing and patience (design: two clean sweeps at least 10 s apart by
# the clock, never by trusting sleep; 10 minutes to settle).
SWEEP_GAP=10
SWEEP_TIMEOUT=600
SWEEP_RETRY=5

dev_flag() { echo "$ARB_DEV_ROOT/home/.arbitron/server-hold"; }

# hold_report: dev's hold report, refused unless it is the full shape
# (server.go GetHold): held, configured and quiet booleans, walkers and
# turns lists, quiet_seconds a number, last_instance_update a string or null.
hold_report() {
  local r c req="${1:-dev_req}"
  r="$("$req" GET /api/v1/system/hold)" || exit 1
  [ "${r%% *}" = 200 ] || { echo "no hold report (${r%% *})"; return 1; }
  jq -ce '(.held | type) == "boolean" and (.configured | type) == "boolean" and (.quiet | type) == "boolean" and
          (.walkers | type) == "array" and (.turns | type) == "array" and (.quiet_seconds | type) == "number" and
          has("last_instance_update") and
          (.last_instance_update == null or (.last_instance_update | type == "string" and
            test("\\A[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])\\z")))' <<< "${r#* }" >/dev/null 2>&1 ||
    { echo "a malformed hold report"; return 1; }
  # A well-spelled clock must also be a real date and time (no February 31).
  c="$(jq -r '.last_instance_update // empty' <<< "${r#* }")"
  [ -z "$c" ] || date -u -d "$c" >/dev/null 2>&1 || { echo "a malformed hold report (its clock is not a real time)"; return 1; }
  printf '%s' "${r#* }"
}

# dev_sweep: one observe-only sweep (it sends no pause or resume). The hold
# report is read before and after the instance list, and both must be held,
# configured, empty and quiet with the same last instance update, so an
# instance created while the list was read is never missed. Returns 0 when
# clean (also with no children of the server); 2, printing them, when an
# instance is non-terminal; 1, printing why, otherwise.
dev_sweep() {
  local a b nt kids
  a="$(hold_report)" || { echo "$a"; return 1; }
  nt="$( (dev_nonterminal) 2>&1)" || { echo "$nt"; return 1; }
  [ -z "$nt" ] || { echo "$nt"; return 2; }
  b="$(hold_report)" || { echo "$b"; return 1; }
  for r in "$a" "$b"; do
    jq -e '.held == true and .configured == true and .walkers == [] and .turns == [] and .quiet == true and .quiet_seconds >= 10' <<< "$r" >/dev/null ||
      { echo "the hold report is not held, configured, empty and quiet"; return 1; }
  done
  [ "$(jq -c .last_instance_update <<< "$a")" = "$(jq -c .last_instance_update <<< "$b")" ] ||
    { echo "an instance changed while the list was read"; return 1; }
  kids="$(cat "$PROC/$DEV_PID"/task/*/children 2>/dev/null)" || { echo "cannot read the server's child processes"; return 1; }
  [ -z "${kids//[[:space:]]/}" ] || { echo "the server has child processes ($kids)"; return 1; }
}

# dev_abort <id> <reason>: remove this rehearsal's flag (never anyone
# else's), sending no pause or resume, and die with <reason>.
dev_abort() {
  ( flag_remove_own "$(dev_flag)" "$1" ) || die "$2; and the flag could not be removed: stop for the owner"
  die "$2; the hold was released and nothing was stopped"
}

# dev_drain <id>: observe until two clean sweeps start at least SWEEP_GAP
# seconds apart by `date +%s`. A non-terminal instance aborts at once;
# anything else unclean is retried until SWEEP_TIMEOUT, then aborts; a
# server that changes aborts. Records the two sweep times.
dev_drain() {
  local start now t1="" why rc
  start="$(date +%s)"
  while :; do
    now="$(date +%s)"
    ( dev_verify ) 2>/dev/null || dev_abort "$1" "the dev server changed during the drain"
    rc=0; why="$(dev_sweep)" || rc=$?
    case "$rc" in
      0)
        if [ -n "$t1" ] && [ $((now - t1)) -ge "$SWEEP_GAP" ]; then
          journal_set drain "$(jq -cn --argjson a "$t1" --argjson b "$now" '{drain: {clean_at: [$a, $b]}}')"
          return 0
        fi
        [ -n "$t1" ] || t1="$now"
        sleep $((SWEEP_GAP - (now - t1) > 0 ? SWEEP_GAP - (now - t1) : 1)) ;;
      2) dev_abort "$1" "an instance started between the precheck and the hold: $(tr '\n' ' ' <<< "$why")" ;;
      *)
        t1=""
        [ $((now - start)) -lt "$SWEEP_TIMEOUT" ] || dev_abort "$1" "dev did not settle in $((SWEEP_TIMEOUT / 60)) minutes: $why"
        sleep "$SWEEP_RETRY" ;;
    esac
  done
}

# sqlite_ro <path>: a read-only SQLite URI for <path>, with the characters
# SQLite's URI parser would read (% ? #) and spaces percent-encoded.
sqlite_ro() {
  local p="$1"
  p="${p//%/%25}"; p="${p//\?/%3F}"; p="${p//#/%23}"; p="${p// /%20}"
  printf 'file:%s?mode=ro' "$p"
}

# dev_backup: back up the stopped dev database bound by the preconditions
# (same device and inode, checked before and after), read-only, then check
# the copy's integrity and that it has the source's migration set and
# instance count. Records them.
dev_backup() {
  local host id src m_src m_copy n_src n_copy
  host="$(journal_get .db.host)"; id="$(journal_get .db.id)"
  [ -e "$host" ] || die "the database $host is missing after the stop; nothing backed up"
  [ "$(stat -L -c %d:%i -- "$host")" = "$id" ] || die "the database at $host is not the file bound before the hold (replaced); nothing backed up"
  [ ! -e "$PROMOTE_DIR/backup.db" ] || die "a backup already exists in $PROMOTE_DIR"
  # An absolute source: the backup runs from another directory.
  case "$host" in /*) ;; *) host="${PWD%/}/$host" ;; esac
  src="$(sqlite_ro "$host")"
  # Run from the rehearsal's directory, so no host path enters SQLite's
  # dot-command parser.
  ( cd "$PROMOTE_DIR" && sqlite3 "$src" '.backup backup.db' ) || die "the backup of $host failed"
  [ "$(sqlite3 "$PROMOTE_DIR/backup.db" 'PRAGMA integrity_check')" = ok ] || die "the backup copy fails its integrity check"
  m_src="$(sqlite3 "$src" 'SELECT version FROM schema_migrations ORDER BY version' | paste -sd, -)" &&
    m_copy="$(sqlite3 "$PROMOTE_DIR/backup.db" 'SELECT version FROM schema_migrations ORDER BY version' | paste -sd, -)" &&
    n_src="$(sqlite3 "$src" 'SELECT count(*) FROM instances')" &&
    n_copy="$(sqlite3 "$PROMOTE_DIR/backup.db" 'SELECT count(*) FROM instances')" || die "cannot compare the backup with its source"
  # The source is still the bound file after the copy and every comparison.
  [ "$(stat -L -c %d:%i -- "$host")" = "$id" ] || die "the database at $host was replaced during the backup"
  [ "$m_src" = "$m_copy" ] && [ "$n_src" = "$n_copy" ] || die "the backup differs from its source (migrations or instance count)"
  journal_set backup "$(jq -cn --arg p "$PROMOTE_DIR/backup.db" --arg m "$m_copy" --argjson n "$n_copy" \
    '{backup: {path: $p, migrations: ($m | if . == "" then [] else split(",") | map(tonumber) end), instances: $n}}')"
}

# dry_run_steps <id>: after dev_preconditions (dev bound): hold dev (our
# flag, created exclusively), drain by observation only, stop the
# container, back up.
dry_run_steps() {
  local id="$1" sha init
  sha="$(journal_get .sha)"
  flag_create "$(dev_flag)" "$id" "$sha" "dev rehearsal $id"
  dev_drain "$id"
  journal_set stop '{"stop": {"sent": true}}'
  "$DOCKER" stop "$DEV_CTR" >/dev/null || die "docker stop failed; dev stays held"
  init="$("$DOCKER" inspect -f '{{.State.Pid}}' "$DEV_CTR" 2>/dev/null)" || die "cannot read the dev container after the stop"
  [ "$init" = 0 ] || die "the dev container did not stop; dev stays held"
  journal_set stopped '{"stop": {"done": true}}'
  dev_backup
}

HEALTH_WAIT=120
PROBE_WAIT=120

# dev_wait_bind <sha> <digest>: dev_bind, retried until it passes or
# HEALTH_WAIT seconds (by the clock) have gone.
dev_wait_bind() {
  local start
  start="$(date +%s)"
  until ( dev_bind "$1" "$2" ) 2>/dev/null; do
    [ $(( $(date +%s) - start )) -lt "$HEALTH_WAIT" ] || { dev_bind "$1" "$2"; die "dev did not become healthy"; }
    sleep 2
  done
  dev_bind "$1" "$2"
}

# hold_is <true|false>: dev's hold report is well formed, configured, and
# says held: <value>.
hold_is() {
  local r
  r="$(hold_report)" || return 1
  jq -e --argjson h "$1" '.held == $h and .configured == true' <<< "$r" >/dev/null
}

# rehearsal_record <id> <json-patch>: merge into rehearsals/<id>.json,
# written whole and renamed.
rehearsal_record() {
  local f="$ARB_DEV_ROOT/rehearsals/$1.json" cur
  mkdir -p "$ARB_DEV_ROOT/rehearsals"
  cur="$(cat "$f" 2>/dev/null || echo '{}')"
  jq -c --argjson p "$2" '. * $p' <<< "$cur" > "$f.tmp" && sync "$f.tmp" && mv -f "$f.tmp" "$f" || die "cannot write $f"
}

# dry_run_finish <id>: after the backup. Start dev (still held by our flag),
# bind its server again (the approved bytes, on the earlier port), and
# check, in order: held and configured; a valid fenced write refused with
# MAINTENANCE_HOLD; a trigger of the probe that stays queued. Record the
# build and migration set, release (remove our flag), confirm released, and
# pass only once the probe instance is seen completed, within the wait,
# with exactly one execution of its script node, succeeded. Prints a
# redacted summary.
dry_run_finish() {
  local id="$1" sha dg r code body probe start st n act t
  sha="$(journal_get .sha)"; dg="$(journal_get .digest)"
  journal_set start '{"start": {"sent": true}}'
  DEV_CTR="$(journal_get .container)"
  "$DOCKER" start "$DEV_CTR" >/dev/null || die "docker start failed; dev stays held"
  # The same container, still this root's image and mounts, before any request.
  dev_container_ok
  dev_wait_bind "$sha" "$dg"
  [ "$DEV_PORT" = "$(journal_get .port)" ] || die "dev came back on port $DEV_PORT, not its earlier endpoint; dev stays held"
  hold_is true || die "dev did not start held and configured; dev stays held"
  r="$(dev_req PUT "/api/v1/workflows/@lib/files/promote-probe.txt" "probe $id")" || exit 1; code="${r%% *}"; body="${r#* }"
  case "$code" in
    2??) die "a fenced write succeeded while held; dev stays held" ;;
    503) [ "$(jq -r '.code // empty' <<< "$body" 2>/dev/null)" = MAINTENANCE_HOLD ] ||
           die "the fenced write was refused with 503 but not MAINTENANCE_HOLD; dev stays held" ;;
    *) die "the fenced write was refused with $code, not 503 MAINTENANCE_HOLD; dev stays held" ;;
  esac
  r="$(dev_req POST "/api/v1/workflows/$PROBE_WF/trigger" '{}')" || exit 1; code="${r%% *}"; body="${r#* }"
  probe="$(jq -r 'select(.state == "queued") | .instanceId // empty' <<< "$body" 2>/dev/null)"
  [ "$code" = 202 ] && [[ "$probe" =~ ^[0-9a-f-]{36}$ ]] || die "a trigger while held did not stay queued ($code); dev stays held"
  r="$(dev_req GET "/api/v1/instances/$probe")" || exit 1
  [ "${r%% *}" = 200 ] && [ "$(jq -r .state <<< "${r#* }" 2>/dev/null)" = queued ] ||
    die "the probe instance $probe did not stay queued while held; dev stays held"
  journal_set released "$(jq -cn --arg p "$probe" '{probe: $p}')"
  rehearsal_record "$id" "$(jq -cn --arg id "$id" --arg sha "$sha" --arg dg "$dg" --arg p "$probe" \
    --argjson m "$(journal_get '.backup.migrations')" \
    '{rehearsal: $id, sha: $sha, digest: $dg, migrations: $m, probe: $p, pass: false}')"
  flag_remove_own "$(dev_flag)" "$id"
  hold_is false || die "dev did not release after the flag was removed"
  start="$(date +%s)"
  while :; do
    r="$(dev_req GET "/api/v1/instances/$probe")" || exit 1; t="$(date +%s)"
    st=""
    [ "${r%% *}" = 200 ] && [ "$(jq -r '.id // empty' <<< "${r#* }" 2>/dev/null)" = "$probe" ] &&
      st="$(jq -r '.state // empty' <<< "${r#* }" 2>/dev/null)"
    [ $((t - start)) -le "$PROBE_WAIT" ] || die "the probe instance $probe did not complete in ${PROBE_WAIT}s (last: ${st:-no answer})"
    case "$st" in
      completed) break ;;
      failed|cancelled) die "the probe instance $probe ended $st" ;;
    esac
    sleep 2
  done
  r="$(dev_req GET "/api/v1/instances/$probe/trace")" || exit 1
  n="$(jq -c '[.[] | select(.nodeId == "probe")] | map(.status)' <<< "${r#* }" 2>/dev/null)"
  [ "${r%% *}" = 200 ] && [ "$n" = '["succeeded"]' ] ||
    die "the probe instance $probe completed without exactly one succeeded execution of its script node"
  act="$(jq -r .activation "$ARB_DEV_ROOT/builds/active.json")"
  rehearsal_record "$id" "$(jq -cn --arg a "$act" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{pass: true, activation: $a, completed_at: $at}')"
  journal_set passed '{}'
  printf 'Dev rehearsal %s of build %s (digest %s): held, drained by observation, stopped and backed up (%s migrations, %s instances); restarted held: a fenced write was refused with MAINTENANCE_HOLD and a trigger stayed queued; released, and the queued probe completed. Pass.\n' \
    "$id" "${sha:0:12}" "${dg:0:12}" "$(journal_get '.backup.migrations | length')" "$(journal_get .backup.instances)"
}

# dev_container_lock: the per-user container lock arbdev.sh takes (from the
# account's home in the password database; ARB_DEV_CONTAINER_LOCK for tests).
dev_container_lock() {
  local h
  if [ -n "${ARB_DEV_CONTAINER_LOCK:-}" ]; then echo "$ARB_DEV_CONTAINER_LOCK"; return 0; fi
  h="$(getent passwd "$(id -u)" | cut -d: -f6)"
  case "$h" in /?*) echo "$h/.arbitron-dev.container.lock" ;; *) die "no home directory for uid $(id -u)" ;; esac
}

# held_on <fd> <path>: descriptor <fd> is open on <path>, and <path>'s lock
# is held (a fresh descriptor cannot take it): the rehearsal's wrapper holds
# it, and we inherited it.
held_on() {
  local fd
  local a b
  a="$(stat -L -c %d:%i "/proc/$$/fd/$1" 2>/dev/null)" && b="$(stat -L -c %d:%i -- "$2" 2>/dev/null)" && [ "$a" = "$b" ] || return 1
  exec {fd}> "$2" || return 1
  if flock -n "$fd"; then exec {fd}>&-; return 1; fi
  exec {fd}>&-
}

# rehearsal_contract <id>: called as `arbdev.sh rehearse` calls it: this
# root's marker names the rehearsal and our parent as its wrapper, and dev's
# root lock and the container lock are open, held, on descriptors 9 and 7.
rehearsal_contract() {
  jq -e --arg id "$1" --arg r "$ARB_DEV_ROOT" --argjson pp "$PPID" \
    '.rehearsal == $id and .root == $r and .wrapper_pid == $pp' "$ARB_DEV_ROOT/maintenance" >/dev/null 2>&1 ||
    die "this root's marker does not name rehearsal $1 with our parent as its wrapper; run me from arbdev.sh rehearse"
  held_on 9 "$ARB_DEV_ROOT/.arbdev.lock" || die "dev's root lock is not held on descriptor 9; run me from arbdev.sh rehearse"
  held_on 7 "$(dev_container_lock)" || die "the container lock is not held on descriptor 7; run me from arbdev.sh rehearse"
}

# take_lock: one run, dry-run or recover at a time, never waiting. It uses
# descriptor 6: a dev rehearsal passes dev's locks in on 9 and 7.
take_lock() {
  mkdir -p "$PROMOTE_ROOT"
  exec 6> "$PROMOTE_ROOT/.promote.lock"
  flock -n 6 || die "another promotion holds $PROMOTE_ROOT/.promote.lock"
}

# in_transient_unit: this process runs inside the transient unit
# $TRANSIENT_UNIT (systemd-run), so a closed terminal cannot strand a stopped
# server: our cgroup is that unit's, and systemd reports the unit transient
# with our invocation id (a persistent unit of the same name is not enough).
in_transient_unit() {
  local show
  [[ "${INVOCATION_ID:-}" =~ ^[0-9a-f]{32}$ ]] || return 1
  [ "$(sed -n 's#^0::.*/##p' "${PROMOTE_CGROUP:-/proc/self/cgroup}" 2>/dev/null)" = "$TRANSIENT_UNIT" ] || return 1
  show="$("$SYSTEMCTL" show "$TRANSIENT_UNIT" -p Transient -p InvocationID 2>/dev/null)" || return 1
  grep -qx 'Transient=yes' <<< "$show" && grep -qx "InvocationID=$INVOCATION_ID" <<< "$show"
}

# dry_run <rehearsal-id> <approved-digest>: the dev rehearsal, inside
# `arbdev.sh rehearse` (which holds dev's locks and markers): its own journal,
# the tools, the preconditions, the steps and the finish.
dry_run() {
  [[ "$1" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] || die "--rehearsal must be the rehearsal's id (a uuid)"
  [ -n "${ARB_DEV_ROOT:-}" ] && [ -d "$ARB_DEV_ROOT" ] || die "ARB_DEV_ROOT is not dev's root; run me from arbdev.sh rehearse"
  rehearsal_contract "$1"
  # The journal lives where `arbdev.sh rehearse --recover` reads it.
  export PROMOTE_DIR="$ARB_DEV_ROOT/rehearsals/$1"
  [ ! -e "$PROMOTE_DIR" ] || die "rehearsal $1 already has a journal at $PROMOTE_DIR; never reused"
  mkdir -p "$PROMOTE_DIR"
  bind_tools
  dev_preconditions "$1" "$2" > /dev/null
  dry_run_steps "$1"
  dry_run_finish "$1"
}

# --- pause and drain (the prod path) ------------------------------------------------
# The bound server: SRV_PORT (its API), SRV_PID (its main process, whose
# children are the subprocess harnesses), SRV_DB (its database, read
# read-only for the cascade marks the API does not show) and SRV_BROWSER
# (its layout browser, from its config resolve's layout.browser).
SRV_PORT="" SRV_PID="" SRV_DB="" SRV_BROWSER=""
SWEEP_EVERY="${PROMOTE_SWEEP_EVERY:-5}"
DRAIN_GAP=10
# Set only by the --announced flag of this run, never inherited (decision
# 0079): an acknowledgement must come from the owner rerunning the script.
PROMOTE_ANNOUNCED=0
DRAIN_FENCE="" # set by drain: the first promotion's unfenced-admission warning

# srv_req <method> <path> [body]: the bound server's API, "<code> <body>".
srv_req() { dev_api "$1" "http://127.0.0.1:$SRV_PORT$2" "${@:3}"; }

# notify <line>: append <line> to the promotion's notify.md. Its delivery to
# the orchestrators is decision request DR-026; until it is answered, the
# file is the only output, recorded in the journal and printed on exit.
notify() {
  printf '%s\n' "$1" >> "$PROMOTE_DIR/notify.md" || die "cannot write $PROMOTE_DIR/notify.md"
}

# is_instance_id <id>: a lower-case UUID, the only form put into a query.
is_instance_id() { [[ "$1" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]; }

# srv_instances: every instance as one JSON object per line ({id, state,
# parent}), paged to the last page, dismissed ones included. Dies unless
# every page is a list of instances.
srv_instances() {
  local off=0 r n
  while :; do
    r="$(srv_req GET "/api/v1/instances?includeDismissed=true&limit=100&offset=$off")"
    [ "${r%% *}" = 200 ] || die "cannot list the server's instances (${r%% *})"
    n="$(jq -e 'if type == "array" and all(.[]; (.id | type == "string") and (.state | type == "string")) then length else error("bad") end' <<< "${r#* }" 2>/dev/null)" ||
      die "the server's instance list is not a list of instances"
    jq -c '.[] | {id, state, parent: .parentInstanceId}' <<< "${r#* }"
    [ "$n" -ge 100 ] || return 0
    off=$((off + 100))
  done
}

# pause_manifest: record every non-terminal instance (id, state, parent) as
# the promotion's manifest. Instances already paused are the operator's:
# recorded, listed in notify.md and never resumed by this promotion.
pause_manifest() {
  local all m ops i
  all="$(srv_instances)" || exit 1
  m="$(jq -cs '[.[] | select(.state | IN("completed", "failed", "cancelled") | not)]' <<< "$all")" || die "cannot build the manifest"
  ops="$(jq -c '[.[] | select(.state == "paused") | .id]' <<< "$m")"
  journal_set manifest "$(jq -cn --argjson m "$m" --argjson o "$ops" '{manifest: $m, operator_paused: $o, owned: []}')"
  for i in $(jq -r '.[]' <<< "$ops"); do notify "- an operator's pause, left alone: $i"; done
}

# beneath <roots-json>: every instance spawned, at any depth, under the
# listed roots (the spawn hierarchy), one JSON object per line
# ({id, state, from, timer, webhook}), read from the database read-only.
# Decision 0088: which pause put one there is never inferred (a cascade mark
# can be old, someone else's, or cleared by a resume); only where it sits.
beneath() {
  local rids out
  rids="$(sql_ids "$1")" || return 1
  [ -n "$rids" ] || return 0
  out="$(sqlite3 -readonly -json "$(sqlite_ro "$SRV_DB")" \
    "SELECT id, state, paused_from_state AS \"from\", waiting_until IS NOT NULL AS timer,
            (webhook_token IS NOT NULL AND webhook_received_at IS NULL) AS webhook
       FROM instances WHERE id IN $(descendants_sql "$rids")" 2>&1)" ||
    die "cannot read the runs beneath $1: $out"
  [ -z "$out" ] || jq -c '.[]' <<< "$out"
}

# row_of <id>: one instance's row ({id, state, stamp, by, timer, webhook}),
# read from the database read-only; stamp is updated_at, which every state
# change moves.
row_of() {
  local out
  is_instance_id "$1" || die "not an instance id: $1"
  out="$(sqlite3 -readonly -json "$(sqlite_ro "$SRV_DB")" \
    "SELECT id, state, updated_at AS stamp, paused_by_instance_id AS by, waiting_until IS NOT NULL AS timer,
            (webhook_token IS NOT NULL AND webhook_received_at IS NULL) AS webhook
       FROM instances WHERE id = '$1'" 2>&1)" || die "cannot read instance $1: $out"
  [ -n "$out" ] || die "instance $1 is not in the database"
  jq -c '.[0]' <<< "$out"
}

# registered_paused: the paused instances, anyone's, that were paused from
# waiting or hold a timer or an open webhook registration (a restart
# recovers only waiting ones), one id per line.
registered_paused() {
  local out
  out="$(sqlite3 -readonly -json "$(sqlite_ro "$SRV_DB")" \
    "SELECT id FROM instances WHERE state = 'paused'
        AND (paused_from_state = 'waiting' OR waiting_until IS NOT NULL
             OR (webhook_token IS NOT NULL AND webhook_received_at IS NULL))" 2>&1)" ||
    die "cannot read the paused instances: $out"
  [ -z "$out" ] || jq -r '.[].id' <<< "$out"
}

# owned_ids: the ids this promotion owns, one per line; dies unless the
# journal holds a manifest and an ownership list (an absent journal fails
# closed).
owned_ids() {
  journal_get 'if (.manifest | type) == "array" and (.owned | type) == "array" then .owned[].id else error("no ownership list") end' 2>/dev/null ||
    die "the journal has no manifest and ownership list"
}

# sql_ids <json-array>: the array's UUIDs as a quoted SQL list ('' when none).
sql_ids() {
  jq -rn --argjson a "$1" '$a | unique | map(select(test("^[0-9a-f-]{36}$")) | "\u0027\(.)\u0027") | join(",")'
}

# descendants_sql <sql-id-list>: a subquery for every instance spawned, at
# any depth, under the listed roots (the spawn hierarchy, which a cleared
# cascade mark does not erase).
descendants_sql() {
  printf "(WITH RECURSIVE d(id) AS (SELECT id FROM instances WHERE parent_instance_id IN (%s)
      UNION SELECT i.id FROM instances i JOIN d ON i.parent_instance_id = d.id) SELECT id FROM d)" "$1"
}

# pause_answer <op> <id> <code> <body-digest> <owned-filter> [jq args...]: the
# answer and the ownership it implies, journalled in one write.
pause_answer() {
  local next
  next="$(journal_next "$5 | .intents = ((.intents // []) + [{kind: \"answer\", op: \$op, instance: \$i, code: (\$code | tonumber? // \$code), body: \$body, at: \$at}])" \
    --arg op "$1" --arg i "$2" --arg code "$3" --arg body "$4" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${@:6}")" || exit 1
  journal_write "$next"
  # The answer is always recorded; a journal that lost its ownership list
  # since the pause was checked cannot record whose it is: stop.
  [ "$(journal_get '.ownership_lost // false')" != true ] ||
    die "the journal lost its ownership list while $1 of $2 was answered; the answer is recorded"
}

# pause_one <id>: pause one instance that is running now (re-read first: a
# listed instance may since have ended or been paused by someone else's
# cascade, whose mark a pause would claim), the intent journalled first. The
# answer and the ownership it implies are journalled together: a lost or
# refused answer records the instance as possibly ours (never resumed) and
# stops for the owner. Then the root's row and its cascades are recorded,
# with the root's stamp; a root or cascade that was waiting, or holds a
# timer or webhook registration, stops for the owner.
pause_one() {
  local id="$1" r code c row owned bad now
  is_instance_id "$id" || die "not an instance id: $id"
  now="$(srv_req GET "/api/v1/instances/$id")"
  [ "${now%% *}" = 200 ] || die "cannot read instance $id before pausing it (${now%% *})"
  case "$(jq -r .state <<< "${now#* }" 2>/dev/null)" in
    running) ;;
    completed|failed|cancelled)
      journal_set pause "$(journal_next '{ended_before_pause: ((.ended_before_pause // []) + [$id])}' --arg id "$id")"
      return 0 ;;
    *) return 0 ;; # paused by someone else, or waiting: not ours to pause
  esac
  drain_expired && return 0 # the read took us past the drain's deadline
  owned_ids > /dev/null || exit 1 # never pause what the journal could not record
  [ "$OWNER_REPORT_ARMED" = 1 ] || die "the owner report is not armed; refusing to pause $id"
  PAUSE_SENT=1
  intent pause "$id"
  if drain_expired; then # so did the intent's write: the pause is never sent
    answer pause "$id" not_sent ""
    return 0
  fi
  r="$(srv_req POST "/api/v1/instances/$id/pause")"; code="${r%% *}"
  local digest; digest="$(printf '%s' "${r#* }" | sha256sum | cut -d' ' -f1)"
  if [ "$code" = 409 ]; then
    # Refused as not running: what it is now decides. Ended since it was
    # listed: nothing to pause. Paused by someone else: an operator's pause,
    # left alone. Anything else stops for the owner.
    now="$(srv_req GET "/api/v1/instances/$id")"
    case "$(jq -r .state <<< "${now#* }" 2>/dev/null)" in
      completed|failed|cancelled)
        pause_answer pause "$id" "$code" "$digest" '.ended_before_pause = ((.ended_before_pause // []) + [$id])' --arg id "$id"
        return 0 ;;
      paused)
        pause_answer pause "$id" "$code" "$digest" '.operator_paused = ((.operator_paused // []) + [$id])' --arg id "$id"
        notify "- an operator's pause, left alone: $id"
        return 0 ;;
    esac
  fi
  if [ "$code" != 200 ]; then
    pause_answer pause "$id" "$code" "$digest" 'if (.owned | type) == "array" then .owned += [{id: $id, root: true, unconfirmed: true}] else .ownership_lost = true end' --arg id "$id"
    stop_for_owner "the answer to pausing $id was lost or refused ($code); it may be paused, and is left for the owner"
  fi
  # The pause landed. Its row is read at once, so the stamp is the pause's
  # own (an operator's resume and pause in the moments between is not seen;
  # the promotion-token fence, decision 0053, closes that before prod), and
  # goes in one write with the answer and the root's ownership; then the
  # cascades.
  row="$(row_of "$id")" || { pause_answer pause "$id" "$code" "$digest" 'if (.owned | type) == "array" then .owned += [{id: $id, root: true, unconfirmed: true}] else .ownership_lost = true end' --arg id "$id"; stop_for_owner "cannot read $id after pausing it; it is recorded as possibly paused"; }
  pause_answer pause "$id" "$code" "$digest" 'if (.owned | type) == "array" then .owned += [{id: $id, root: true, stamp: $row.stamp}] else .ownership_lost = true end' --arg id "$id" --argjson row "$row"
  # What the pause reached: the paused runs beneath it (decision 0088: by
  # where they sit, never by a mark, so an ended run's old mark is not read).
  c="$(beneath "$(jq -cn --arg i "$id" '[$i]')" | jq -cs '[.[] | select(.state == "paused")]')" || exit 1
  bad="$(jq -r --argjson row "$row" '[$row] + . | .[] | select(.from == "waiting" or .timer == 1 or .webhook == 1) | .id' <<< "$c")"
  [ -z "$bad" ] || stop_for_owner "pausing $id paused waiting or registered instances: $(tr '\n' ' ' <<< "$bad")"
}

# pause_running <first|later>: pause each running manifest instance whose
# parent is not running (a running parent's pause reaches it). A later
# promotion must see the server held before its first pause; the first
# promotion instead announces its unheld window.
pause_running() {
  local r ids i
  arm_owner_report
  if [ "$1" = first ]; then
    # Decision 0079: the owner announces the unheld window to every
    # orchestrator; the script waits until it is rerun with --announced.
    if [ "$(journal_get '.announced_written // false')" != true ]; then
      notify "- first promotion: the server is unheld until the swap; a run admitted after the last sweep fails at the restart and is listed for a retry"
      journal_set announce '{"announced_written": true}'
      die "first promotion: tell every orchestrator about the unheld window in $PROMOTE_DIR/notify.md, then rerun with --announced; nothing has been paused"
    fi
    [ "$PROMOTE_ANNOUNCED" = 1 ] ||
      die "first promotion: tell every orchestrator about the unheld window in $PROMOTE_DIR/notify.md, then rerun with --announced; nothing has been paused"
  else
    r="$(hold_report srv_req)" || die "no hold report before the first pause: $r"
    jq -e '.held == true' <<< "$r" >/dev/null || die "the server is not held; refusing before any pause"
  fi
  ids="$(journal_get '.manifest as $m | $m[] | select(.state == "running")
    | select(.parent as $p | $p == null or ([$m[] | select(.id == $p and .state == "running")] | length == 0)) | .id')" || exit 1
  for i in $ids; do pause_one "$i"; done
}

# sweep_new_running: pause any instance now running whose parent is not
# running (its parent's pause reaches it; the list is newest first, so a
# child can come before its parent) and that this promotion does not
# already own. pause_one re-reads each first, so one paused since is
# skipped, never claimed. Nothing is paused once the drain's deadline has
# passed.
sweep_new_running() {
  local all owned ids i
  all="$(srv_instances)" || exit 1
  owned="$(owned_ids)" || exit 1
  owned="$(jq -Rsc 'split("\n") | map(select(length > 0))' <<< "$owned")" || exit 1
  ids="$(jq -rs --argjson o "$owned" '. as $all | .[] | select(.state == "running")
    | select(.parent as $p | $p == null or ([$all[] | select(.id == $p and .state == "running")] | length == 0))
    | select(.id as $i | $o | index($i) | not) | .id' <<< "$all")" || die "cannot read the sweep's listing"
  for i in $ids; do
    drain_expired && return 0 # no pause once the deadline has passed
    pause_one "$i"
  done
}
# drain_expired: the drain's deadline (DRAIN_DEADLINE, epoch seconds) has
# passed; false when no drain is running.
drain_expired() { [ -n "${DRAIN_DEADLINE:-}" ] && [ "$(date +%s)" -ge "$DRAIN_DEADLINE" ]; }
# owner_inventory: decision 0088's report for the owner, written to
# notify.md: every root this promotion paused (confirmed or not), and every
# run beneath one that is paused or ended, with no claim about whose pause put
# it there. It never fails: a part it cannot read is reported as an
# incomplete inventory instead.
owner_inventory() {
  local roots st rows i open
  # A pause intent with no answer after it: the request may have reached the
  # server. Listed whatever the ownership list says.
  open="$(journal_get '[.intents[]? | select(.op == "pause")] as $p | [$p | to_entries[] | select(.value.kind == "intent") | .key as $k | .value.instance as $x | select([$p[$k + 1:][] | select(.kind == "answer" and .instance == $x)] | length == 0) | $x] | unique | .[]' 2>/dev/null)" || open=""
  for i in $open; do
    notify "- possibly paused by this promotion (its answer was never recorded); not resumed, for the owner: $i"
  done
  if ! roots="$(journal_get 'if (.owned | type) == "array" then [.owned[] | select(.root) | .id] else error("no ownership list") end' 2>/dev/null)" || [ -z "$roots" ]; then
    notify "- inventory incomplete: the journal has no ownership list; check every paused run by hand"
    roots='[]'
  fi
  for i in $(jq -r '.[]' <<< "$roots"); do
    st="$(sqlite3 -readonly "$(sqlite_ro "$SRV_DB")" "SELECT state FROM instances WHERE id = '$i'" 2>/dev/null)" || st=""
    notify "- paused by this promotion (${st:-state unknown}); not resumed, for the owner: $i"
  done
  # Runs beneath every root this promotion may have paused: the recorded
  # ones and the possibly paused ones (decision 0107).
  local all
  all="$(jq -c --arg o "$open" '. + ($o | split("\n") | map(select(length > 0))) | unique' <<< "$roots")" || all="$roots"
  [ "$all" != '[]' ] || return 0
  if ! rows="$(beneath "$all" 2>/dev/null)"; then
    notify "- inventory incomplete: cannot read the runs beneath this promotion's roots; check them by hand"
    return 0
  fi
  while IFS= read -r i; do
    [ -n "$i" ] || continue
    jq -e --argjson r "$all" '.id as $x | $r | index($x)' <<< "$i" > /dev/null && continue # listed above, as ours
    case "$(jq -r .state <<< "$i")" in
      paused) notify "- paused under a root this promotion paused; not resumed, for the owner: $(jq -r .id <<< "$i")" ;;
      completed|failed|cancelled) notify "- ended under a root this promotion paused ($(jq -r .state <<< "$i")): $(jq -r .id <<< "$i")" ;;
    esac
  done <<< "$rows"
}

# arm_owner_report: decision 0088's report on EVERY stop once a pause has
# been sent. It traps EXIT in this shell (subshells do not inherit it; the
# script sets no other trap) and turns TERM, INT and HUP into exits so the
# hook runs for them too. pause_one refuses to pause unless it is armed. The
# hook acts on a failing exit after PAUSE_SENT (set in this process before
# the first pause intent, so it does not depend on a journal that may be
# lost) unless needs_owner is already recorded: it records needs_owner first,
# then writes the inventory; a notification it cannot write never stops the
# record. A stop before any pause is left as it is. Both flags are set here,
# at load, so an inherited environment cannot preset them.
PAUSE_SENT=0
OWNER_REPORT_ARMED=0
arm_owner_report() {
  [ "$OWNER_REPORT_ARMED" = 1 ] && return 0
  trap 'owner_report_on_exit $?' EXIT
  trap 'exit 143' TERM
  trap 'exit 130' INT
  trap 'exit 129' HUP
  OWNER_REPORT_ARMED=1
}
owner_report_on_exit() {
  # shellcheck disable=SC2034 # hook_pid: the hook's own pid, visible to callees
  local rc="$1" hook_pid="$BASHPID"
  # Decision 0107: nothing may cut the cleanup short. A second signal is
  # ignored; a journal that cannot be written fails only in its own subshell.
  trap '' TERM INT HUP
  if [ "$rc" != 0 ] && [ "$PAUSE_SENT" = 1 ] &&
     [ "$(journal_get '.phase // ""' 2>/dev/null)" != needs_owner ]; then
    ( journal_set needs_owner '{"stopped": "the script failed after pausing"}' ) > /dev/null 2>&1 || true
    ( owner_inventory ) 2> /dev/null || true
    ( notify "- stopped for the owner: the script failed after pausing (its error is above)${DRAIN_FENCE:-}" ) 2> /dev/null || true
  fi
  return 0
}

# stop_for_owner <reason>: decision 0088, fail closed. Nothing is resumed:
# the owner gets the inventory (owner_inventory), the hold flag stays,
# needs_owner is recorded, and the script stops.
stop_for_owner() {
  owner_inventory
  local why="$1"
  if drain_expired; then why="past the drain deadline: $1"; fi
  notify "- stopped for the owner: $why${DRAIN_FENCE:-}"
  journal_set needs_owner "$(jq -cn --arg r "$why" '{stopped: $r}')"
  die "stop for the owner: $why; nothing was resumed and the hold flag stays${DRAIN_FENCE:-} (see $PROMOTE_DIR/notify.md)"
}

# server_tmpdir <proc> <pid>: the temporary directory the server's Go
# runtime uses: the first TMPDIR in its environment (Go keeps the first of
# repeated names), or /tmp when that is unset or empty.
server_tmpdir() {
  local v
  v="$(python3 -I -c '
import sys
with open(sys.argv[1], "rb") as f: env = f.read().split(b"\0")
for e in env:
    if e.startswith(b"TMPDIR="):
        sys.stdout.buffer.write(e[7:]); break
' "$1/$2/environ" 2>/dev/null)" || return 1
  v="${v%/}"
  printf '%s\n' "${v:-/tmp}"
}

# layout_browser_child <proc> <server-pid> <child-pid> <browser>: the child
# is the server's own layout browser (decision 0074), and only when all
# three hold: its executable is the same file as <browser> (the browser the
# server's config resolve reports), it runs with --remote-debugging-pipe,
# it has exactly one --user-data-dir, a chromedp-runner<digits> directory
# directly in the server's temporary directory (flags after -- do not
# count), and its automation pipes, fds 3 (read) and 4 (write), are two
# pipes whose other ends the server holds the opposite way.
layout_browser_child() {
  local P="$1" srv="$2" kid="$3" b="$4" id args a tmp pipe=0 dirs=()
  id="$(stat -L -c %d:%i -- "$b" 2>/dev/null)" || return 1
  [ -n "$id" ] && [ "$(stat -L -c %d:%i -- "$P/$kid/exe" 2>/dev/null)" = "$id" ] || return 1
  mapfile -d '' -t args < "$P/$kid/cmdline" 2>/dev/null || return 1
  [ "${#args[@]}" -ge 1 ] || return 1
  for a in "${args[@]:1}"; do
    case "$a" in
      --) break ;; # what follows the option terminator is not a flag
      --remote-debugging-pipe) pipe=1 ;;
      --user-data-dir=*) dirs+=("${a#--user-data-dir=}") ;;
    esac
  done
  [ "$pipe" = 1 ] && [ "${#dirs[@]}" = 1 ] || return 1
  tmp="$(server_tmpdir "$P" "$srv")" || return 1
  [[ "${dirs[0]}" =~ ^(.*)/chromedp-runner[0-9]+$ ]] && [ "${BASH_REMATCH[1]}" = "$tmp" ] || return 1
  # Its automation pipes are the server's: it reads commands on fd 3 and
  # writes answers on fd 4, two different pipes, and the server holds the
  # other end of each the opposite way (writing to 3's, reading from 4's).
  local in out
  in="$(pipe_end "$P" "$kid" 3 0)" && out="$(pipe_end "$P" "$kid" 4 1)" && [ "$in" != "$out" ] || return 1
  server_holds "$P" "$srv" "$in" 1 && server_holds "$P" "$srv" "$out" 0
}

# fd_mode <proc> <pid> <fd>: the descriptor's access mode (0 read, 1 write,
# 2 both), from its fdinfo flags.
fd_mode() {
  local f
  f="$(sed -n 's/^flags:[[:space:]]*\([0-7][0-7]*\)$/\1/p' "$1/$2/fdinfo/$3" 2>/dev/null)"
  [ -n "$f" ] || return 1
  echo $((8#$f & 3))
}

# pipe_end <proc> <pid> <fd> <mode>: the pipe <fd> is, when it is a pipe
# open in <mode>.
pipe_end() {
  local e
  e="$(readlink "$1/$2/fd/$3" 2>/dev/null)" && [[ "$e" =~ ^pipe:\[[0-9]+\]$ ]] && [ "$(fd_mode "$1" "$2" "$3")" = "$4" ] || return 1
  printf '%s\n' "$e"
}

# server_holds <proc> <server-pid> <pipe> <mode>: the server has <pipe> open
# in <mode>.
server_holds() {
  local d
  for d in "$1/$2"/fd/*; do
    [ "$(readlink "$d" 2>/dev/null)" = "$3" ] && [ "$(fd_mode "$1" "$2" "${d##*/}")" = "$4" ] && return 0
  done
  return 1
}

# drain_clean <first|later>: one clean look. The hold report shows no walker
# and no turn and is quiet (and held, on every promotion but the first);
# every pause this promotion owns is still paused; the server has no child
# process but its one layout browser. Prints why not, otherwise; when clean,
# DRAIN_ENDED holds the owned pauses this look saw ended.
drain_clean() {
  local r i st kids
  r="$(hold_report srv_req)" || { echo "$r"; return 1; }
  jq -e '.walkers == [] and .turns == [] and .quiet == true' <<< "$r" >/dev/null ||
    { echo "the server reports walkers, turns or recent writes"; return 1; }
  if [ "$1" != first ]; then
    jq -e '.held == true' <<< "$r" >/dev/null || { echo "the server is not held"; return 1; }
  fi
  # Decision 0088: clean only when every root this promotion paused is
  # paused or ended (an ended one counts, decision 0082) and so is every run
  # beneath them; ended ones are reported, with no claim about whose pause
  # it was.
  DRAIN_ENDED=(); DRAIN_BENEATH=()
  local ids roots rows
  ids="$(owned_ids)" || { echo "cannot read the journal's owned pauses"; return 1; }
  for i in $ids; do
    st="$(srv_req GET "/api/v1/instances/$i")"
    [ "${st%% *}" = 200 ] || { echo "cannot read $i (${st%% *})"; return 1; }
    case "$(jq -r .state <<< "${st#* }" 2>/dev/null)" in
      paused) ;;
      completed|failed|cancelled) DRAIN_ENDED+=("$i") ;;
      *) echo "$i is no longer paused"; return 1 ;;
    esac
  done
  roots="$(journal_get '[.owned[]? | select(.root) | .id]')" || { echo "cannot read the journal's owned pauses"; return 1; }
  rows="$(beneath "$roots")" || { echo "cannot read the runs beneath the paused roots"; return 1; }
  while IFS= read -r i; do
    [ -n "$i" ] || continue
    case "$(jq -r .state <<< "$i")" in
      paused) ;;
      completed|failed|cancelled)
        local u; u="$(jq -r .id <<< "$i")"
        if grep -qx -- "$u" <<< "$ids"; then # one of ours: reported as ours, once
          printf '%s\n' "${DRAIN_ENDED[@]}" | grep -qx -- "$u" || DRAIN_ENDED+=("$u")
        else
          DRAIN_BENEATH+=("$u")
        fi ;;
      *) echo "$(jq -r .id <<< "$i") under a root this promotion paused is $(jq -r .state <<< "$i")"; return 1 ;;
    esac
  done <<< "$rows"
  local P="${PROMOTE_PROC:-/proc}" k others="" browsers=0
  kids="$(cat "$P/$SRV_PID"/task/*/children 2>/dev/null)" || { echo "cannot read the server's child processes"; return 1; }
  # The server's own layout browser is not work in flight (decision 0074).
  # Only one: a second child that also passes is not the server's.
  for k in $kids; do
    if [ "$browsers" = 0 ] && layout_browser_child "$P" "$SRV_PID" "$k" "$SRV_BROWSER"; then browsers=1; else others="$others $k:$(tr -d '\n' < "$P/$k/comm" 2>/dev/null || echo '?')"; fi
  done
  [ -z "$others" ] || { echo "the server has child processes ($others )"; return 1; }
}

# drain <first|later>: sweep every SWEEP_EVERY seconds until two clean looks
# at least DRAIN_GAP seconds apart by `date +%s` (a sleep cut short never
# counts). After PROMOTE_DRAIN_TIMEOUT seconds (default 1800) it gives up:
# everything stays paused and the hold flag stays, for the owner.
drain() {
  local start now t1="" why="" limit="${PROMOTE_DRAIN_TIMEOUT:-1800}" fence="" i
  [ "$1" != first ] || fence="; admission was not fenced (the server reports configured: false), so a run admitted after the last sweep fails at the restart"
  DRAIN_FENCE="$fence" # cleanup past the deadline reports it too
  local reg out
  start="$(date +%s)"
  DRAIN_DEADLINE=$((start + limit))
  # Past the deadline, the drain stops at once: everything stays paused
  # (nothing is resumed), and the hold flag stays.
  timed_out() {
    owner_inventory
    notify "- the drain timed out after ${limit}s: ${why:-no two clean looks ${DRAIN_GAP}s apart}$fence"
    journal_set needs_owner "$(jq -cn --arg w "${why:-}" '{stopped: ("drain timeout: " + $w)}')"
    die "did not drain in ${limit}s (${why:-no two clean looks ${DRAIN_GAP}s apart}); everything is left paused and the hold flag in place$fence: stop for the owner"
  }
  while :; do
    drain_expired && timed_out
    sweep_new_running
    drain_expired && timed_out
    reg="$(registered_paused)" || exit 1
    [ -z "$reg" ] || stop_for_owner "paused instances hold timer or webhook registrations a restart would lose: $(tr '\n' ' ' <<< "$reg")"
    now="$(date +%s)"
    # drain_clean runs in this shell (not a subshell) so DRAIN_ENDED survives.
    out="$(mktemp)"
    # why keeps the last look's reason, for the timeout report.
    if drain_clean "$1" > "$out"; then
      # A pass that ended past the deadline does not count.
      if [ -n "$t1" ] && [ $((now - t1)) -ge "$DRAIN_GAP" ] && ! drain_expired; then
        rm -f "$out"
        # Merged only into the journal this drain read: one that has lost its
        # manifest or ownership list since is never recreated as drained.
        local done_state
        done_state="$(journal_next 'if (.manifest | type) == "array" and (.owned | type) == "array"
            then . + {drain: {clean_at: [$a, $b]}, ended_owned: $e, ended_beneath: $u, phase: "drained"} else error("journal lost") end' \
          --argjson a "$t1" --argjson b "$now" \
          --argjson e "$(printf '%s\n' "${DRAIN_ENDED[@]}" | jq -Rsc 'split("\n") | map(select(length > 0))')" \
          --argjson u "$(printf '%s\n' "${DRAIN_BENEATH[@]}" | jq -Rsc 'split("\n") | map(select(length > 0))')")" ||
          die "the journal lost its manifest or ownership list during the drain; stop for the owner"
        journal_write "$done_state"
        for i in $(journal_get '.ended_owned[]'); do notify "- paused by this promotion, then ended on its own (not resumed): $i"; done
        for i in $(journal_get '.ended_beneath[]'); do notify "- ended under a root this promotion paused: $i"; done
        return 0
      fi
      [ -n "$t1" ] || t1="$now"
    else
      why="$(cat "$out")"; t1=""
    fi
    rm -f "$out"
    sleep "$SWEEP_EVERY"
  done
}

main() {
  [ $# -ge 1 ] || usage
  local cmd="$1"; shift
  case "$cmd" in run|dry-run|recover|watch) ;; *) usage ;; esac
  local target="" approve="" first="" rehearsal="" foreground=0 seen=" " opt
  while [ $# -gt 0 ]; do
    opt="$1"
    case "$opt" in --target|--approve|--first-promotion|--change-set|--rehearsal|--foreground|--announced) ;; *) usage ;; esac
    # Any prod target refuses at once, before anything else is looked at.
    if [ "$opt" = --target ] && [ "${2:-}" = prod ]; then refuse_prod; fi
    case "$seen" in *" $opt "*) die "$opt given more than once" ;; esac
    seen="$seen$opt "
    case "$opt" in
      --foreground) foreground=1; shift; continue ;;
      --announced) PROMOTE_ANNOUNCED=1; shift; continue ;;
      --change-set) die "a change set was given; this version promotes builds only (change set steps are the next version)" ;;
    esac
    [ $# -ge 2 ] || die "$opt needs a value"
    case "$opt" in
      --target) target="$2" ;;
      --approve) approve="$2" ;;
      --first-promotion) first="$2" ;;
      --rehearsal) rehearsal="$2" ;;
    esac
    shift 2
  done
  case "$target" in
    dev) [ "$cmd" = dry-run ] || die "target dev takes only dry-run" ;;
    disposable:/?*) [ "$cmd" != dry-run ] || die "dry-run takes only target dev" ;;
    *) die "unknown target '$target' (prod, dev or disposable:<absolute dir>)" ;;
  esac
  if [ "$foreground" != 1 ] && ! in_transient_unit; then
    die "run me inside the transient unit: systemd-run --unit=${TRANSIENT_UNIT%.service} ... (or --foreground, for tests and dev only)"
  fi
  take_lock
  if [ "$cmd" = dry-run ]; then
    dry_run "$rehearsal" "$approve"
    return 0
  fi
  : "$first"
  die "$cmd: not implemented yet"
}

# Executed, not sourced (the tests source it for its functions).
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  main "$@"
fi
