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
#   arbdev.sh pull                  continuous deploy: unless main's CI build is
#                                   active and canaried, fetch it
#                                   (this repo's build.yml push run on main for
#                                   main's head; the attempt's one artifact,
#                                   bound by id and zip digest; an exact
#                                   checksum manifest; BUILD.json naming the
#                                   commit, run and attempt), recheck main,
#                                   deploy it, run its canary set
#   arbdev.sh canary                rerun the current build's canary set
#   arbdev.sh install-timer         verify, then install the tooling under
#                                   <root>/tooling and the pull (5 min) and
#                                   canary (6 h) systemd timers
#   arbdev.sh maintenance on|off    hold or release dev for a promotion dry run
#   arbdev.sh rehearse --approve <sha256>
#                                   run promote-prod.sh's dry run against dev
#                                   under dev's locks and its own marker
#   arbdev.sh rehearse --recover <id>   bring dev back after a failed one
#   arbdev.sh stage|deploy --force-maintenance ...
#                                   for the promotion script only: act while
#                                   dev is held
#
# While <root>/maintenance exists (a promotion dry run is using dev), pull and
# canary do nothing and stage and deploy refuse. Every command that changes
# dev, including maintenance on|off, takes <root>/.arbdev.lock, so none of
# them overlap and a hold never lands in the middle of a deploy.
#
# Layout under ARB_DEV_ROOT (default ~/.arbitron-dev):
#   home/                 bind-mounted at /home/arbitron (persistent)
#   builds/<sha>/         arbitron, arb, samples/, BUILD.json
#   builds/current        symlink to the <sha> the container runs
#   builds/active.json    the exact build (sha + BUILD.json hash, artifact id
#                         and digest) last brought up healthy; removed before
#                         every restart, so a failed deploy is retried and
#                         canaries run only against an activated build
#   builds/<sha>/canary-pending  deployed, canary set not yet run
#   builds/deployed.log   one line per deploy
#   builds/<sha>/canary/  one JSON result per canary run; canary.json = latest
#   tooling -> tooling.d/<stamp>/  the copy of this script the timers run
#   local-image/          optional, never in git: a Dockerfile starting
#                         `FROM arbitron-dev-tools:latest` that adds your own
#                         projects' toolchains; dev then runs that image
#
# Design: docs/designs/2026-11-30-arb-workflows-design.md §9a.
set -euo pipefail
shopt -s inherit_errexit

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# An installed tooling generation carries .inuse: every invocation from it
# holds a shared lock on it for its whole life (including time spent waiting
# for the arbdev lock), and install-timer prunes a generation only when it
# can take that lock exclusively.
# A copy running from inside a tooling generation (tooling.d/<stamp>) must
# open and share-lock its .inuse marker, then confirm the generation is still
# the one it opened (same marker inode, compose.yaml present). Any failure
# means a prune is removing it: stop; the next timer tick runs the current
# generation. Copies outside tooling.d (a checkout) take no marker.
gen_gone() { echo "arbdev: this tooling generation was replaced while starting; rerun" >&2; exit 75; }
case "$(cd "$SCRIPT_DIR" 2>/dev/null && pwd -P)" in
  "") gen_gone ;;
  */tooling.d/*)
    { exec 8<"$SCRIPT_DIR/.inuse"; } 2>/dev/null || gen_gone
    flock -s 8 || gen_gone
    [ -f "$SCRIPT_DIR/compose.yaml" ] || gen_gone
    [ "$(stat -L -c %i /proc/self/fd/8)" = "$(stat -c %i "$SCRIPT_DIR/.inuse" 2>/dev/null)" ] || gen_gone ;;
esac
REPO="${ARB_DEV_REPO:-$(cd "$SCRIPT_DIR/../.." && pwd)}"
ROOT="${ARB_DEV_ROOT:-$HOME/.arbitron-dev}"
DOCKER="${ARB_DEV_DOCKER:-docker}"
GO="${ARB_DEV_GO:-go}"
PORT="${ARB_DEV_PORT:-9090}"
# One decimal reading of the port for bash, curl and the socket lookup.
if ! [[ "$PORT" =~ ^[1-9][0-9]{0,4}$ ]] || [ "$PORT" -gt 65535 ]; then
  echo "arbdev: ARB_DEV_PORT must be a plain decimal port (1-65535), not '$PORT'" >&2; exit 64
fi
HEALTH_URL="${ARB_DEV_HEALTH_URL:-http://127.0.0.1:$PORT/api/v1/health}"
HEALTH_TIMEOUT="${ARB_DEV_HEALTH_TIMEOUT:-120}"
GH_REPO="${ARB_DEV_GH_REPO:-dbinky/arbitron}"
BASE_URL="${ARB_DEV_BASE_URL:-http://127.0.0.1:$PORT}"
SYSTEMD_DIR="${ARB_DEV_SYSTEMD_DIR:-/etc/systemd/system}"
SYSTEMCTL="${ARB_DEV_SYSTEMCTL:-sudo systemctl}"
SYSTEMD_ANALYZE="${ARB_DEV_SYSTEMD_ANALYZE-systemd-analyze}"
LOCK_WAIT="${ARB_DEV_LOCK_WAIT:-1800}"
PROC="${ARB_DEV_PROC:-/proc}"
SYSTEMCTL_SHOW="${ARB_DEV_SYSTEMCTL_SHOW:-systemctl}"
# The server hold flag (HOLD-S1), as the container sees it. promote-prod.sh's
# dev rehearsal creates and removes it; nothing else does.
HOLD_FLAG=/home/arbitron/.arbitron/server-hold
# The container (arbitron-dev) is shared by every root on this docker
# daemon, so commands that touch it also hold one lock per user, not per root.
# The path comes from the account's home in the password database, not from
# HOME or XDG_RUNTIME_DIR, so timer units and login shells agree on it.
# (ARB_DEV_CONTAINER_LOCK overrides it for tests only.)
CONTAINER_LOCK="${ARB_DEV_CONTAINER_LOCK:-}"
if [ -z "$CONTAINER_LOCK" ]; then
  _pwhome="$(getent passwd "$(id -u)" | cut -d: -f6)"
  case "$_pwhome" in /?*) CONTAINER_LOCK="$_pwhome/.arbitron-dev.container.lock" ;;
    *) echo "arbdev: no home directory for uid $(id -u) in the password database" >&2; exit 1 ;; esac
fi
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
  holdflagpath: "/home/arbitron/.arbitron/server-hold"
YAML
    echo "arbdev: wrote $h/config.yaml"
  fi
  ensure_hold_flag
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

do_stage() {
  [ $# -eq 1 ] || die "usage: arbdev.sh stage <ref>"
  local sha dir tmp pkg date ldflags
  sha="$(resolve_sha "$1")"
  dir="$ROOT/builds/$sha"
  if [ -x "$dir/arbitron" ] && [ -x "$dir/arb" ] && [ -f "$dir/BUILD.json" ]; then
    echo "arbdev: $sha already staged"; return 0
  fi
  tmp="$(mktemp -d)"
  rm -rf "$dir.partial"
  mkdir -p "$dir.partial/samples"
  # Both binaries get the same stamp, as CI's build.yml gives them, so
  # `arb version` and `arbitron version` agree on a locally staged build.
  pkg=github.com/arbitron/arbitron/adapter/buildinfo
  date="$(git -C "$REPO" show -s --format=%cI "$sha" 2>/dev/null || echo unknown)"
  ldflags="-s -w -buildid= -X $pkg.Version=local-${sha:0:12} -X $pkg.Commit=$sha -X $pkg.Date=$date"
  if ! { git -C "$REPO" archive "$sha" | tar -x -C "$tmp" \
         && ( cd "$tmp" && CGO_ENABLED=0 "$GO" build -trimpath -ldflags "$ldflags" -o "$dir.partial/arbitron" ./cmd/arbitron ) \
         && ( cd "$tmp" && CGO_ENABLED=0 "$GO" build -trimpath -ldflags "$ldflags" -o "$dir.partial/arb" ./cmd/arb ) \
         && ( cd "$tmp/samples" && tar -c --exclude='*_test.go' . ) | tar -x -C "$dir.partial/samples" \
         && jq -n --arg sha "$sha" --arg at "$(now)" --arg src "local:$REPO" \
              '{sha: $sha, built_at: $at, source: $src}' > "$dir.partial/BUILD.json"; }; then
    rm -rf "$tmp" "$dir.partial"
    die "staging $sha failed"
  fi
  rm -rf "$tmp" "$dir"
  mv "$dir.partial" "$dir"
  echo "arbdev: staged $sha"
}

now() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# relink <name> <sha>: atomically repoint builds/<name> (relative link, so it
# resolves the same inside the container's read-only mount).
relink() {
  local b="$ROOT/builds"
  ln -sfn "$2" "$b/.$1.tmp"
  mv -T "$b/.$1.tmp" "$b/$1"
}

wait_healthy() {
  local deadline=$(( $(date +%s) + HEALTH_TIMEOUT ))
  until curl -fsS -m 5 "$HEALTH_URL" >/dev/null 2>&1; do
    [ "$(date +%s)" -lt "$deadline" ] || return 1
    sleep 1
  done
}

# build_id <sha>: the identity of the exact bytes staged as builds/<sha>; the
# hash of its BUILD.json, which for a CI build carries the artifact id and
# digest, and for a local build its build time.
build_id() { sha256sum "$ROOT/builds/$1/BUILD.json" | cut -d' ' -f1; }

# is_active <sha>: the container was last brought up healthy on exactly the
# bytes now staged as builds/<sha>, and builds/current still names them.
is_active() {
  local a="$ROOT/builds/active.json"
  [ -f "$a" ] && [ -f "$ROOT/builds/$1/BUILD.json" ] &&
    [ "$(readlink "$ROOT/builds/current" 2>/dev/null)" = "$1" ] &&
    jq -e --arg sha "$1" --arg b "$(build_id "$1")" '.sha == $sha and .build == $b
      and (.activation | type == "string" and test("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$"))' "$a" >/dev/null 2>&1
}

# deactivate_if <sha>: drop the activation record when it names <sha>.
deactivate_if() {
  local a="$ROOT/builds/active.json"
  if [ -f "$a" ] && [ "$(jq -r .sha "$a" 2>/dev/null)" = "$1" ]; then rm -f "$a"; fi
}

# bound_here: the running container's builds mount is this root's builds/.
# A container started from another ARB_DEV_ROOT keeps its own mounts across
# a restart, so it would keep serving that root's build.
bound_here() {
  local src want
  src="$("$DOCKER" inspect -f '{{range .Mounts}}{{if eq .Destination "/opt/arbitron/builds"}}{{.Source}}{{end}}{{end}}' arbitron-dev 2>/dev/null)" || return 1
  want="$ROOT/builds"
  [ -n "$src" ] && { [ "$src" = "$want" ] || [ "$src" = "$(cd "$want" && pwd -P)" ]; }
}

# ensure_hold_flag: dev's config names the server hold flag the promotion
# rehearsal uses ($HOLD_FLAG): exactly one holdflagpath line, that line, in
# the one block `queue:` section, whose entries are all indented two spaces. init writes it into a new config; an
# existing config is never edited here (a wrong edit would stop dev from
# starting), so a config without it, or naming another flag, is refused with
# the line to add. An env file may not override it.
ensure_hold_flag() {
  local c="$ROOT/home/.arbitron/config.yaml" e="$ROOT/home/.arbitron/arbitron.env" line hdr fix
  line="  holdflagpath: \"$HOLD_FLAG\""
  hdr='^queue:[[:space:]]*(#.*)?$'
  fix="edit $c by hand: one block queue: section, every entry in it indented exactly two spaces, and exactly one holdflagpath line there: $line"
  if [ -f "$e" ] && grep -q '^[[:space:]]*\(export[[:space:]]\+\)\?ARBITRON_QUEUE_HOLDFLAGPATH=' "$e"; then
    die "$e sets ARBITRON_QUEUE_HOLDFLAGPATH; dev's hold flag is set in config.yaml only (queue.holdflagpath: $HOLD_FLAG)"
  fi
  [ "$(grep -c 'holdflagpath' "$c" || true)" -eq 1 ] &&
    [ "$(grep -cE '^["'"'"']?queue["'"'"']?[[:space:]]*:' "$c" || true)" -eq 1 ] &&
    [ "$(awk -v h="$hdr" '$0 ~ h {q=1;next} /^[^ #]/{q=0} q' "$c" | grep -cxF "$line")" -eq 1 ] &&
    ! awk -v h="$hdr" '$0 ~ h {q=1;next} /^[^ #]/{q=0} q && !/^[[:space:]]*(#.*)?$/ && !/^  [^ ]/ {bad=1} END{exit !bad}' "$c" ||
    die "$c: queue.holdflagpath must be exactly $HOLD_FLAG, once, under one block queue: section; $fix"
}

# do_deploy <sha|ref>: builds/current names what the container runs. The
# activation record (builds/active.json) is removed before the restart and
# written, naming the exact build, only once it answers its health check; so a
# failed or interrupted restart leaves no record and the next pull retries.
# A healthy deploy leaves canary-pending until its canary set has a result.
do_deploy() {
  [ $# -eq 1 ] || die "usage: arbdev.sh deploy [--force-maintenance] <sha|ref>"
  local sha prev d
  [ -f "$ROOT/home/.arbitron/config.yaml" ] || die "not initialised: run arbdev.sh init"
  ensure_hold_flag
  sha="$(resolve_sha "$1")"
  do_stage "$sha"
  d="$ROOT/builds/$sha"
  [ -x "$d/arbitron" ] && [ -x "$d/arb" ] || die "build $sha is not staged with both arbitron and arb"
  prev="$(jq -r '.sha // "none"' "$ROOT/builds/active.json" 2>/dev/null || echo none)"
  rm -f "$ROOT/builds/active.json"
  # A failed lookup must not fall through to `up -d`: Compose can leave the
  # old container running unchanged, and its health would credit this build.
  local ids
  ids="$(compose ps -q arbitron)" || die "compose lookup failed; nothing restarted or activated"
  relink current "$sha"
  if [ -z "$ids" ]; then
    compose up -d arbitron
  elif bound_here; then
    compose restart arbitron
  else
    compose up -d --force-recreate arbitron
  fi
  bound_here || die "the running container serves builds from another root, not this root ($ROOT); nothing activated"
  if ! wait_healthy; then
    printf '%s %s UNHEALTHY (previous %s)\n' "$(now)" "$sha" "$prev" >> "$ROOT/builds/deployed.log"
    die "$sha did not become healthy within ${HEALTH_TIMEOUT}s (see: arbdev.sh logs)"
  fi
  touch "$d/canary-pending"
  # Each activation has its own id, so a redeploy of the same bytes makes the
  # canary reports of earlier activations stale.
  jq -n --arg sha "$sha" --arg b "$(build_id "$sha")" --arg at "$(now)" --slurpfile build "$d/BUILD.json" \
    --arg act "$(cat /proc/sys/kernel/random/uuid)" \
    '{sha: $sha, build: $b, activation: $act, artifact: ($build[0].artifact // null), source: $build[0].source, activated_at: $at}' \
    > "$ROOT/builds/.active.json.tmp"
  mv -f "$ROOT/builds/.active.json.tmp" "$ROOT/builds/active.json"
  printf '%s %s deployed (previous %s) build %s\n' "$(now)" "$sha" "$prev" "$(build_id "$sha")" >> "$ROOT/builds/deployed.log"
  echo "arbdev: $sha is up on :$PORT"
}

# rehearse --approve <sha256>: promote-prod.sh's dry run against dev. It runs
# under dev's root lock and the container lock (their descriptors, 9 and 7,
# pass to the dry run, which checks they are held), behind two markers made
# without replacing anything: $ROOT/maintenance, and $CONTAINER_HOLD beside
# the container lock (the container is shared by every root, so another
# root's timer must also keep off it). Both name the rehearsal, this root,
# the build, its binary's digest, the activation and this process. They are
# cleared after a pass, or after a failure once dev is clean (serving_clean);
# otherwise they stay, so pull, canary, stage and deploy keep off dev until
# `rehearse --recover <id>`.
CONTAINER_HOLD="${CONTAINER_LOCK%.lock}.hold"
# Docker's own healthcheck (compose.yaml) probes this port whatever PORT is.
HEALTHCHECK_PORT=9090

cmd_rehearse() {
  case "${1:-}" in
    --approve) [ $# -eq 2 ] && [[ "$2" =~ ^[0-9a-f]{64}$ ]] || die "usage: arbdev.sh rehearse --approve <sha256>"
      with_lock do_rehearse "$2" ;;
    --recover) [ $# -eq 2 ] && [[ "$2" =~ ^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$ ]] ||
        die "usage: arbdev.sh rehearse --recover <rehearsal id>"
      with_lock do_recover "$2" ;;
    *) die "usage: arbdev.sh rehearse --approve <sha256> | --recover <id>" ;;
  esac
}

# held_reason: why dev is held, if it is: this root's marker, or a
# rehearsal's hold on the shared container (from any root).
held_reason() {
  if [ -e "$ROOT/maintenance" ] || [ -L "$ROOT/maintenance" ]; then echo "$ROOT/maintenance exists"; return 0; fi
  if [ -e "$CONTAINER_HOLD" ] || [ -L "$CONTAINER_HOLD" ]; then
    echo "the dev container is held by rehearsal $(jq -r '.rehearsal? // "?"' "$CONTAINER_HOLD" 2>/dev/null) of root $(jq -r '.root? // "?"' "$CONTAINER_HOLD" 2>/dev/null) ($CONTAINER_HOLD)"
    return 0
  fi
  return 1
}

# sig <path>: the identity of a file: device, inode and the hash of its bytes.
sig() {
  local i h
  i="$(stat -c '%d:%i' -- "$1" 2>/dev/null)" && h="$(sha256sum < "$1" 2>/dev/null)" || return 1
  printf '%s:%s' "$i" "${h%% *}"
}

# remove_if_sig <path> <sig>: remove <path> only while it is still <sig>.
remove_if_sig() { local now; [ -f "$1" ] && [ ! -L "$1" ] && now="$(sig "$1")" && [ "$now" = "$2" ] && rm -f -- "$1"; }

# flag_state <path>: present, absent, or error (the lookup itself failed,
# which the server treats as held).
flag_state() {
  local out
  if out="$(stat -c %F -- "$1" 2>&1)"; then echo present
  elif [[ "$out" == *"No such file or directory"* ]]; then echo absent
  else echo error; fi
}

# flag_dir_same <pid>: the server's flag directory, in its own mount view,
# is the very directory this root's flag path names (a replaced home keeps
# the old one mounted under the same name).
flag_dir_same() {
  local here there
  # No links on the way (an absolute link would be followed from the host's
  # root, not the server's): the home and its .arbitron are plain directories
  # in both views.
  [ ! -L "$ROOT/home" ] && [ ! -L "$ROOT/home/.arbitron" ] && [ ! -L "$PROC/$1/root${HOLD_FLAG%/*}" ] || return 1
  here="$(stat -L -c '%d:%i' -- "$ROOT/home/.arbitron" 2>/dev/null)" &&
    there="$(stat -L -c '%d:%i' -- "$PROC/$1/root${HOLD_FLAG%/*}" 2>/dev/null)" &&
    [ -n "$here" ] && [ "$here" = "$there" ]
}

# timer_root_ok: the installed pull and canary units (one set per host) run
# for this root, or none are installed. A timer from another root, whatever
# tooling generation it runs, honours only its own root's marker.
timer_root_ok() {
  local n want t d
  want="Environment=$(sd_quote "ARB_DEV_ROOT=$ROOT")"
  for n in arbitron-dev-pull.service arbitron-dev-canary.service; do
    [ -e "$SYSTEMD_DIR/$n" ] || continue
    grep -qxF "$want" "$SYSTEMD_DIR/$n" || { echo "$SYSTEMD_DIR/$n runs for another root; rehearse from that root"; return 1; }
    # What systemd runs is the unit plus its drop-ins; a drop-in can change
    # the command or the root, so none is accepted.
    d="$("$SYSTEMCTL_SHOW" show -p DropInPaths --value "$n" 2>/dev/null)" ||
      { echo "cannot read $n's drop-ins from systemd"; return 1; }
    [ -z "$d" ] && [ -z "$(ls -A "$SYSTEMD_DIR/$n.d" 2>/dev/null)" ] ||
      { echo "$n has a drop-in that may change what it runs; remove it or rehearse by hand"; return 1; }
    # The tooling it runs must honour the container hold, or an older
    # generation could act on dev once this root's own marker is gone.
    # ExecStart="<path>" <cmd>, quoted by sd_quote: undo its escapes.
    t="$(sed -n 's/^ExecStart="\(\([^"\\]\|\\.\)*\)" .*/\1/p' "$SYSTEMD_DIR/$n")"
    t="${t//%%/%}"; t="${t//\\\"/\"}"; t="${t//\\\\/\\}"
    [ -f "$t" ] && grep -q '^held_reason()' "$t" ||
      { echo "$SYSTEMD_DIR/$n runs tooling that does not honour a rehearsal's container hold; rerun arbdev.sh install-timer"; return 1; }
  done
}

