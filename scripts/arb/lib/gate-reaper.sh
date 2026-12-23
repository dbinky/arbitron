#!/bin/sh
# gate-reaper.sh: removes the gate containers whose runner is gone.
#
#   gate-reaper.sh
#
# gate-container.sh labels each container with its runner: arb.gate.pid,
# arb.gate.start (the runner's start time, field 22 of /proc/<pid>/stat) and
# arb.gate.pidns (its pid namespace). The runner removes its container on
# any exit it sees; a SIGKILL (an Arbitron cancel kills the node's whole
# process group) runs no trap, and the container would run on, as would one
# whose id came after the runner stopped waiting for it. This script removes
# (docker rm -f) every container, running or not, labelled arb.gate.pid whose
# runner is shown to be gone: no process with that pid, a zombie (state Z or
# X in /proc/<pid>/stat), or one with another start time (the pid was
# reused). A runner whose /proc/<pid>/stat cannot be read or parsed while
# its pid still shows may be alive: its container is left alone and
# reported (exit 1). A container from another pid namespace is
# left alone (its pids mean nothing here); one whose labels are not numbers
# is removed (it claims to be a gate container, and no live runner can be
# shown to own it). A live runner's container is never touched.
#
# gates.sh runs it before its first gate. It is safe to run at any time, from
# cron or a systemd timer, every minute, as the user the gates run as.
# REQUIREMENT: it must run as the same user as the gates, and is not
# supported with /proc mounted hidepid (other than 0) against other users'
# runners: a hidden live runner is indistinguishable from a dead one. It
# refuses to act (exit 1, nothing removed) unless a check of /proc/mounts
# succeeds in showing /proc with no hidepid. Every
# engine call is bounded by timeout(1) (10 seconds, then SIGKILL: a signal
# the caller ignores is ignored by the engine too, so TERM could not bound it).
#
# Environment: ARB_GATE_ENGINE, docker (default) or podman, as for
# gate-container.sh.
#
# Exit 0: nothing left to remove (or no engine installed). Exit 1: a
# container could not be listed, read or removed. Exit 2: bad environment.
set -u

ENGINE="${ARB_GATE_ENGINE:-docker}"
case "$ENGINE" in docker|podman) ;; *) echo "gate-reaper: ARB_GATE_ENGINE must be docker or podman: $ENGINE" >&2; exit 2 ;; esac
command -v "$ENGINE" >/dev/null 2>&1 || exit 0
command -v timeout >/dev/null 2>&1 || { echo "gate-reaper: timeout not found" >&2; exit 1; }

# owner <pid> <start>: is the runner alive? 0: yes (that pid, that start
# time, not a zombie). 1: confirmed gone: no /proc/<pid>; or its state is Z
# (a zombie: exited, not yet reaped) or X (dead); or another start time (the
# pid was reused). 2: unknown: its stat cannot be read or parsed while the
# pid still shows; the caller spares the container and reports.
owner() {
  _ow_p="$1"; _ow_s="$2"
  [ -e "/proc/$_ow_p" ] || return 1
  _ow_st="$(cat "/proc/$_ow_p/stat" 2>/dev/null)" || { [ -e "/proc/$_ow_p" ] && return 2; return 1; }
  case "$_ow_st" in *") "*) ;; *) return 2 ;; esac
  _ow_st="${_ow_st##*) }"
  set -f
  # shellcheck disable=SC2086 # the fields after the command name, by design
  set -- $_ow_st
  set +f
  _ow_state="${1:-}"; _ow_start="${20:-}"
  case "$_ow_start" in ''|*[!0-9]*) return 2 ;; esac
  case "$_ow_state" in Z|X|x) return 1 ;; [A-Za-z]) ;; *) return 2 ;; esac
  [ "$_ow_start" = "$_ow_s" ] || return 1
  return 0
}

NS="$(readlink /proc/self/ns/pid 2>/dev/null)" || NS=""
case "$NS" in pid:\[[0-9]*\]) ;; *) echo "gate-reaper: cannot read the pid namespace (/proc)" >&2; exit 1 ;; esac
# A /proc mounted hidepid (other than 0) hides other users' live processes:
# their runners would look gone. Go on only after the check SUCCEEDS in
# showing a proc filesystem at /proc with no such hidepid; anything else (a
# hidepid, an unreadable /proc/mounts, no /proc line, the check failing to
# run) refuses.
MOUNTS="$(cat /proc/mounts 2>/dev/null)" || MOUNTS=""
if ! printf '%s\n' "$MOUNTS" | awk '$2 == "/proc" && $3 == "proc" { seen = 1; n = split($4, o, ",")
    for (i = 1; i <= n; i++) if (o[i] ~ /^hidepid=/ && o[i] != "hidepid=0" && o[i] != "hidepid=off") bad = 1 }
    END { exit (seen && !bad) ? 0 : 1 }'; then
  echo "gate-reaper: cannot confirm /proc is mounted without hidepid (hidepid set, /proc/mounts unreadable, or the check failed): another user's live runner would look gone; removing nothing" >&2
  exit 1
fi

# Engine output goes to files, never a pipe: a killed engine call whose
# leftovers still hold a pipe open would hold this script too.
D="$(mktemp -d)" || { echo "gate-reaper: cannot make a temporary directory" >&2; exit 1; }
trap 'trap "" HUP INT TERM; rm -rf "$D"' EXIT
trap 'exit 1' HUP INT TERM
timeout -s KILL 10 "$ENGINE" ps -aq --no-trunc --filter label=arb.gate.pid > "$D/ids" 2>/dev/null || {
  echo "gate-reaper: cannot list the gate containers" >&2; exit 1; }
IDS="$(cat "$D/ids")" || exit 1

rc=0
for id in $IDS; do
  case "$id" in *[!0-9a-f]*) echo "gate-reaper: not a container id: $id" >&2; rc=1; continue ;; esac
  timeout -s KILL 10 "$ENGINE" inspect --format \
    '{{index .Config.Labels "arb.gate.pid"}} {{index .Config.Labels "arb.gate.start"}} {{index .Config.Labels "arb.gate.pidns"}}' \
    "$id" > "$D/labels" 2>/dev/null || { echo "gate-reaper: cannot read the labels of $id" >&2; rc=1; continue; }
  l="$(cat "$D/labels")" || { rc=1; continue; }
  set -f
  # shellcheck disable=SC2086 # three space-separated fields, by design
  set -- $l
  set +f
  pid="${1:-}"; start="${2:-}"; ns="${3:-}"
  [ "$ns" = "$NS" ] || continue
  case "$pid$start" in
    ''|*[!0-9]*) ;;
    *) case "$pid" in 0*) ;; *)
         o=0; owner "$pid" "$start" || o=$?
         case "$o" in
           0) continue ;;
           1) ;;
           *) echo "gate-reaper: cannot read the runner (pid $pid) of $id: left alone" >&2; rc=1; continue ;;
         esac ;;
       esac ;;
  esac
  timeout -s KILL 10 "$ENGINE" rm -f "$id" >/dev/null 2>&1 || { echo "gate-reaper: cannot remove $id" >&2; rc=1; }
done
exit "$rc"
