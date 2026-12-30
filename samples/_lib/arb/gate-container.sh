#!/bin/sh
# gate-container.sh: gates.sh's default runner. Runs one command of branch code
# in a throwaway container (ARB design §9, "Where untrusted code runs"):
# no network, no credentials, no real user's home, the tree mounted
# read-write at the same path, and read-only Go module and npm caches.
#
#   gate-container.sh <root> <cwd> <cmd> [args...]
#
# root   absolute directory mounted read-write at the same path: a snapshot
#        of one commit that gates.sh made outside the workspace. A root that
#        holds git metadata (.git) is refused: the container gets the
#        snapshot and nothing else.
# cwd    absolute working directory inside root
#
# Environment (set on the script node; none of it reaches the container
# except as listed):
#   ARB_GATE_IMAGE        the dev tools image (required; never pulled)
#   ARB_GATE_ENGINE       docker (default) or podman
#   ARB_GATE_GOMODCACHE   absolute host Go module cache, mounted read-only
#   ARB_GATE_NPM_CACHE    absolute host npm cache, mounted read-only
#   ARB_GATE_MEMORY       --memory limit (for example 8g)
#   ARB_GATE_CPUS         --cpus limit
#   ARB_GATE_RO           set by gates.sh, not the node: an absolute directory
#                         outside root (the prepared dashboard dependencies),
#                         mounted read-only at the same path
#
# Seccomp: the container runs under gate-seccomp.json, the file beside this
# script (byte-identical to deploy/dev/seccomp-dev.json, the dev server's
# profile), passed as --security-opt seccomp=<path>. The engine's default
# profile refuses syscalls the repository's sandbox script tests need. A
# missing or unreadable profile exits 125 without starting a container;
# there is no fallback to the default or an unconfined profile.
# The go test time limits (-timeout) are chosen by gates.sh (TIME LIMITS in
# its header), not here.
#
# Inside: HOME=/tmp/home, GOCACHE=/tmp/gocache, GOFLAGS="-mod=readonly
# -buildvcs=false", GOPROXY=off, GOSUMDB=off, GOTOOLCHAIN=local, npm offline
# from the cache, CI=1. No host environment variable is forwarded. A module
# or package missing from the caches fails the command rather than opening
# the network.
#
# The container dies with the runner. It is started with --cidfile (the
# engine writes its immutable id there) and labelled arb.gate.pid (this
# runner's pid), arb.gate.start (its start time, field 22 of /proc/<pid>/stat)
# and arb.gate.pidns (its pid namespace). On any exit of the runner that is
# not the run's own end (a TERM or HUP, or the engine client dying or
# failing: a status of 125 or more), its EXIT trap removes that id (docker
# rm -f: created or running): it waits for the id (at most 10 seconds,
# while the client lives, for a container still being created), then tries
# at most 3 times, each engine call bounded by timeout(1) (5 seconds, then
# SIGKILL: the trap ignores TERM, and so would the engine). A container
# whose id comes too late, or that every try missed, is left to the reaper.
# A signal ends the runner with status 1, through that trap. A SIGKILL of
# the runner (an Arbitron cancel kills the node's whole process group) runs
# no trap: gate-reaper.sh, beside this script,
# removes every gate container whose runner (pid and start time, in the
# reaper's own pid namespace) no longer exists. gates.sh runs it before its
# first gate; cron or a systemd timer can run it every minute. Nothing else
# runs beside the container: no watcher, no setsid. A runner started in the
# background by a non-interactive shell (gates.sh starts it so) ignores INT:
# gates.sh sends it TERM. Linux only (/proc).
#
# Exit 125 when the container cannot be started (bad arguments, no image, no
# engine); otherwise the command's own exit status.
set -eu

fail() { echo "gate-container: $*" >&2; exit 125; }