# snapshot <path> <copy>: copy <path>'s bytes once into <copy> and print its
# signature (device and inode of <path>, unchanged across the copy, and the
# hash of the copy). Everything else is read from <copy>.
snapshot() {
  local a b h
  [ -f "$1" ] && [ ! -L "$1" ] || return 1
  a="$(stat -c '%d:%i' -- "$1")" && cp -- "$1" "$2" && b="$(stat -c '%d:%i' -- "$1")" && [ "$a" = "$b" ] &&
    h="$(sha256sum < "$2")" || return 1
  printf '%s:%s' "$a" "${h%% *}"
}

# marker_of <path> <id>: <path> is a regular file naming rehearsal <id>.
marker_of() { [ -f "$1" ] && [ ! -L "$1" ] && [ "$(jq -r '.rehearsal? // empty' "$1" 2>/dev/null)" = "$2" ]; }

# port_free: nothing listens on dev's port, nor on Docker's healthcheck port,
# in this host's network namespace. Both tables must be read; a read error is
# never "free".
port_free() {
  local f p rc
  for f in "$PROC/net/tcp" "$PROC/net/tcp6"; do
    [ -f "$f" ] && [ -r "$f" ] || { echo "the host's socket table $f is unreadable"; return 1; }
  done
  for p in "$PORT" "$HEALTHCHECK_PORT"; do
    rc=0
    awk -v p="$(printf '%04X' "$p")" 'FNR > 1 && $4 == "0A" { n = split($2, a, ":"); if ((a[n] "") == (p "")) f = 1 }
      END { exit f ? 10 : 0 }' "$PROC/net/tcp" "$PROC/net/tcp6" || rc=$?
    case "$rc" in
      0) ;;
      10) if [ "$p" = "$PORT" ]; then echo "something listens on dev's port $p"
          else echo "something listens on port $p, where Docker's healthcheck probes"; fi; return 1 ;;
      *) echo "cannot read the host's socket tables"; return 1 ;;
    esac
  done
}

