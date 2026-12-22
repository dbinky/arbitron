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
# (arb-gate-<pid>-<time>-<random>). Before the engine starts, a watcher runs
# in its own session (setsid; without setsid the runner refuses, exit 125)
# and is ready: it reads a FIFO the runner holds open, on which the engine's
# own process first writes its pid and the runner, when the run ends by
# itself, writes its exit status. When the FIFO closes without a status
# (the runner died, by any signal: a TERM or HUP, or a SIGKILL, as an
# Arbitron cancel kills the node's whole process group), the watcher kills
# the container by name, retrying while the container may still be in
# creation: until a kill succeeds, for as long as the engine's run lives
# and for 30 seconds after. The runner traps nothing: the watcher is the
# one way its container dies. A runner started in the background by a
# non-interactive shell (gates.sh starts it so) ignores INT: gates.sh
# sends it TERM.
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
command -v setsid >/dev/null 2>&1 || fail "setsid not found (the container's watcher needs its own session)"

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

# The watcher: $1 engine, $2 name, $3 a private directory holding the FIFO
# w. It marks itself ready, opens w (the runner then holds the write end),
# removes the directory, and reads "pid <n>" (the engine's run) and "done
# <status>" (ends it with that status). At the FIFO's end without a status,
# it kills the container, retrying every
# half second until a kill succeeds, as long as the run lives, then 30
# seconds more (the engine may still be creating it).
# shellcheck disable=SC2016 # the watcher's own script
WATCH=': > "$3/ready"; exec < "$3/w"; rm -rf "$3"; p=""
while IFS= read -r l; do case "$l" in "pid "*) p="${l#pid }" ;; "done "*) exit "${l#done }" ;; esac; done
g=0
until "$1" kill "$2" >/dev/null 2>&1; do
  if ! kill -0 "$p" 2>/dev/null; then g=$((g + 1)); [ "$g" -le 60 ] || exit 125; fi
  sleep 0.5
done
exit 125'
W="$(mktemp -d)" || fail "cannot make the watcher's directory"
mkfifo "$W/w" || { rm -rf "$W"; fail "cannot make the watcher's FIFO"; }
setsid sh -c "$WATCH" _ "$ENGINE" "$NAME" "$W" < /dev/null > /dev/null 2>&1 &
i=0
until [ -e "$W/ready" ]; do
  [ "$i" -lt 100 ] || { rm -rf "$W"; fail "the container's watcher did not start"; }
  sleep 0.1; i=$((i + 1))
done
exec 7> "$W/w"
# shellcheck disable=SC2016 # the engine's own pid, then the engine
sh -c 'printf "pid %s\n" "$$" >&7 || exit 125; exec "$@" 7>&-' _ "$ENGINE" "$@" &
rc=0
wait "$!" || rc=$?
printf 'done %s\n' "$rc" >&7 || true
exit "$rc"
