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
#   arbdev.sh pull                  continuous deploy: if main moved, fetch its
#                                   CI build artifact (verified: this repo's
#                                   build.yml push run on main, head = main,
#                                   checksums), deploy it, run its canary set
#   arbdev.sh canary                rerun the current build's canary set
#   arbdev.sh install-timer         install the tooling under <root>/tooling and
#                                   enable the pull (5 min) and canary (6 h)
#                                   systemd timers
#
# pull and canary do nothing while <root>/maintenance exists (a promotion dry
# run is using dev), and take <root>/.arbdev.lock so they never overlap.
#
# Layout under ARB_DEV_ROOT (default ~/.arbitron-dev):
#   home/                 bind-mounted at /home/arbitron (persistent)
#   builds/<sha>/         arbitron, samples/, BUILD.json
#   builds/current        symlink to <sha>, switched atomically
#   builds/deployed.log   one line per deploy
#   builds/<sha>/canary/  one JSON result per canary run; canary.json = latest
#   tooling/              the copy of this script the timers run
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
GH_REPO="${ARB_DEV_GH_REPO:-dbinky/arbitron}"
BASE_URL="${ARB_DEV_BASE_URL:-http://127.0.0.1:$PORT}"
SYSTEMD_DIR="${ARB_DEV_SYSTEMD_DIR:-/etc/systemd/system}"
SYSTEMCTL="${ARB_DEV_SYSTEMCTL:-sudo systemctl}"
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

# resolve_sha <ref>: a full SHA that is already staged needs no checkout (CI
# builds arrive without one); anything else resolves in the repo.
resolve_sha() {
  if [[ "$1" =~ ^[0-9a-f]{40}$ ]] && [ -x "$ROOT/builds/$1/arbitron" ]; then echo "$1"; return; fi
  git -C "$REPO" rev-parse --verify "$1^{commit}" 2>/dev/null || die "unknown ref: $1"
}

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

# with_lock <fn> [args]: one pull or canary at a time.
with_lock() {
  mkdir -p "$ROOT"
  exec 9> "$ROOT/.arbdev.lock"
  flock -w 1800 9 || die "another pull or canary is still running"
  "$@"
}

maintenance() {
  if [ -e "$ROOT/maintenance" ]; then echo "arbdev: $ROOT/maintenance exists; skipping"; return 0; fi
  return 1
}

# run_canary <sha>: run the build's own canary set against dev; keep every
# result and point canary.json at the latest. Returns the set's exit status.
run_canary() {
  local sha="$1" d set out rc=0 latest
  d="$ROOT/builds/$sha"
  set="$d/canary-set"
  [ -x "$set/run.sh" ] || { echo "arbdev: build $sha has no canary set"; return 1; }
  mkdir -p "$d/canary"
  out="$d/canary/$(date -u +%Y%m%dT%H%M%SZ).json"
  "$set/run.sh" --base-url "$BASE_URL" --out "$out" || rc=$?
  [ -s "$out" ] || jq -n --argjson rc "$rc" '{pass: false, error: "canary runner wrote no result", exit: $rc}' > "$out"
  latest="canary/$(basename "$out")"
  ln -sfn "$latest" "$d/.canary.json.tmp" && mv -T "$d/.canary.json.tmp" "$d/canary.json"
  printf '%s %s canary %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$sha" "$([ "$rc" = 0 ] && echo pass || echo FAIL)" >> "$ROOT/builds/deployed.log"
  return "$rc"
}