# staged_is <sha> <digest>: builds/<sha>/arbitron is a regular file, reached
# without links, whose bytes hash to <digest>.
staged_is() {
  local d="$ROOT/builds/$1"
  [ -d "$d" ] && [ ! -L "$d" ] && [ -f "$d/arbitron" ] && [ ! -L "$d/arbitron" ] &&
    [ "$(sha256sum < "$d/arbitron" 2>/dev/null | cut -d' ' -f1)" = "$2" ]
}

# bound_home: the running container's home mount is this root's home/.
bound_home() {
  local src
  src="$("$DOCKER" inspect -f '{{range .Mounts}}{{if eq .Destination "/home/arbitron"}}{{.Source}}{{end}}{{end}}' arbitron-dev 2>/dev/null)" || return 1
  [ -n "$src" ] && { [ "$src" = "$ROOT/home" ] || [ "$src" = "$(cd "$ROOT/home" && pwd -P)" ]; }
}

# verified_url <sha> <digest>: verify_endpoint, plus the server's own binary
# hashing to <digest>. Prints dev's URL; dies otherwise. No network traffic.
verified_url() {
  local url pid
  bound_here && bound_home || die "the dev container does not run from this root's builds and home"
  pid="$(server_pid)" || exit 1
  url="$(verify_endpoint "$1" "$pid")" || exit 1
  [ "$(sha256sum < "$PROC/$pid/exe" 2>/dev/null | cut -d' ' -f1)" = "$2" ] ||
    die "the dev server's binary does not hash to the rehearsal's digest"
  flag_dir_same "$pid" || die "the dev server sees another directory than $ROOT/home/.arbitron for its flag"
  [ "$(server_pid)" = "$pid" ] || die "the dev server changed while it was checked"
  printf '%s %s\n' "$url" "$pid"
}