[ $# -ge 3 ] || fail "usage: gate-container.sh <root> <cwd> <cmd> [args...]"
ROOT="$1"; CWD="$2"; shift 2

case "$ROOT" in /*) ;; *) fail "root must be absolute: $ROOT" ;; esac
case "$CWD" in /*) ;; *) fail "cwd must be absolute: $CWD" ;; esac
case "$ROOT$CWD" in *:*|*,*) fail "root and cwd must not contain ':' or ','" ;; esac
[ -d "$ROOT" ] || fail "root is not a directory: $ROOT"
[ -d "$CWD" ] || fail "cwd is not a directory: $CWD"
[ "$ROOT" = / ] || ROOT="${ROOT%/}"
[ "$ROOT" != / ] || fail "root must not be /"
case "$CWD/" in "$ROOT"/*) ;; *) fail "cwd is not inside root: $CWD" ;; esac
[ ! -e "$ROOT/.git" ] || fail "root holds git metadata (.git): mount a snapshot, never a work tree"

# The seccomp profile beside this script (byte-identical to the dev server's
# deploy/dev/seccomp-dev.json). Missing or unreadable: no container, never
# the engine's default or an unconfined profile.
HERE="$(cd "$(dirname "$0")" && pwd)" || fail "cannot locate the script directory"
SECCOMP="$HERE/gate-seccomp.json"
[ -f "$SECCOMP" ] && [ -r "$SECCOMP" ] || fail "seccomp profile missing or unreadable: $SECCOMP"

IMAGE="${ARB_GATE_IMAGE:-}"
[ -n "$IMAGE" ] || fail "ARB_GATE_IMAGE not set: no gate container image configured"
case "$IMAGE" in -*) fail "ARB_GATE_IMAGE must not begin with '-'" ;; esac
ENGINE="${ARB_GATE_ENGINE:-docker}"
case "$ENGINE" in docker|podman) ;; *) fail "ARB_GATE_ENGINE must be docker or podman: $ENGINE" ;; esac
command -v "$ENGINE" >/dev/null 2>&1 || fail "$ENGINE not found"
command -v timeout >/dev/null 2>&1 || fail "timeout not found (every engine call is bounded)"

# cache_mount <var> <dir> <target>: validate an optional read-only cache.
check_cache() {
  case "$2" in
    "") return 1 ;;
    /*) ;;
    *) fail "$1 must be absolute: $2" ;;
  esac
  case "$2" in *:*|*,*) fail "$1 must not contain ':' or ','" ;; esac
  [ -d "$2" ] || fail "$1 is not a directory: $2"
  return 0
}

# The command is in "$@". Append the engine options after it, then rotate the
# command to the end, so no argument is ever re-split.
N=$#
# This runner's identity, for the labels the reaper reads.
START="$(sed 's/.*) //' "/proc/$$/stat" 2>/dev/null | cut -d' ' -f20)"
case "$START" in ''|*[!0-9]*) fail "cannot read this runner's start time from /proc/$$/stat" ;; esac
PIDNS="$(readlink "/proc/$$/ns/pid" 2>/dev/null)" || PIDNS=""
case "$PIDNS" in pid:\[[0-9]*\]) ;; *) fail "cannot read this runner's pid namespace from /proc/$$/ns/pid" ;; esac
W="$(mktemp -d)" || fail "cannot make the runner's directory"
CIDF="$W/cid"
# stop: the EXIT trap. Unless the run ended by itself (the engine client
# exited with a status below 125: the container's own), remove the
# container by its id: wait (at most 10s, while the client lives) for the
# engine to write the id of a container still being created, then rm -f it
# (a created container and a running one alike: the engine writes the id
# at creation and starts the container after, and refuses to kill one not
# yet running), up to 3 tries of at most 5s each. A container whose id
# comes later, or that outlives every try, is the reaper's: its labels name
# this runner, gone by then.
EP=""; RC=""
# shellcheck disable=SC2317,SC2329 # the EXIT trap (older shellcheck reports it as SC2317)
stop() {
  case "$RC" in ''|12[5-9]|1[3-9][0-9]|2[0-9][0-9]) ;; *) rm -rf "$W"; return 0 ;; esac
  _i=0
  while [ ! -s "$CIDF" ] && [ -n "$EP" ] && [ "$_i" -lt 20 ] && kill -0 "$EP" 2>/dev/null; do sleep 0.5; _i=$((_i + 1)); done
  _cid="$(cat "$CIDF" 2>/dev/null)" || _cid=""
  case "$_cid" in ''|*[!0-9a-f]*) ;; *)
    _i=1
    until timeout -s KILL 5 "$ENGINE" rm -f "$_cid" >/dev/null 2>&1; do
      [ "$_i" -lt 3 ] || { echo "gate-container: cannot remove container $_cid (gate-reaper.sh will)" >&2; break; }
      _i=$((_i + 1)); sleep 1
    done ;;
  esac
  rm -rf "$W"
}
trap 'trap "" HUP INT TERM; stop' EXIT
trap 'exit 1' HUP INT TERM
# --entrypoint= clears the image's own entrypoint (the dev tools image starts
# the dev server by default): the container runs only the gate's command.
set -- "$@" run --rm --pull=never --init --cidfile "$CIDF" \
  --label "arb.gate.pid=$$" --label "arb.gate.start=$START" --label "arb.gate.pidns=$PIDNS" \
  --entrypoint= --network none \
  --cap-drop ALL --security-opt no-new-privileges --security-opt "seccomp=$SECCOMP" \
  --user "$(id -u):$(id -g)" \
  -v "$ROOT:$ROOT" -w "$CWD" \
  -e HOME=/tmp/home -e GOCACHE=/tmp/gocache \
  -e "GOFLAGS=-mod=readonly -buildvcs=false" -e GOPROXY=off -e GOSUMDB=off -e GOTOOLCHAIN=local \
  -e npm_config_offline=true -e npm_config_update_notifier=false -e npm_config_audit=false \
  -e npm_config_fund=false -e CI=1
if check_cache ARB_GATE_GOMODCACHE "${ARB_GATE_GOMODCACHE:-}"; then
  set -- "$@" -v "$ARB_GATE_GOMODCACHE:/cache/gomod:ro" -e GOMODCACHE=/cache/gomod
fi
if check_cache ARB_GATE_NPM_CACHE "${ARB_GATE_NPM_CACHE:-}"; then
  set -- "$@" -v "$ARB_GATE_NPM_CACHE:/cache/npm:ro" -e npm_config_cache=/cache/npm
fi
if [ -n "${ARB_GATE_RO:-}" ]; then
  # gates.sh's prepared dependencies: mounted read-only at the same path, and
  # never the root or anything inside or above it.
  check_cache ARB_GATE_RO "$ARB_GATE_RO" || true
  RO="${ARB_GATE_RO%/}"
  case "$RO/" in "$ROOT"/*) fail "ARB_GATE_RO must lie outside root: $RO" ;; esac
  case "$ROOT/" in "$RO"/*) fail "ARB_GATE_RO must not contain root: $RO" ;; esac
  set -- "$@" -v "$RO:$RO:ro"
fi
if [ -n "${ARB_GATE_MEMORY:-}" ]; then
  case "$ARB_GATE_MEMORY" in *[!0-9kmgKMG]*) fail "ARB_GATE_MEMORY is not a size: $ARB_GATE_MEMORY" ;; esac
  set -- "$@" --memory "$ARB_GATE_MEMORY"
fi
if [ -n "${ARB_GATE_CPUS:-}" ]; then
  case "$ARB_GATE_CPUS" in *[!0-9.]*) fail "ARB_GATE_CPUS is not a number: $ARB_GATE_CPUS" ;; esac
  set -- "$@" --cpus "$ARB_GATE_CPUS"
fi
set -- "$@" "$IMAGE"

i=0
while [ "$i" -lt "$N" ]; do
  a="$1"; shift; set -- "$@" "$a"
  i=$((i + 1))
done

"$ENGINE" "$@" < /dev/null &
EP=$!
rc=0
wait "$EP" || rc=$?
RC="$rc"
exit "$rc"
