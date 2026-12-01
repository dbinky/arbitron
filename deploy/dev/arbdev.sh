#!/bin/bash
# arbdev.sh: run an Arbitron dev/test server in Docker (:9090), next to prod.
#
#   arbdev.sh init                  create the persistent home: config, env file
#                                   with a fresh dev master key (never overwrites)
#   arbdev.sh build-tools           build the tools image (deploy/dev/Dockerfile),
#                                   plus the local layer if there is one
#   arbdev.sh stage <ref>           build <ref> of this repo into builds/<sha>/
#                                   (binary + bundled samples + BUILD.json)
#   arbdev.sh deploy <sha|ref>      stage if needed, point builds/current at it,
#                                   (re)start the container, wait for health
#   arbdev.sh status                current build, container state, health
#   arbdev.sh logs                  follow the container log
#
# Layout under ARB_DEV_ROOT (default ~/.arbitron-dev):
#   home/                 bind-mounted at /home/arbitron (persistent)
#   builds/<sha>/         arbitron, samples/, BUILD.json
#   builds/current        symlink to <sha>, switched atomically
#   builds/deployed.log   one line per deploy
#   local-image/          optional, never in git: a Dockerfile starting
#                         `FROM arbitron-dev-tools:latest` that adds your own
#                         projects' toolchains; dev then runs that image
#
# Design: docs/designs/2026-11-30-arb-workflows-design.md §9a.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="${ARB_DEV_REPO:-$(cd "$SCRIPT_DIR/../.." && pwd)}"
ROOT="${ARB_DEV_ROOT:-$HOME/.arbitron-dev}"
DOCKER="${ARB_DEV_DOCKER:-docker}"
GO="${ARB_DEV_GO:-go}"
PORT="${ARB_DEV_PORT:-9090}"
HEALTH_URL="${ARB_DEV_HEALTH_URL:-http://127.0.0.1:$PORT/api/v1/health}"
HEALTH_TIMEOUT="${ARB_DEV_HEALTH_TIMEOUT:-120}"
BASE_IMAGE=arbitron-dev-tools:latest
LOCAL_IMAGE=arbitron-dev-tools:local
LOCAL_DIR="$ROOT/local-image"
export ARB_DEV_ROOT="$ROOT"
# The image's arbitron user owns the bind-mounted home, so it takes the host
# user's ids.
export ARB_DEV_UID="${ARB_DEV_UID:-$(id -u)}" ARB_DEV_GID="${ARB_DEV_GID:-$(id -g)}"
if [ -f "$LOCAL_DIR/Dockerfile" ]; then
  export ARB_DEV_IMAGE="$LOCAL_IMAGE"
else
  export ARB_DEV_IMAGE="$BASE_IMAGE"
fi

die() { echo "arbdev: $*" >&2; exit 1; }
compose() { "$DOCKER" compose -f "$SCRIPT_DIR/compose.yaml" "$@"; }

# build_tools: build the base image under its own tag, then the local layer
# (if any) on top of it.
cmd_build_tools() {
  ARB_DEV_IMAGE="$BASE_IMAGE" compose build "$@"
  if [ -f "$LOCAL_DIR/Dockerfile" ]; then
    "$DOCKER" build -t "$LOCAL_IMAGE" "$LOCAL_DIR"
  fi
}

cmd_init() {
  local h="$ROOT/home/.arbitron"
  mkdir -p "$h/data" "$h/logs" "$h/workspaces" "$h/secrets" "$ROOT/builds"
  chmod 700 "$h/secrets"
  if [ ! -f "$h/config.yaml" ]; then
    cat > "$h/config.yaml" <<'YAML'
# Arbitron dev/test server (Docker, :9090). Local mode, LAN-only.
# Paths are inside the container; /home/arbitron is the persistent mount.
server:
  host: "0.0.0.0"
  port: 9090
database:
  path: "/home/arbitron/.arbitron/data/arbitron.db"
workspace:
  path: "/home/arbitron/.arbitron/workspaces"
llm:
  provider: "claude-cli"
  binarypath: "/usr/bin/claude"
  skippermissions: false
logging:
  level: "info"
  file: "/home/arbitron/.arbitron/logs/arbitron.log"
auth:
  mode: "local"
samples:
  seed: true
  sourcedir: "/opt/arbitron/builds/current/samples"
queue:
  globalcap: 16
  perusercap: 8
YAML
    echo "arbdev: wrote $h/config.yaml"
  fi
  if [ ! -f "$h/arbitron.env" ]; then
    ( umask 077
      { echo "# Arbitron dev secrets: sourced by the container entrypoint. Never commit."
        echo "# Dev's OWN master key (not prod's)."
        printf 'ARBITRON_MASTER_KEY=%s\n' "$(head -c 32 /dev/urandom | base64 | tr -d '\n')"
        echo "# Same as prod: codex interactive_agent nodes run via codex exec + exec resume."
        echo "ARBITRON_CODEX_INTERACTIVE_VERIFIED=true"
      } > "$h/arbitron.env" )
    echo "arbdev: wrote $h/arbitron.env (new dev master key)"
  fi
  chmod 600 "$h/arbitron.env"
}

