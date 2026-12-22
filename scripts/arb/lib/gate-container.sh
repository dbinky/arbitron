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
# The container dies with the runner. Each gets a unique --name
# (arb-gate-<pid>-<time>-<random>). A TERM, INT or HUP ends the runner, and
# its EXIT trap kills the container by name before it exits. A SIGKILL (an
# Arbitron cancel kills the node's whole process group) cannot be trapped:
# the engine's run reports its exit status down a pipe to a watcher in its
# own session (setsid, when the host has it), and when the pipe closes
# without one (everything here was killed), the watcher kills the container.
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
NAME="arb-gate-$$-$(date +%s)-$(od -An -N4 -tx4 /dev/urandom 2>/dev/null | tr -cd '0-9a-f')"
# --entrypoint= clears the image's own entrypoint (the dev tools image starts
# the dev server by default): the container runs only the gate's command.
set -- "$@" run --rm --pull=never --init --name "$NAME" --entrypoint= --network none \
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

# watch: the watcher (stdin: the pipe from the run). "done <status>" ends it
# with that status; anything else, the pipe's end included, kills the container.
# shellcheck disable=SC2016 # the watcher's own script
WATCH='IFS= read -r l; case "$l" in "done "*) exit "${l#done }" ;; esac; "$1" kill "$2" >/dev/null 2>&1; exit 125'
watch() {
  if command -v setsid >/dev/null 2>&1; then setsid sh -c "$WATCH" _ "$ENGINE" "$NAME"
  else sh -c "$WATCH" _ "$ENGINE" "$NAME"; fi
}
DONE=""
trap 'trap "" HUP INT TERM; [ -n "$DONE" ] || "$ENGINE" kill "$NAME" >/dev/null 2>&1' EXIT
trap 'exit 1' HUP INT TERM
exec 4>&1
{ rc=0; "$ENGINE" "$@" >&4 4>&- || rc=$?; printf 'done %s\n' "$rc"; } | watch 4>&- >/dev/null 2>&1 &
rc=0
wait "$!" || rc=$?
DONE=1
exit "$rc"
