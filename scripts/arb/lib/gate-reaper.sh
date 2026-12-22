#!/bin/sh
# gate-reaper.sh: removes the gate containers whose runner is gone.
#
#   gate-reaper.sh
#
# gate-container.sh labels each container with its runner: arb.gate.pid,
# arb.gate.start (the runner's start time, field 22 of /proc/<pid>/stat) and
# arb.gate.pidns (its pid namespace). The runner kills its container on any
# exit it sees; a SIGKILL (an Arbitron cancel kills the node's whole process
# group) runs no trap, and the container would run on. This script removes
# (docker rm -f) every container, running or not, labelled arb.gate.pid whose
# runner no longer exists: no process with that pid, or one with another
# start time (the pid was reused). A container from another pid namespace is
# left alone (its pids mean nothing here); one whose labels are not numbers
# is removed (it claims to be a gate container, and no live runner can be
# shown to own it). A live runner's container is never touched.
#
# gates.sh runs it before its first gate. It is safe to run at any time, from
# cron or a systemd timer, every minute, as the user the gates run as. Every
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

# start_of <pid>: its start time, or nothing when there is no such process.
start_of() { sed 's/.*) //' "/proc/$1/stat" 2>/dev/null | cut -d' ' -f20; }

NS="$(readlink /proc/self/ns/pid 2>/dev/null)" || NS=""
case "$NS" in pid:\[[0-9]*\]) ;; *) echo "gate-reaper: cannot read the pid namespace (/proc)" >&2; exit 1 ;; esac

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
    *) case "$pid" in 0*) ;; *) [ "$(start_of "$pid")" != "$start" ] || continue ;; esac ;;
  esac
  timeout -s KILL 10 "$ENGINE" rm -f "$id" >/dev/null 2>&1 || { echo "gate-reaper: cannot remove $id" >&2; rc=1; }
done
exit "$rc"