# wait_verified_healthy <sha> <digest>: until HEALTH_TIMEOUT, wait for the
# container's own server to hold dev's port (no traffic), and send each
# health request only to that verified URL, re-verified before each attempt.
wait_verified_healthy() {
  local deadline=$(( $(date +%s) + HEALTH_TIMEOUT )) url
  local v pid
  while :; do
    # One server process per attempt: checked before, asked, rechecked after;
    # no curl config and no proxy, so the request goes to that socket only.
    if v="$( (verified_url "$1" "$2") 2>/dev/null)"; then
      url="${v% *}"; pid="${v#* }"
      if curl -q --noproxy '*' -fsS -m 5 "$url/api/v1/health" >/dev/null 2>&1 &&
         [ "$( (verified_url "$1" "$2") 2>/dev/null)" = "$v" ]; then
        return 0
      fi
    fi
    [ "$(date +%s)" -lt "$deadline" ] || break
    sleep 1
  done
  verified_url "$1" "$2" > /dev/null
  die "build $1 did not become healthy within ${HEALTH_TIMEOUT}s"
}

# start_unverified <sha>: point builds/current at <sha> and start the
# container, sending nothing to dev's port (no health check).
start_unverified() {
  relink current "$1"
  compose up -d arbitron || die "the container did not start"
  bound_here || die "the running container serves builds from another root, not this root ($ROOT)"
}

# serving_clean <sha> <digest>: builds/<sha> is current and active; the
# container runs from this root's builds and home; its own arbitron serve is
# <digest> and alone holds dev's port; and no server flag is up.
serving_clean() {
  is_active "$1" || return 1
  [ -n "$(compose ps -q arbitron 2>/dev/null)" ] || return 1
  bound_here && bound_home || return 1
  ( verified_url "$1" "$2" ) >/dev/null 2>&1 || return 1
  [ "$(flag_state "$ROOT/home/.arbitron/server-hold")" = absent ]
}

# remove_own_flag <path> <id> <digest>: remove the server flag only when the
# file read through one open descriptor names <id> and hashes to <digest>,
# and the path is still that file, unchanged (device, inode, size and
# change time), with the descriptor held open through the unlink.
remove_own_flag() {
  local f="$1" fd meta snap ok=1
  # A regular file before opening it (a FIFO would block the open).
  [[ "$3" =~ ^[0-9a-f]{64}$ ]] && [ -f "$f" ] && [ ! -L "$f" ] || return 1
  exec {fd}< "$f" || return 1
  meta="$(stat -L -c '%d:%i:%s:%Z.%z' "/proc/self/fd/$fd")"
  snap="$(mktemp)"; cat "/proc/self/fd/$fd" > "$snap"
  [ "$(jq -r '.promotion_id? // empty' "$snap" 2>/dev/null)" = "$2" ] &&
    [ "$(sha256sum < "$snap" | cut -d' ' -f1)" = "$3" ] &&
    [ "$(stat -L -c '%d:%i:%s:%Z.%z' "/proc/self/fd/$fd")" = "$meta" ] &&
    [ "$(stat -c '%d:%i:%s:%Z.%z' -- "$f" 2>/dev/null)" = "$meta" ] && rm -f -- "$f" && ok=0
  rm -f "$snap"
  exec {fd}<&-
  return "$ok"
}

# clear_markers <id> <sig> <csig>: remove both markers, each only while it is
# still exactly what this rehearsal made (or found on entry).
clear_markers() {
  remove_if_sig "$ROOT/maintenance" "$2" || die "rehearsal $1: $ROOT/maintenance changed; left as it is"
  remove_if_sig "$CONTAINER_HOLD" "$3" || die "rehearsal $1: $CONTAINER_HOLD changed; left as it is"
}

# rehearse --recover <id>: bring dev back after rehearsal <id> failed. Both
# markers must name <id> and this root. The staged binary must be a regular
# file hashing to the marker's digest before anything else. A stopped
# container is started only on that build, and only while nothing listens on
# dev's port or Docker's healthcheck port. Every request goes to the URL
# verified_url proves, re-verified before each attempt. The server flag is
# removed only when it is the one rehearsal <id> journaled, unchanged. The
# markers are cleared only once dev is clean.
do_recover() {
  local id="$1" m="$ROOT/maintenance" sha digest ids f fdg msig="" csig why st cs ms
  # The container hold is the record; this root's marker, if still there
  # (an interrupted wrapper or recovery may have removed it), must have the
  # same bytes. Each is read once, into a snapshot.
  cs="$(mktemp)"; ms="$(mktemp)"
  # die exits the script, so the snapshots go on exit, refused or not.
  # shellcheck disable=SC2064
  trap "rm -f -- $(printf '%q %q' "$cs" "$ms")" EXIT
  csig="$(snapshot "$CONTAINER_HOLD" "$cs")" && marker_of "$cs" "$id" && [ "$(jq -r .root "$cs")" = "$ROOT" ] ||
    die "$CONTAINER_HOLD does not name rehearsal $id of this root; nothing done"
  if [ -e "$m" ] || [ -L "$m" ]; then
    msig="$(snapshot "$m" "$ms")" && marker_of "$ms" "$id" || die "$m does not name rehearsal $id; nothing done"
    [ "${msig##*:}" = "${csig##*:}" ] || die "$m and $CONTAINER_HOLD disagree; nothing done"
  fi
  sha="$(jq -r .sha "$cs")"; digest="$(jq -r .digest "$cs")"
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] && [[ "$digest" =~ ^[0-9a-f]{64}$ ]] || die "the hold does not record a build and digest; nothing done"
  staged_is "$sha" "$digest" ||
    die "builds/$sha/arbitron is not a regular file hashing to the marker's digest; nothing started, the hold kept"
  ids="$(compose ps -q arbitron)" || die "compose lookup failed; nothing started"
  if [ -z "$ids" ]; then
    ensure_hold_flag
    why="$(port_free)" || die "$why; nothing started, the hold kept"
    start_unverified "$sha"
  fi
  wait_verified_healthy "$sha" "$digest"
  f="$ROOT/home/.arbitron/server-hold"
  st="$(flag_state "$f")"
  [ "$st" != error ] || die "cannot look up the server flag $f (the server treats that as held); the hold kept"
  if [ "$st" = present ]; then
    fdg="$(jq -r '.flag.digest // empty' "$ROOT/rehearsals/$id/state.json" 2>/dev/null || true)"
    remove_own_flag "$f" "$id" "$fdg" ||
      die "the server flag $f is not this rehearsal's as journaled (or changed); left in place, the hold kept"
  fi
  is_active "$sha" || die "build $sha is not the active build (no activation record); redeploy it with arbdev.sh deploy --force-maintenance $sha, then recover again; the hold kept"
  serving_clean "$sha" "$digest" || die "dev is not serving $sha cleanly (this root's mounts, its own listener, no flag); the hold kept"
  if [ -n "$msig" ]; then
    remove_if_sig "$m" "$msig" || die "rehearsal $id: $m changed; left as it is"
  fi
  remove_if_sig "$CONTAINER_HOLD" "$csig" || die "rehearsal $id: $CONTAINER_HOLD changed; left as it is"
  echo "arbdev: rehearsal $id recovered; dev serves $sha"
}