resolve_sha() { git -C "$REPO" rev-parse --verify "$1^{commit}" 2>/dev/null || die "unknown ref: $1"; }

cmd_stage() {
  [ $# -eq 1 ] || die "usage: arbdev.sh stage <ref>"
  local sha dir tmp
  sha="$(resolve_sha "$1")"
  dir="$ROOT/builds/$sha"
  if [ -x "$dir/arbitron" ] && [ -f "$dir/BUILD.json" ]; then
    echo "arbdev: $sha already staged"; return 0
  fi
  tmp="$(mktemp -d)"
  rm -rf "$dir.partial"
  mkdir -p "$dir.partial/samples"
  if ! { git -C "$REPO" archive "$sha" | tar -x -C "$tmp" \
         && ( cd "$tmp" && CGO_ENABLED=0 "$GO" build -trimpath -o "$dir.partial/arbitron" ./cmd/arbitron ) \
         && ( cd "$tmp/samples" && tar -c --exclude='*_test.go' . ) | tar -x -C "$dir.partial/samples" \
         && jq -n --arg sha "$sha" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg src "local:$REPO" \
              '{sha: $sha, built_at: $at, source: $src}' > "$dir.partial/BUILD.json"; }; then
    rm -rf "$tmp" "$dir.partial"
    die "staging $sha failed"
  fi
  rm -rf "$tmp" "$dir"
  mv "$dir.partial" "$dir"
  echo "arbdev: staged $sha"
}

# switch_current <sha>: atomically repoint builds/current (relative link, so it
# resolves the same inside the container's read-only mount).
switch_current() {
  local b="$ROOT/builds"
  [ -x "$b/$1/arbitron" ] || die "build $1 is not staged"
  ln -sfn "$1" "$b/.current.tmp"
  mv -T "$b/.current.tmp" "$b/current"
}

wait_healthy() {
  local deadline=$(( $(date +%s) + HEALTH_TIMEOUT ))
  until curl -fsS -m 5 "$HEALTH_URL" >/dev/null 2>&1; do
    [ "$(date +%s)" -lt "$deadline" ] || return 1
    sleep 2
  done
}

cmd_deploy() {
  [ $# -eq 1 ] || die "usage: arbdev.sh deploy <sha|ref>"
  local sha prev
  [ -f "$ROOT/home/.arbitron/config.yaml" ] || die "not initialised: run arbdev.sh init"
  sha="$(resolve_sha "$1")"
  cmd_stage "$sha"
  prev="$(readlink "$ROOT/builds/current" 2>/dev/null || true)"
  switch_current "$sha"
  if [ -n "$(compose ps -q arbitron 2>/dev/null)" ]; then
    compose restart arbitron
  else
    compose up -d arbitron
  fi
  if wait_healthy; then
    printf '%s %s deployed (previous %s)\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$sha" "${prev:-none}" >> "$ROOT/builds/deployed.log"
    echo "arbdev: $sha is up on :$PORT"
  else
    printf '%s %s UNHEALTHY (previous %s)\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$sha" "${prev:-none}" >> "$ROOT/builds/deployed.log"
    die "$sha did not become healthy within ${HEALTH_TIMEOUT}s (see: arbdev.sh logs)"
  fi
}

cmd_status() {
  echo "root:    $ROOT"
  echo "current: $(readlink "$ROOT/builds/current" 2>/dev/null || echo none)"
  compose ps arbitron 2>/dev/null || true
  if curl -fsS -m 5 "$HEALTH_URL" >/dev/null 2>&1; then echo "health:  ok"; else echo "health:  DOWN"; fi
}

main() {
  local cmd="${1:-}"; shift || true
  case "$cmd" in
    init) cmd_init "$@" ;;
    build-tools) cmd_build_tools "$@" ;;
    stage) cmd_stage "$@" ;;
    deploy) cmd_deploy "$@" ;;
    status) cmd_status ;;
    logs) compose logs -f arbitron ;;
    *) sed -n '2,24p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; [ -z "$cmd" ] || exit 64 ;;
  esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
