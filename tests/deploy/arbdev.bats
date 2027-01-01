#!/usr/bin/env bats
# Tests for deploy/dev/arbdev.sh. Docker and the health endpoint are stubbed:
# ARB_DEV_DOCKER points at a recording stub, ARB_DEV_HEALTH_URL at a file:// URL.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../deploy/dev/arbdev.sh"
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root"
  export ARB_DEV_HEALTH_TIMEOUT=3
  STUB_DIR="$BATS_TEST_TMPDIR/stub"
  mkdir -p "$STUB_DIR"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log"
  cat > "$STUB_DIR/docker" <<'EOF'
#!/bin/bash
echo "$* | image=${ARB_DEV_IMAGE:-} uid=${ARB_DEV_UID:-} gid=${ARB_DEV_GID:-}" >> "$DOCKER_LOG"
# `compose ... ps -q arbitron` prints an id only when STUB_RUNNING=1.
# `inspect` reports the container's builds mount: $STUB_MOUNT when set (one
# value, or a file of values consumed per call), else this root's builds.
case "$*" in inspect*)
  if [ -f "${STUB_MOUNT:-/nonexistent}" ]; then head -1 "$STUB_MOUNT"; sed -i 1d "$STUB_MOUNT"
  else echo "${STUB_MOUNT:-$ARB_DEV_ROOT/builds}"; fi; exit 0 ;; esac
case "$*" in *" ps -q arbitron"*) [ "${STUB_RUNNING:-0}" = 1 ] && echo abc123 ;; esac
exit 0
EOF
  chmod +x "$STUB_DIR/docker"
  export ARB_DEV_DOCKER="$STUB_DIR/docker"
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  HEALTH_FILE="$BATS_TEST_TMPDIR/health"
  export ARB_DEV_HEALTH_URL="file://$HEALTH_FILE"

  # A tiny git repo to resolve refs against (stage itself is exercised by
  # pre-staging builds, so these tests never run go build).
  export ARB_DEV_REPO="$BATS_TEST_TMPDIR/repo"
  git init -q "$ARB_DEV_REPO"
  git -C "$ARB_DEV_REPO" -c user.email=t@t -c user.name=t commit -q --allow-empty -m one
  SHA1="$(git -C "$ARB_DEV_REPO" rev-parse HEAD)"
  git -C "$ARB_DEV_REPO" -c user.email=t@t -c user.name=t commit -q --allow-empty -m two
  SHA2="$(git -C "$ARB_DEV_REPO" rev-parse HEAD)"
}

prestage() { # prestage <sha>: fake a staged build without compiling
  mkdir -p "$ARB_DEV_ROOT/builds/$1/samples"
  printf '#!/bin/sh\n' > "$ARB_DEV_ROOT/builds/$1/arbitron"
  chmod +x "$ARB_DEV_ROOT/builds/$1/arbitron"
  printf '#!/bin/sh\n' > "$ARB_DEV_ROOT/builds/$1/arb"
  chmod +x "$ARB_DEV_ROOT/builds/$1/arb"
  echo '{}' > "$ARB_DEV_ROOT/builds/$1/BUILD.json"
}

stageable_ref() {
  # A ref with both command packages and samples; only the compiler is stubbed.
  mkdir -p "$ARB_DEV_REPO/samples/wf" "$ARB_DEV_REPO/cmd/arbitron" "$ARB_DEV_REPO/cmd/arb"
  echo 'x' > "$ARB_DEV_REPO/samples/wf/workflow.json"
  echo 'x' > "$ARB_DEV_REPO/samples/wf/thing_test.go"
  echo 'package main' > "$ARB_DEV_REPO/cmd/arbitron/main.go"
  echo 'package main' > "$ARB_DEV_REPO/cmd/arb/main.go"
  git -C "$ARB_DEV_REPO" add -A
  git -C "$ARB_DEV_REPO" -c user.email=t@t -c user.name=t commit -q -m three
  SHA3="$(git -C "$ARB_DEV_REPO" rev-parse HEAD)"
  cat > "$STUB_DIR/go" <<'EOF2'
#!/bin/bash
echo "$*" >> "$GO_LOG"
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift ;; ./cmd/*) pkg="$1" ;; esac
  shift
done
if [ "$pkg" = ./cmd/arb ] && [ "${GO_FAIL_CLI:-0}" = 1 ]; then
  echo 'build-cli-failed' >&2; exit 73
fi
case "$pkg" in ./cmd/arbitron|./cmd/arb) ;; *) exit 74 ;; esac
printf '#!/bin/sh\necho BUILT-%s\n' "${pkg##*/}" > "$out"
chmod +x "$out"
EOF2
  chmod +x "$STUB_DIR/go"
  export ARB_DEV_GO="$STUB_DIR/go"
  export GO_LOG="$BATS_TEST_TMPDIR/go.log"
}