do_rehearse() {
  local approve="$1" m="$ROOT/maintenance" sha digest act id tmp body why msig csig rc=0
  local promote="${ARB_DEV_PROMOTE:-$REPO/scripts/ops/promote-prod.sh}"
  if why="$(held_reason)"; then die "$why: dev is already held; nothing done"; fi
  why="$(timer_root_ok)" || die "$why; nothing done"
  sha="$(readlink "$ROOT/builds/current" 2>/dev/null)" || die "no current build"
  is_active "$sha" || die "builds/current ($sha) is not the active build; deploy it first"
  digest="$(sha256sum < "$ROOT/builds/$sha/arbitron" | cut -d' ' -f1)" || die "cannot read build $sha"
  staged_is "$sha" "$digest" || die "builds/$sha/arbitron is not a regular file reached without links"
  act="$(jq -r .activation "$ROOT/builds/active.json")"
  id="$(cat /proc/sys/kernel/random/uuid)"
  body="$(jq -n --arg id "$id" --arg at "$(now)" --arg root "$ROOT" --arg sha "$sha" --arg dg "$digest" --arg a "$act" --argjson pid $$ \
    -c '{rehearsal: $id, root: $root, started_at: $at, sha: $sha, digest: $dg, activation: $a, wrapper_pid: $pid}')"
  # The container hold first: a root that cannot take it never marks itself.
  tmp="$(mktemp "${CONTAINER_HOLD}.XXXXXX")" || die "cannot write beside $CONTAINER_HOLD"
  printf '%s\n' "$body" > "$tmp"
  # The signature is taken from the private file before it is published: a
  # replacement after the link is never adopted.
  csig="$(sig "$tmp")" || { rm -f "$tmp"; die "cannot read $tmp"; }
  if ! ln -T "$tmp" "$CONTAINER_HOLD" 2>/dev/null; then rm -f "$tmp"; die "$CONTAINER_HOLD appeared: dev is already held; nothing done"; fi
  rm -f "$tmp"
  tmp="$(mktemp "$ROOT/.maintenance.XXXXXX")" || { remove_if_sig "$CONTAINER_HOLD" "$csig"; die "cannot write in $ROOT"; }
  printf '%s\n' "$body" > "$tmp"
  msig="$(sig "$tmp")" || { rm -f "$tmp"; remove_if_sig "$CONTAINER_HOLD" "$csig"; die "cannot read $tmp"; }
  if ! ln -T "$tmp" "$m" 2>/dev/null; then
    rm -f "$tmp"; remove_if_sig "$CONTAINER_HOLD" "$csig"
    die "$m appeared: dev is already held; nothing done"
  fi
  rm -f "$tmp"
  echo "arbdev: rehearsal $id of $sha"
  PORT="$PORT" HOLD_FLAG="$HOLD_FLAG" ARB_DEV_ROOT="$ROOT" \
    "$promote" dry-run --target dev --rehearsal "$id" --approve "$approve" --foreground || rc=$?
  [ "$(sig "$m" || true)" = "$msig" ] && [ "$(sig "$CONTAINER_HOLD" || true)" = "$csig" ] ||
    die "rehearsal $id: its markers are no longer the ones it made; left as they are"
  if [ "$rc" = 0 ]; then clear_markers "$id" "$msig" "$csig"; echo "arbdev: rehearsal $id passed"; return 0; fi
  if serving_clean "$sha" "$digest"; then
    clear_markers "$id" "$msig" "$csig"
    die "rehearsal $id failed ($rc); dev serves $sha again with no flag, markers cleared"
  fi
  die "rehearsal $id failed ($rc) and dev is not back on $sha cleanly; $m and $CONTAINER_HOLD kept: arbdev.sh rehearse --recover $id"
}

# with_lock <fn> [args]: every command that changes builds/ or the container
# (stage, deploy, pull, canary) holds one lock, so none of them overlap.
with_lock() {
  mkdir -p "$ROOT"
  exec 9> "$ROOT/.arbdev.lock"
  flock -w "$LOCK_WAIT" 9 || die "another arbdev command holds $ROOT/.arbdev.lock"
  exec 7> "$CONTAINER_LOCK" || die "cannot open the container lock $CONTAINER_LOCK"
  flock -w "$LOCK_WAIT" 7 || die "another arbdev root holds the container lock $CONTAINER_LOCK"
  "$@"
}

in_maintenance() {
  local why
  if why="$(held_reason)"; then echo "arbdev: $why; skipping"; return 0; fi
  return 1
}

# do_maintenance on|off: claim or release dev for a promotion dry run. Taken
# under the lock, so it waits for a running stage, deploy, pull or canary.
do_maintenance() {
  case "${1:-}" in
    on)
      # An existing marker (perhaps a failed rehearsal's) is kept as it is.
      if [ -e "$ROOT/maintenance" ] || [ -L "$ROOT/maintenance" ]; then
        echo "arbdev: maintenance already on ($ROOT/maintenance); left as it is"; return 0
      fi
      : > "$ROOT/maintenance"; echo "arbdev: maintenance on ($ROOT/maintenance)" ;;
    off)
      if [ -n "$(jq -r '.rehearsal? // empty' "$ROOT/maintenance" 2>/dev/null)" ]; then
        die "$ROOT/maintenance belongs to rehearsal $(jq -r .rehearsal "$ROOT/maintenance"); clear it with arbdev.sh rehearse --recover <id>"
      fi
      rm -f "$ROOT/maintenance"; echo "arbdev: maintenance off" ;;
    *) die "usage: arbdev.sh maintenance on|off" ;;
  esac
}

# manual <fn> [--force-maintenance] [args]: stage and deploy refuse while dev
# is held for a promotion; only the promotion script passes the override.
manual() {
  local fn="$1" why; shift
  if [ "${1:-}" = --force-maintenance ]; then
    shift
  elif why="$(held_reason)"; then
    die "$why: dev is held for a promotion (--force-maintenance is for the promotion script)"
  fi
  "$fn" "$@"
}