do_pull() {
  maintenance && return 0
  local main cur runs run_id d
  main="$(gh api "repos/$GH_REPO/commits/main" | jq -r .sha)"
  [[ "$main" =~ ^[0-9a-f]{40}$ ]] || die "could not read main's head"
  cur="$(readlink "$ROOT/builds/current" 2>/dev/null || true)"
  if [ "$cur" = "$main" ]; then echo "arbdev: up to date at $main"; return 0; fi
  runs="$(gh api "repos/$GH_REPO/actions/workflows/build.yml/runs?branch=main&event=push&status=success&head_sha=$main")"
  # Trust only this repo's build.yml, run on a push to main, for main's head.
  run_id="$(jq -r --arg sha "$main" --arg repo "$GH_REPO" '
    [.workflow_runs[]? | select(.head_sha == $sha and .head_branch == "main" and .event == "push"
      and .conclusion == "success" and .path == ".github/workflows/build.yml"
      and .repository.full_name == $repo and .head_repository.full_name == $repo)][0].id // empty' <<<"$runs")"
  if [ -z "$run_id" ]; then echo "arbdev: main $main is not built yet"; return 0; fi
  PULL_TMP="$(mktemp -d)"
  trap 'rm -rf "$PULL_TMP"' EXIT
  local tmp="$PULL_TMP"
  gh run download "$run_id" -R "$GH_REPO" -n "arbitron-linux-amd64-$main" -D "$tmp/a" >/dev/null
  ( cd "$tmp/a" && sha256sum --quiet -c SHA256SUMS ) || die "artifact checksum mismatch; not deploying"
  for f in arbitron samples.tar.gz canary.tar.gz BUILD.json; do
    grep -q "  $f\$" "$tmp/a/SHA256SUMS" || die "artifact checksum list misses $f; not deploying"
  done
  [ "$(jq -r .sha "$tmp/a/BUILD.json")" = "$main" ] || die "artifact was built from another commit; not deploying"
  d="$ROOT/builds/$main"
  rm -rf "$d.partial"; mkdir -p "$d.partial/samples" "$d.partial/canary-set"
  install -m 0755 "$tmp/a/arbitron" "$d.partial/arbitron"
  tar -xzf "$tmp/a/samples.tar.gz" -C "$d.partial/samples"
  tar -xzf "$tmp/a/canary.tar.gz" -C "$d.partial/canary-set"
  jq --arg src "ci:$GH_REPO:run/$run_id" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    '. + {source: $src, fetched_at: $at}' "$tmp/a/BUILD.json" > "$d.partial/BUILD.json"
  rm -rf "$d"; mv "$d.partial" "$d"
  echo "arbdev: staged $main from run $run_id"
  cmd_deploy "$main"
  run_canary "$main" || die "canary failed for $main (see $d/canary.json)"
}

do_canary() {
  maintenance && return 0
  local cur
  cur="$(readlink "$ROOT/builds/current" 2>/dev/null)" || die "no current build"
  run_canary "$cur" || die "canary failed for $cur"
}

cmd_pull() { with_lock do_pull; }
cmd_canary() { with_lock do_canary; }

cmd_install_timer() {
  local t="$ROOT/tooling" u="$SYSTEMD_DIR" me
  me="$(id -un)"
  mkdir -p "$t"
  install -m 0755 "$SCRIPT_DIR/arbdev.sh" "$t/arbdev.sh"
  install -m 0644 "$SCRIPT_DIR/compose.yaml" "$t/compose.yaml"
  [ -f "$SCRIPT_DIR/seccomp-dev.json" ] && install -m 0644 "$SCRIPT_DIR/seccomp-dev.json" "$t/seccomp-dev.json"
  write_unit() { # write_unit <name> <content>
    if [ -w "$u" ] || { [ ! -e "$u" ] && mkdir -p "$u" 2>/dev/null; }; then
      printf '%s\n' "$2" > "$u/$1"
    else
      printf '%s\n' "$2" | sudo tee "$u/$1" >/dev/null
    fi
  }
  local env="Environment=ARB_DEV_ROOT=$ROOT ARB_DEV_REPO=$t ARB_DEV_GH_REPO=$GH_REPO ARB_DEV_PORT=$PORT"
  write_unit arbitron-dev-pull.service "[Unit]
Description=Arbitron dev: deploy main's newest CI build and run its canaries
After=docker.service network-online.target

[Service]
Type=oneshot
User=$me
$env
ExecStart=$t/arbdev.sh pull"
  write_unit arbitron-dev-pull.timer "[Unit]
Description=Arbitron dev: poll main for a new build

[Timer]
OnBootSec=2min
OnUnitActiveSec=5min

[Install]
WantedBy=timers.target"
  write_unit arbitron-dev-canary.service "[Unit]
Description=Arbitron dev: rerun the canary set against the current build
After=docker.service network-online.target

[Service]
Type=oneshot
User=$me
$env
ExecStart=$t/arbdev.sh canary"
  write_unit arbitron-dev-canary.timer "[Unit]
Description=Arbitron dev: canary cycle every 6 hours

[Timer]
OnCalendar=*-*-* 00/6:30:00
Persistent=true

[Install]
WantedBy=timers.target"
  $SYSTEMCTL daemon-reload
  $SYSTEMCTL enable --now arbitron-dev-pull.timer arbitron-dev-canary.timer
  echo "arbdev: timers installed (tooling in $t)"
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
    pull) cmd_pull ;;
    canary) cmd_canary ;;
    install-timer) cmd_install_timer ;;
    logs) compose logs -f arbitron ;;
    *) sed -n '2,38p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; [ -z "$cmd" ] || exit 64 ;;
  esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