@test "init creates config and a private env file with a 32-byte master key" {
  run "$SCRIPT" init
  [ "$status" -eq 0 ]
  h="$ARB_DEV_ROOT/home/.arbitron"
  grep -q 'port: 9090' "$h/config.yaml"
  grep -q 'sourcedir: "/opt/arbitron/builds/current/samples"' "$h/config.yaml"
  [ "$(stat -c %a "$h/arbitron.env")" = 600 ]
  [ "$(stat -c %a "$h/secrets")" = 700 ]
  key="$(sed -n 's/^ARBITRON_MASTER_KEY=//p' "$h/arbitron.env")"
  [ "$(printf '%s' "$key" | base64 -d | wc -c)" -eq 32 ]
  grep -qx "ARBITRON_CODEX_INTERACTIVE_VERIFIED=true" "$h/arbitron.env"
}

@test "init never overwrites an existing config or master key" {
  "$SCRIPT" init
  h="$ARB_DEV_ROOT/home/.arbitron"
  echo "# edited" >> "$h/config.yaml"
  before_key="$(cat "$h/arbitron.env")"
  run "$SCRIPT" init
  [ "$status" -eq 0 ]
  grep -q '# edited' "$h/config.yaml"
  [ "$(cat "$h/arbitron.env")" = "$before_key" ]
}

@test "init does not print the master key" {
  run "$SCRIPT" init
  key="$(sed -n 's/^ARBITRON_MASTER_KEY=//p' "$ARB_DEV_ROOT/home/.arbitron/arbitron.env")"
  [[ "$output" != *"$key"* ]]
}

@test "deploy refuses before init" {
  prestage "$SHA1"
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -ne 0 ]
  [[ "$output" == *"not initialised"* ]]
}

@test "deploy rejects an unknown ref" {
  "$SCRIPT" init
  run "$SCRIPT" deploy no-such-ref
  [ "$status" -ne 0 ]
  [[ "$output" == *"unknown ref"* ]]
}

@test "deploy points current at the build, starts the container and logs it" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -eq 0 ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA1" ]
  grep -q "up -d arbitron" "$DOCKER_LOG"
  grep -q "$SHA1 deployed (previous none)" "$ARB_DEV_ROOT/builds/deployed.log"
}