# server_pid: the pid of the `arbitron serve` process inside the dev
# container (a child of the container's init), on stdout; dies unless there
# is exactly one.
server_pid() {
  local init kids k a0 a1 found=""
  init="$("$DOCKER" inspect -f '{{.State.Pid}}' arbitron-dev 2>/dev/null)" || die "cannot read the dev container's process"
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

# verify_endpoint <sha>: dev's port is held by the container's own server,
# running exactly builds/<sha>/arbitron, and BASE_URL names that port. Prints
# the URL to use. Nothing is sent to the port before this passes.
verify_endpoint() {
  local sha="$1" pid="${2:-}" url hexport inodes f l ns
  url="http://127.0.0.1:$PORT"
  [ "$BASE_URL" = "$url" ] || die "base URL $BASE_URL is not dev's own port ($url); not running the canary set"
  [ -n "$pid" ] || pid="$(server_pid)"
  ns="$(readlink "$PROC/$pid/ns/net" 2>/dev/null)" && [ "$ns" = "$(readlink "$PROC/self/ns/net" 2>/dev/null)" ] ||
    die "the dev server is not in this host's network namespace; not running the canary set"
  [ "$(sha256sum < "$PROC/$pid/exe" | cut -d' ' -f1)" = "$(sha256sum < "$ROOT/builds/$sha/arbitron" | cut -d' ' -f1)" ] ||
    die "the dev server's binary is not build $sha's; not running the canary set"
  hexport="$(printf '%04X' "$PORT")"
  inodes=" "
  for f in "$PROC/$pid"/fd/*; do
    l="$(readlink "$f" 2>/dev/null)" || continue
    case "$l" in "socket:["*"]") l="${l#socket:[}"; inodes+="${l%]} " ;; esac
  done
  # Every listener on the port must be the server's, and one of them must
  # take IPv4 loopback: 0.0.0.0 or 127.0.0.1 (tcp), or :: (tcp6, dual stack).
  awk -v p="$hexport" -v ino="$inodes" '
    FNR > 1 && $4 == "0A" { n = split($2, a, ":"); if ((a[n] "") == (p "")) {
      if (index(ino, " " $10 " ") == 0) bad = 1
      else if (a[1] == "00000000" || a[1] == "0100007F" || a[1] == "00000000000000000000000000000000") lo = 1 } }
    END { exit !(lo && !bad) }' "$PROC/$pid/net/tcp" "$PROC/$pid/net/tcp6" 2>/dev/null ||
    die "port $PORT is not held (only) by the dev container's arbitron serve; not running the canary set"
  echo "$url"
}

# run_canary <sha> <started_by>: run the build's own canary set against dev
# and keep the result. Every report names the activation it ran against and
# how it was started (post-deploy, timer or manual). It fails closed: a set that writes no report, a report that is not a
# JSON object with a boolean pass, or a pass that disagrees with the exit
# status all record a failure. Dies when the canaries did not pass.
run_canary() {
  local sha="$1" by="$2" d set out raw rc reason="" build act url
  d="$ROOT/builds/$sha"
  is_active "$sha" || die "build $sha has no completed activation of its staged bytes; not running its canary set"
  bound_here || die "the container serves builds from another root, not this root ($ROOT); not running its canary set"
  url="$(verify_endpoint "$sha")"
  build="$(build_id "$sha")"
  act="$(jq -r '.activation // ""' "$ROOT/builds/active.json")"
  set="$d/canary-set"
  mkdir -p "$d/canary"
  out="$d/canary/$(date -u +%Y%m%dT%H%M%SZ)-$$-$RANDOM.json"
  raw="$out.raw"
  if [ -x "$set/run.sh" ]; then
    rc=0
    "$set/run.sh" --base-url "$url" --out "$raw" || rc=$?
    if [ ! -s "$raw" ]; then
      reason="canary set wrote no report"
    elif ! jq -e 'type == "object" and (.pass | type == "boolean")' "$raw" >/dev/null 2>&1; then
      reason="canary report is not a JSON object with a boolean pass"
    elif [ "$(jq -r .pass "$raw")" != "$([ "$rc" = 0 ] && echo true || echo false)" ]; then
      reason="canary report pass disagrees with exit status $rc"
    fi
  else
    rc=1 reason="build has no canary set"
  fi
  if [ -n "$reason" ]; then
    jq -n --arg e "$reason" --argjson rc "$rc" --arg sha "$sha" --arg b "$build" --arg act "$act" --arg by "$by" \
      '{pass: false, error: $e, exit: $rc, sha: $sha, build: $b, activation: $act, started_by: $by}' > "$out"
  else
    jq --arg sha "$sha" --arg b "$build" --arg act "$act" --arg by "$by" \
      '. + {sha: $sha, build: $b, activation: $act, started_by: $by}' "$raw" > "$out"
    rm -f "$raw"
  fi
  relink_canary "$d" "canary/$(basename "$out")"
  if [ "$by" = post-deploy ]; then rm -f "$d/canary-pending"; fi
  if [ -z "$reason" ] && [ "$rc" = 0 ]; then
    printf '%s %s canary pass\n' "$(now)" "$sha" >> "$ROOT/builds/deployed.log"
    return 0
  fi
  printf '%s %s canary FAIL\n' "$(now)" "$sha" >> "$ROOT/builds/deployed.log"
  die "canary failed for $sha${reason:+: $reason} (see $d/canary.json)"
}

relink_canary() {
  ln -sfn "$2" "$1/.canary.json.tmp"
  mv -T "$1/.canary.json.tmp" "$1/canary.json"
}

main_head() {
  local sha
  sha="$(gh api "repos/$GH_REPO/commits/main" | jq -r .sha)"
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "could not read main's head"
  echo "$sha"
}

# ci_staged <sha>: builds/<sha> was staged by pull from this repo's CI and
# carries the artifact binding (run, attempt, artifact id, name and digest).
# Anything else, including round-1 cache entries, is fetched again.
ci_staged() {
  local b="$ROOT/builds/$1/BUILD.json"
  [ -x "$ROOT/builds/$1/arbitron" ] && [ -x "$ROOT/builds/$1/arb" ] && [ -f "$b" ] && kept_sums_match "$1" &&
    jq -e --arg sha "$1" --arg repo "$GH_REPO" '
      .sha == $sha and (.run_id | type == "number") and (.run_attempt | type == "number")
      and .source == "ci:\($repo):run/\(.run_id)/attempt/\(.run_attempt)"
      and (.artifact.id | type == "number")
      and .artifact.name == "arbitron-linux-amd64-\($sha)-\(.run_attempt)"
      and (.artifact.digest | type == "string" and test("^sha256:[0-9a-f]{64}$"))' "$b" >/dev/null 2>&1
}

# kept_sums_match <sha>: the kept checksum list names the staged server and
# CLI exactly. (BUILD.json is not compared: staging adds its binding fields.)
kept_sums_match() {
  local d="$ROOT/builds/$1"
  [ -f "$d/SHA256SUMS" ] && [ -x "$d/arb" ] &&
    grep -qxF "$(sha256sum < "$d/arbitron" | cut -d' ' -f1)  arbitron" "$d/SHA256SUMS" &&
    grep -qxF "$(sha256sum < "$d/arb" | cut -d' ' -f1)  arb" "$d/SHA256SUMS"
}

# find_run <sha>: the newest successful build.yml push run on main for <sha>,
# from this repo, as {id, run_attempt}; empty when there is none.
find_run() {
  gh api "repos/$GH_REPO/actions/workflows/build.yml/runs?branch=main&event=push&status=success&head_sha=$1" |
    jq -c --arg sha "$1" --arg repo "$GH_REPO" '
      [.workflow_runs[]? | select(.head_sha == $sha and .head_branch == "main" and .event == "push"
        and .conclusion == "success" and .path == ".github/workflows/build.yml"
        and .repository.full_name == $repo and .head_repository.full_name == $repo
        and (.id | type == "number") and (.run_attempt | type == "number"))]
      | sort_by(.id) | last | if . then {id, run_attempt} else empty end'
}

ART_FILES="BUILD.json SHA256SUMS arb arbitron canary.tar.gz samples.tar.gz"

# fetch_ci_build <sha> <run json>: fetch the run's artifact for its attempt,
# bound by id and digest, check every byte against its manifest, and stage it
# as builds/<sha>. Dies on any mismatch; stages nothing unless all pass.
fetch_ci_build() {
  local sha="$1" run_id attempt name arts art_id digest tmp d names sums
  run_id="$(jq -r .id <<<"$2")"; attempt="$(jq -r .run_attempt <<<"$2")"
  name="arbitron-linux-amd64-$sha-$attempt"
  arts="$(gh api "repos/$GH_REPO/actions/runs/$run_id/artifacts?per_page=100")"
  [ "$(jq --arg n "$name" '[.artifacts[]? | select(.name == $n)] | length' <<<"$arts")" = 1 ] ||
    die "run $run_id does not hold exactly one artifact named $name; not deploying"
  art_id="$(jq -r --arg n "$name" '.artifacts[] | select(.name == $n) | if .expired then "expired" else .id end' <<<"$arts")"
  [[ "$art_id" =~ ^[0-9]+$ ]] || die "artifact $name is $art_id; not deploying"
  digest="$(jq -r --arg n "$name" '.artifacts[] | select(.name == $n) | .digest // ""' <<<"$arts")"
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || die "artifact $name has no sha256 digest; not deploying"

  PULL_TMP="$(mktemp -d)"
  trap 'rm -rf "$PULL_TMP"' EXIT
  tmp="$PULL_TMP"
  gh api "repos/$GH_REPO/actions/artifacts/$art_id/zip" > "$tmp/a.zip"
  [ "sha256:$(sha256sum "$tmp/a.zip" | cut -d' ' -f1)" = "$digest" ] ||
    die "artifact zip does not match its digest $digest; not deploying"
  names="$(unzip -Z1 "$tmp/a.zip" | LC_ALL=C sort | tr '\n' ' ')"
  [ "$names" = "$ART_FILES " ] || die "artifact holds an unexpected file set ($names); not deploying"
  mkdir "$tmp/a"
  unzip -q "$tmp/a.zip" -d "$tmp/a"
  sums="$tmp/a/SHA256SUMS"
  [ "$(wc -l < "$sums")" -eq 5 ] &&
    [ "$(grep -cE '^[0-9a-f]{64}  (arbitron|arb|samples\.tar\.gz|canary\.tar\.gz|BUILD\.json)$' "$sums")" -eq 5 ] &&
    [ "$(cut -c67- "$sums" | LC_ALL=C sort -u | wc -l)" -eq 5 ] ||
    die "artifact checksum list is malformed; not deploying"
  ( cd "$tmp/a" && sha256sum --quiet --strict -c SHA256SUMS ) || die "artifact checksum mismatch; not deploying"
  jq -e --arg sha "$sha" --argjson run "$run_id" --argjson at "$attempt" \
    '.sha == $sha and .run_id == $run and .run_attempt == $at' "$tmp/a/BUILD.json" >/dev/null ||
    die "artifact BUILD.json does not name commit $sha, run $run_id, attempt $attempt; not deploying"

  d="$ROOT/builds/$sha"
  rm -rf "$d.partial"; mkdir -p "$d.partial/samples" "$d.partial/canary-set"
  install -m 0755 "$tmp/a/arbitron" "$d.partial/arbitron"
  install -m 0755 "$tmp/a/arb" "$d.partial/arb"
  install -m 0644 "$tmp/a/SHA256SUMS" "$d.partial/SHA256SUMS"
  tar -xzf "$tmp/a/samples.tar.gz" -C "$d.partial/samples"
  tar -xzf "$tmp/a/canary.tar.gz" -C "$d.partial/canary-set"
  jq --arg src "ci:$GH_REPO:run/$run_id/attempt/$attempt" --arg at "$(now)" \
     --argjson id "$art_id" --arg n "$name" --arg dg "$digest" \
    '. + {source: $src, fetched_at: $at, artifact: {id: $id, name: $n, digest: $dg}}' \
    "$tmp/a/BUILD.json" > "$d.partial/BUILD.json"
  deactivate_if "$sha"
  rm -rf "$d"; mv "$d.partial" "$d"
  echo "arbdev: staged $sha from run $run_id attempt $attempt (artifact $art_id)"
}

# do_pull: dev is up to date when main's verified CI build is current and was
# brought up healthy on exactly those bytes, and its canary set has a result. Otherwise fetch it (unless CI already staged it), recheck main,
# deploy, and run the canary set.
do_pull() {
  in_maintenance && return 0
  local main run d
  # Before anything is fetched or replaced: a config the deploy would refuse
  # must not cost the active build its record.
  ensure_hold_flag
  main="$(main_head)"
  d="$ROOT/builds/$main"
  if ci_staged "$main" && is_active "$main" && bound_here; then
    if [ -e "$d/canary-pending" ]; then run_canary "$main" post-deploy; fi
    echo "arbdev: up to date at $main"; return 0
  fi
  if ! ci_staged "$main"; then
    run="$(find_run "$main")"
    if [ -z "$run" ]; then echo "arbdev: main $main is not built yet"; return 0; fi
    fetch_ci_build "$main" "$run"
  fi
  if [ "$(main_head)" != "$main" ]; then
    echo "arbdev: main moved on from $main; the next pull deploys the new head"; return 0
  fi
  do_deploy "$main"
  run_canary "$main" post-deploy
}

# do_canary [--timer]: the canary timer passes --timer; anything else is a
# manual run.
do_canary() {
  local by=manual cur
  case "${1:-}" in
    "") ;;
    --timer)
      # Only the canary timer's own unit run may say timer: systemd gives the
      # service its invocation id, which must be the unit's current one.
      local inv
      inv="$($SYSTEMCTL_SHOW show -p InvocationID --value arbitron-dev-canary.service 2>/dev/null || true)"
      # A start by hand of the same unit has no timer trigger.
      [ -n "${INVOCATION_ID:-}" ] && [ "$inv" = "$INVOCATION_ID" ] && [ "${TRIGGER_UNIT:-}" = arbitron-dev-canary.timer ] ||
        die "--timer is only for the canary timer's unit (arbitron-dev-canary.service started by arbitron-dev-canary.timer)"
      by=timer ;;
    *) die "usage: arbdev.sh canary [--timer]" ;;
  esac
  in_maintenance && return 0
  cur="$(readlink "$ROOT/builds/current" 2>/dev/null)" || die "no current build"
  run_canary "$cur" "$by"
}

cmd_stage() { with_lock manual do_stage "$@"; }
cmd_deploy() { with_lock manual do_deploy "$@"; }
cmd_maintenance() { with_lock do_maintenance "$@"; }
# The generation check runs under the locks install-timer holds, so a timer
# that waited out an install sees the units it published.
paired() { units_paired; "$@"; }
cmd_pull() { with_lock paired do_pull; }
cmd_canary() { with_lock paired do_canary "$@"; }

# sd_quote <value>: one double-quoted systemd word (\, " escaped; % doubled).
sd_quote() {
  local v="$1"
  v="${v//\\/\\\\}"; v="${v//\"/\\\"}"; v="${v//%/%%}"
  printf '"%s"' "$v"
}

# render_units <tooling dir> <out dir>: the two services and two timers, with
# ExecStart under <tooling dir>.
render_units() {
  local t="$1" o="$2" me env="" kv
  me="$(id -un)"
  for kv in ARB_DEV_ROOT="$ROOT" ARB_DEV_REPO="$t" ARB_DEV_GH_REPO="$GH_REPO" ARB_DEV_PORT="$PORT" \
            ARB_DEV_BASE_URL="$BASE_URL" ARB_DEV_HEALTH_URL="$HEALTH_URL"; do
    env+="Environment=$(sd_quote "$kv")"$'\n'
  done
  mkdir -p "$o"
  svc() { # svc <description> <command>
    printf '[Unit]\nDescription=%s\nRequires=docker.service\nAfter=docker.service network-online.target\nWants=network-online.target\n\n[Service]\nType=oneshot\nUser=%s\n%sExecStart=%s %s\n' \
      "$1" "$me" "$env" "$(sd_quote "$t/arbdev.sh")" "$2"
  }
  svc "Arbitron dev: deploy main's newest CI build and run its canaries" pull > "$o/arbitron-dev-pull.service"
  svc "Arbitron dev: rerun the canary set against the current build" "canary --timer" > "$o/arbitron-dev-canary.service"
  printf '[Unit]\nDescription=Arbitron dev: poll main for a new build\n\n[Timer]\nOnBootSec=2min\nOnUnitActiveSec=5min\n\n[Install]\nWantedBy=timers.target\n' \
    > "$o/arbitron-dev-pull.timer"
  printf '[Unit]\nDescription=Arbitron dev: canary cycle every 6 hours\n\n[Timer]\nOnCalendar=*-*-* 00/6:30:00\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n' \
    > "$o/arbitron-dev-canary.timer"
}

UNITS="arbitron-dev-pull.service arbitron-dev-pull.timer arbitron-dev-canary.service arbitron-dev-canary.timer"

# cmd_install_timer (under the lock): stage a new tooling copy and the units,
# verify the units against the staged copy, and only then publish: the
# tooling by atomically repointing <root>/tooling at tooling.d/<stamp>, each
# unit by rename. A rejected unit changes nothing that is installed.
cmd_install_timer() {
  local u="$SYSTEMD_DIR" stamp new name
  stamp="$(date -u +%Y%m%dT%H%M%SZ)-$$"
  mkdir -p "$ROOT/tooling.d"
  new="$ROOT/tooling.d/$stamp"
  # A plain tooling directory comes from an installer older than tooling
  # generations; its timers read through that path, so it cannot be swapped
  # safely while they run. Migrate it by hand (stop the timers, remove it).
  if [ -e "$ROOT/tooling" ] && [ ! -L "$ROOT/tooling" ]; then
    die "$ROOT/tooling is a plain directory from an older installer; stop the timers and remove it by hand, then rerun"
  fi
  INSTALL_TMP="$(mktemp -d)" INSTALL_PARTIAL="$new.partial"
  trap 'rm -rf "$INSTALL_TMP" "$INSTALL_PARTIAL"' EXIT
  mkdir "$INSTALL_PARTIAL"
  install -m 0755 "$SCRIPT_DIR/arbdev.sh" "$INSTALL_PARTIAL/arbdev.sh"
  install -m 0644 "$SCRIPT_DIR/compose.yaml" "$INSTALL_PARTIAL/compose.yaml"
  : > "$INSTALL_PARTIAL/.inuse"
  if [ -f "$SCRIPT_DIR/seccomp-dev.json" ]; then install -m 0644 "$SCRIPT_DIR/seccomp-dev.json" "$INSTALL_PARTIAL/seccomp-dev.json"; fi
  render_units "$INSTALL_PARTIAL" "$INSTALL_TMP/check"
  if [ -n "$SYSTEMD_ANALYZE" ] && command -v "${SYSTEMD_ANALYZE%% *}" >/dev/null 2>&1; then
    # shellcheck disable=SC2086 # the override may carry arguments
    ( cd "$INSTALL_TMP/check" && $SYSTEMD_ANALYZE verify $UNITS ) ||
      die "systemd-analyze rejected the units; nothing installed"
  fi
  # Each unit names its own immutable generation (tooling.d/<stamp>), never
  # the shared link, so a unit is always paired with the tooling it was
  # rendered for. Publication: the generation, then each unit, then the
  # convenience link; old generations are pruned only after systemd has
  # reloaded. An interrupted or failed publication leaves every unit pointing
  # at a complete generation that still exists.
  render_units "$new" "$INSTALL_TMP/final"

  mv "$INSTALL_PARTIAL" "$new"
  INSTALL_PARTIAL=""
  for name in $UNITS; do
    if [ -w "$u" ] || { [ ! -e "$u" ] && mkdir -p "$u" 2>/dev/null; }; then
      { install -m 0644 "$INSTALL_TMP/final/$name" "$u/.$name.tmp" && mv -fT "$u/.$name.tmp" "$u/$name"; } ||
        die "could not install $name; the units still point at complete generations"
    else
      { sudo install -m 0644 "$INSTALL_TMP/final/$name" "$u/.$name.tmp" && sudo mv -fT "$u/.$name.tmp" "$u/$name"; } ||
        die "could not install $name; the units still point at complete generations"
    fi
  done
  # The shared link moves only after systemd has the new units: until then,
  # units from an older installer that still point through <root>/tooling
  # keep running the tooling they were written for.
  $SYSTEMCTL daemon-reload || die "daemon-reload failed; the tooling link still names the previous generation"
  $SYSTEMCTL enable --now arbitron-dev-pull.timer arbitron-dev-canary.timer ||
    die "enabling the timers failed; the tooling link still names the previous generation"
  ln -sfn "tooling.d/$stamp" "$ROOT/.tooling.tmp"
  mv -T "$ROOT/.tooling.tmp" "$ROOT/tooling"
  # Prune older generations nobody is using; one still in use stays for the
  # next install to collect.
  for name in "$ROOT"/tooling.d/*; do
    [ "$name" = "$new" ] && continue
    if [ -f "$name/.inuse" ]; then
      ( flock -n -x 7 && rm -rf "$name" ) 7<"$name/.inuse" || true
    else
      # A generation from before in-use markers cannot prove it is idle:
      # keep it, and say so.
      echo "arbdev: keeping $(basename "$name") (no in-use marker; remove it by hand once idle)" >&2
    fi
  done
  echo "arbdev: timers installed (tooling in $new)"
}

cmd_status() {
  echo "root:    $ROOT"
  echo "current: $(readlink "$ROOT/builds/current" 2>/dev/null || echo none)"
  echo "active:  $(jq -c . "$ROOT/builds/active.json" 2>/dev/null || echo none)"
  compose ps arbitron 2>/dev/null || true
  if curl -fsS -m 5 "$HEALTH_URL" >/dev/null 2>&1; then echo "health:  ok"; else echo "health:  DOWN"; fi
}

# units_paired: a pull or canary run from an installed generation does work
# only when both timer services name that same generation. install-timer
# writes the two service files one after the other; if it is interrupted
# between them, both timers stand idle until it is rerun, never running
# from different generations (whose locks or rules may differ).
units_paired() {
  case "$(cd "$SCRIPT_DIR" && pwd -P)" in */tooling.d/*) ;; *) return 0 ;; esac
  local me n
  me="$ROOT/tooling.d/$(basename "$SCRIPT_DIR")/arbdev.sh"
  for n in arbitron-dev-pull.service arbitron-dev-canary.service; do
    grep -qF "ExecStart=$(sd_quote "$me") " "$SYSTEMD_DIR/$n" 2>/dev/null || {
      echo "arbdev: the timer units do not both name this tooling generation; rerun arbdev.sh install-timer" >&2
      exit 75; }
  done
}

main() {
  local cmd="${1:-}"; shift || true
  case "$cmd" in
    init) cmd_init "$@" ;;
    build-tools) cmd_build_tools "$@" ;;
    stage) cmd_stage "$@" ;;
    deploy) cmd_deploy "$@" ;;
    status) cmd_status ;;
    lock-path) printf '%s\n' "$CONTAINER_LOCK" ;;
    pull) cmd_pull ;;
    canary) cmd_canary "$@" ;;
    install-timer) with_lock cmd_install_timer ;;
    maintenance) cmd_maintenance "$@" ;;
    rehearse) cmd_rehearse "$@" ;;
    logs) compose logs -f arbitron ;;
    *) sed -n '2,56p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; [ -z "$cmd" ] || exit 64 ;;
  esac
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then main "$@"; fi