@test "redeploy restarts a running container and records the previous build" {
  "$SCRIPT" init; prestage "$SHA1"; prestage "$SHA2"; touch "$HEALTH_FILE"
  "$SCRIPT" deploy "$SHA1"
  STUB_RUNNING=1 run "$SCRIPT" deploy "$SHA2"
  [ "$status" -eq 0 ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA2" ]
  grep -q "restart arbitron" "$DOCKER_LOG"
  grep -q "$SHA2 deployed (previous $SHA1)" "$ARB_DEV_ROOT/builds/deployed.log"
}

@test "the current link is relative so it resolves inside the container mount" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  "$SCRIPT" deploy "$SHA1"
  link="$(readlink "$ARB_DEV_ROOT/builds/current")"
  [[ "$link" != /* ]]
}

@test "an unhealthy deploy fails and is recorded as UNHEALTHY" {
  "$SCRIPT" init; prestage "$SHA1"   # no health file: health never answers
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -ne 0 ]
  [[ "$output" == *"did not become healthy"* ]]
  grep -q "$SHA1 UNHEALTHY" "$ARB_DEV_ROOT/builds/deployed.log"
}

@test "an already staged build is not rebuilt" {
  prestage "$SHA1"
  run "$SCRIPT" stage "$SHA1"
  [ "$status" -eq 0 ]
  [[ "$output" == *"already staged"* ]]
}

@test "unknown subcommand exits 64 with usage" {
  run "$SCRIPT" bogus
  [ "$status" -eq 64 ]
  [[ "$output" == *"arbdev.sh init"* ]]
}

@test "stage builds the binary, copies samples without tests, writes BUILD.json and exits cleanly" {
  stageable_ref
  run "$SCRIPT" stage "$SHA3"
  [ "$status" -eq 0 ]
  [[ "$output" != *"unbound variable"* ]]
  d="$ARB_DEV_ROOT/builds/$SHA3"
  [ -x "$d/arbitron" ]
  # The CLI is staged beside the server, both stamped with the same version.
  [ -x "$d/arb" ]
  [ "$(grep -c 'buildinfo.Version=' "$GO_LOG")" -eq 2 ]
  [ "$(grep -o 'buildinfo.Version=[^ ]*' "$GO_LOG" | sort -u | wc -l)" -eq 1 ]
  grep -q "buildinfo.Commit=$SHA3" "$GO_LOG"
  grep -q './cmd/arb$' "$GO_LOG"
  [ -f "$d/samples/wf/workflow.json" ]
  [ ! -e "$d/samples/wf/thing_test.go" ]
  [ "$(jq -r .sha "$d/BUILD.json")" = "$SHA3" ]
  [ ! -e "$d.partial" ]
}

# G-35: an old cache must not count as a deployed pair. Reverting the
# executable arb check makes these succeed without repairing the sink.
@test "stage and deploy rebuild a cached server with missing or non-executable arb" {
  stageable_ref
  "$SCRIPT" init
  touch "$HEALTH_FILE"
  for entry in stage deploy; do
    for broken in missing non-executable; do
      prestage "$SHA3"
      d="$ARB_DEV_ROOT/builds/$SHA3"
      if [ "$broken" = missing ]; then rm "$d/arb"; else chmod 0644 "$d/arb"; fi
      : > "$GO_LOG"
      run "$SCRIPT" "$entry" "$SHA3"
      [ "$status" -eq 0 ] || { echo "$entry/$broken: $output"; return 1; }
      [ -x "$d/arbitron" ]
      [ -x "$d/arb" ]
      [ "$("$d/arbitron")" = BUILT-arbitron ]
      [ "$("$d/arb")" = BUILT-arb ]
      [ "$(grep -c 'buildinfo.Version=' "$GO_LOG")" -eq 2 ]
      [ ! -e "$d.partial" ]
      if [ "$entry" = deploy ]; then
        [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA3" ]
        [ "$(jq -r .sha "$ARB_DEV_ROOT/builds/active.json")" = "$SHA3" ]
      fi
    done
  done
}

@test "a failed rebuild of a pre-arb cache preserves the active build and never restarts" {
  stageable_ref
  "$SCRIPT" init
  prestage "$SHA1"
  touch "$HEALTH_FILE"
  "$SCRIPT" deploy "$SHA1"
  cp "$ARB_DEV_ROOT/builds/active.json" "$BATS_TEST_TMPDIR/active.before"
  prestage "$SHA3"
  d="$ARB_DEV_ROOT/builds/$SHA3"
  rm "$d/arb"
  cp "$d/arbitron" "$BATS_TEST_TMPDIR/server.before"
  : > "$DOCKER_LOG"
  GO_FAIL_CLI=1 run "$SCRIPT" deploy "$SHA3"
  [ "$status" -ne 0 ]
  [[ "$output" == *"build-cli-failed"* && "$output" == *"staging $SHA3 failed"* ]]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$SHA1" ]
  cmp "$ARB_DEV_ROOT/builds/active.json" "$BATS_TEST_TMPDIR/active.before"
  cmp "$d/arbitron" "$BATS_TEST_TMPDIR/server.before"
  [ ! -e "$d/arb" ]
  [ ! -e "$d.partial" ]
  [ ! -s "$DOCKER_LOG" ]
}

@test "dev seccomp profile is the chromium profile plus bubblewrap's mount syscalls" {
  base="$BATS_TEST_DIRNAME/../../docker/seccomp-chromium.json"
  dev="$BATS_TEST_DIRNAME/../../deploy/dev/seccomp-dev.json"
  [ -f "$dev" ]
  # Every rule of the base profile is kept unchanged.
  run jq -e --slurpfile b "$base" '. as $d | ($b[0].syscalls - $d.syscalls) == [] and $d.defaultAction == $b[0].defaultAction' "$dev"
  [ "$status" -eq 0 ]
  # An unconditional allow (no caps include) for the calls bwrap makes in its user namespace.
  for s in mount umount2 pivot_root; do
    run jq -e --arg s "$s" '[.syscalls[] | select((.names | index($s)) and .action == "SCMP_ACT_ALLOW" and (.includes.caps // []) == [])] | length > 0' "$dev"
    [ "$status" -eq 0 ]
  done
  grep -q 'seccomp=seccomp-dev.json' "$BATS_TEST_DIRNAME/../../deploy/dev/compose.yaml"
}

@test "the container uses host networking (Docker NAT breaks LAN access under WSL mirrored mode)" {
  c="$BATS_TEST_DIRNAME/../../deploy/dev/compose.yaml"
  grep -q '^    network_mode: host$' "$c"
  ! grep -q '^    ports:' "$c"
}

@test "the claude binary path in the generated config is one the image build verifies" {
  "$SCRIPT" init
  bin="$(sed -n 's/^  binarypath: "\(.*\)"$/\1/p' "$ARB_DEV_ROOT/home/.arbitron/config.yaml")"
  [ -n "$bin" ]
  grep -q "test -x $bin" "$BATS_TEST_DIRNAME/../../deploy/dev/Dockerfile"
}

@test "build-tools builds only the base image when there is no local layer" {
  run "$SCRIPT" build-tools
  [ "$status" -eq 0 ]
  grep -q "compose .* build | image=arbitron-dev-tools:latest " "$DOCKER_LOG"
  ! grep -q "arbitron-dev-tools:local" "$DOCKER_LOG"
}

@test "build-tools layers ARB_DEV_ROOT/local-image over the base image" {
  mkdir -p "$ARB_DEV_ROOT/local-image"
  echo 'FROM arbitron-dev-tools:latest' > "$ARB_DEV_ROOT/local-image/Dockerfile"
  run "$SCRIPT" build-tools
  [ "$status" -eq 0 ]
  # The base is built under its own tag first, then the local layer on top of it.
  [ "$(sed -n 1p "$DOCKER_LOG" | grep -c ' build | image=arbitron-dev-tools:latest ')" -eq 1 ]
  sed -n 2p "$DOCKER_LOG" | grep -q "^build -t arbitron-dev-tools:local $ARB_DEV_ROOT/local-image "
}

@test "deploy runs the local image when a local layer exists, the base image otherwise" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  "$SCRIPT" deploy "$SHA1"
  grep -q "up -d arbitron | image=arbitron-dev-tools:latest " "$DOCKER_LOG"
  mkdir -p "$ARB_DEV_ROOT/local-image"
  echo 'FROM arbitron-dev-tools:latest' > "$ARB_DEV_ROOT/local-image/Dockerfile"
  : > "$DOCKER_LOG"
  "$SCRIPT" deploy "$SHA1"
  grep -q "up -d arbitron | image=arbitron-dev-tools:local " "$DOCKER_LOG"
}

@test "the image user takes the host user's uid and gid so the home mount stays writable" {
  run "$SCRIPT" build-tools
  [ "$status" -eq 0 ]
  grep -q "uid=$(id -u) gid=$(id -g)$" "$DOCKER_LOG"
  c="$BATS_TEST_DIRNAME/../../deploy/dev/compose.yaml"
  grep -q 'ARB_UID: ${ARB_DEV_UID:-1000}' "$c"
  grep -q 'ARB_GID: ${ARB_DEV_GID:-1000}' "$c"
  grep -q 'image: ${ARB_DEV_IMAGE:-arbitron-dev-tools:latest}' "$c"
}

@test "a running container bound to another root is recreated, not restarted" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  printf '%s\n%s\n' /elsewhere/builds "$ARB_DEV_ROOT/builds" > "$BATS_TEST_TMPDIR/mounts"
  STUB_RUNNING=1 STUB_MOUNT="$BATS_TEST_TMPDIR/mounts" run "$SCRIPT" deploy "$SHA1"
  [ "$status" -eq 0 ]
  grep -q "up -d --force-recreate arbitron" "$DOCKER_LOG"
  ! grep -q "restart arbitron" "$DOCKER_LOG" || false
  [ -f "$ARB_DEV_ROOT/builds/active.json" ]
}

@test "a container still bound to another root after the deploy is never activated" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  STUB_RUNNING=1 STUB_MOUNT=/elsewhere/builds run "$SCRIPT" deploy "$SHA1"
  [ "$status" -ne 0 ]
  [[ "$output" == *"not this root"* ]]
  [ ! -f "$ARB_DEV_ROOT/builds/active.json" ]
}

@test "the tools image carries a C compiler, so the gates' go test -race can run" {
  d="$BATS_TEST_DIRNAME/../../deploy/dev/Dockerfile"
  grep -Eq '^\s+.*\bgcc\b' "$d"
  grep -Eq '^\s+.*\blibc6-dev\b' "$d"
}

# --- The server hold flag (docs/designs/2026-12-09-promote-prod.md) ---

FLAG_LINE='  holdflagpath: "/home/arbitron/.arbitron/server-hold"'

@test "init writes dev's server hold flag path under queue" {
  "$SCRIPT" init
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  grep -qxF "$FLAG_LINE" "$c"
  [ "$(awk '/^queue:/{q=1;next} /^[^ ]/{q=0} q && /holdflagpath/' "$c" | wc -l)" -eq 1 ]
}

@test "deploy and init refuse, writing nothing, a config without the hold flag path" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  for variant in noline noqueue nonewline quoted; do
    rm -f "$c"; "$SCRIPT" init >/dev/null
    case "$variant" in
      noline) sed -i '/holdflagpath/d' "$c" ;;
      noqueue) awk '/^queue:/{s=1;next} s && /^ /{next} {s=0; print}' "$c" > "$c.n" && mv "$c.n" "$c" ;;
      nonewline) sed -i '/holdflagpath/d' "$c"; printf 'x: 1' >> "$c" ;;
      quoted) sed -i '/holdflagpath/d; s/^queue:/"queue":/' "$c" ;;
    esac
    cp "$c" "$BATS_TEST_TMPDIR/before"
    : > "$DOCKER_LOG"
    run "$SCRIPT" deploy "$SHA1"
    [ "$status" -ne 0 ]
    [[ "$output" == *"holdflagpath"* ]]
    cmp -s "$c" "$BATS_TEST_TMPDIR/before"
    ! grep -q "up -d\\|restart" "$DOCKER_LOG"
    run "$SCRIPT" init
    [ "$status" -ne 0 ]
    [[ "$output" == *"holdflagpath"* ]]
    cmp -s "$c" "$BATS_TEST_TMPDIR/before"
  done
}

@test "deploy refuses a queue section whose other entries are not indented two spaces" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  sed -i 's/^  \(globalcap\|perusercap\)/    \1/' "$c"   # the printed line, added to a four-space block
  : > "$DOCKER_LOG"
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -ne 0 ]
  [[ "$output" == *"holdflagpath"* ]]
  ! grep -q "up -d\\|restart" "$DOCKER_LOG"
}

@test "deploy accepts the flag path under a commented queue header" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  sed -i 's/^queue:$/queue: # concurrency limits/' "$c"
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -eq 0 ]
}

@test "deploy refuses the flag path outside queue or given twice" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  for variant in outside twice also dupkey; do
    rm -f "$c"; "$SCRIPT" init >/dev/null
    case "$variant" in
      outside) sed -i '/holdflagpath/d' "$c"; printf 'other:\n%s\n' "$FLAG_LINE" >> "$c" ;;
      twice) printf 'queue:\n%s\n' "$FLAG_LINE" >> "$c" ;;
      also) printf 'other:\n%s\n' "$FLAG_LINE" >> "$c" ;;
      dupkey) printf '"queue": {}\n' >> "$c" ;;
    esac
    run "$SCRIPT" deploy "$SHA1"
    [ "$status" -ne 0 ]
    [[ "$output" == *"holdflagpath"* ]]
  done
}

@test "deploy refuses a config or env file that names another hold flag" {
  "$SCRIPT" init; prestage "$SHA1"; touch "$HEALTH_FILE"
  c="$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  sed -i 's#server-hold"#elsewhere"#' "$c"
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -ne 0 ]
  [[ "$output" == *"holdflagpath"* ]]
  ! grep -q "up -d" "$DOCKER_LOG"
  sed -i 's#elsewhere"#server-hold"#' "$c"
  echo 'ARBITRON_QUEUE_HOLDFLAGPATH=/tmp/x' >> "$ARB_DEV_ROOT/home/.arbitron/arbitron.env"
  run "$SCRIPT" deploy "$SHA1"
  [ "$status" -ne 0 ]
  [[ "$output" == *"ARBITRON_QUEUE_HOLDFLAGPATH"* ]]
  ! grep -q "up -d" "$DOCKER_LOG"
}
