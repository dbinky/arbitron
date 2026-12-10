#!/usr/bin/env bats
# Tests for arbdev.sh pull / canary / install-timer: continuous deploy of main
# to the dev server from CI build artifacts (design §9a). gh, docker, the
# health endpoint, systemctl and the canary runner are all stubbed.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../deploy/dev/arbdev.sh"
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root"
  export ARB_DEV_HEALTH_TIMEOUT=3
  export ARB_DEV_GH_REPO="acme/arbitron"
  STUB_DIR="$BATS_TEST_TMPDIR/stub"; mkdir -p "$STUB_DIR"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log" GH_LOG="$BATS_TEST_TMPDIR/gh.log"
  export DOCKER_FAIL="$BATS_TEST_TMPDIR/docker.fail" DOCKER_PS_FAIL="$BATS_TEST_TMPDIR/docker.psfail"
  export DOCKER_PS_ID="$BATS_TEST_TMPDIR/docker.psid"
  cat > "$STUB_DIR/docker" <<'EOF'
#!/bin/bash
echo "$*" >> "$DOCKER_LOG"
# `inspect` reports the container's builds mount: $STUB_MOUNT when set (one
# value, or a file of values consumed per call), else this root's builds.
# `inspect -f {{.State.Pid}}` reports the container's init pid (100).
case "$*" in *State.Pid*) echo "${STUB_PID:-100}"; exit 0 ;; esac
case "$*" in inspect*)
  if [ -f "${STUB_MOUNT:-/nonexistent}" ]; then head -1 "$STUB_MOUNT"; sed -i 1d "$STUB_MOUNT"
  else echo "${STUB_MOUNT:-$ARB_DEV_ROOT/builds}"; fi; exit 0 ;; esac
case " $* " in
  *" up "*|*" restart "*) if [ -e "$DOCKER_FAIL" ]; then rm -f "$DOCKER_FAIL"; exit 1; fi ;;
  *" ps -q "*) [ -e "$DOCKER_PS_FAIL" ] && exit 1; [ -e "$DOCKER_PS_ID" ] && cat "$DOCKER_PS_ID" ;;
esac
exit 0
EOF
  chmod +x "$STUB_DIR/docker"
  export ARB_DEV_DOCKER="$STUB_DIR/docker"
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  touch "$BATS_TEST_TMPDIR/health"
  export ARB_DEV_HEALTH_URL="file://$BATS_TEST_TMPDIR/health"
  export ARB_DEV_REPO="$BATS_TEST_TMPDIR/norepo"   # pull needs no checkout
  # A fake /proc: the container's init (100) has one child (101), an
  # `arbitron serve` running the current build that owns the socket listening
  # on dev's port (9090 = 0x2382).
  export ARB_DEV_PROC="$BATS_TEST_TMPDIR/proc"
  fake_server
  export CANARY_RAN="$BATS_TEST_TMPDIR/canary.ran" CANARY_ARGS="$BATS_TEST_TMPDIR/canary.args"

  MAIN_SHA="$(printf 'a%.0s' {1..40})"
  export MAIN_SHA RUN_ID=777 ATTEMPT=2 ART_ID=4242
  export RUNS_JSON="$BATS_TEST_TMPDIR/runs.json" ARTS_JSON="$BATS_TEST_TMPDIR/arts.json"
  export ART="$BATS_TEST_TMPDIR/artifact" ART_ZIP="$BATS_TEST_TMPDIR/artifact.zip"
  export MAIN_SEQ="$BATS_TEST_TMPDIR/main.seq" MAIN_CALLS="$BATS_TEST_TMPDIR/main.calls"
  make_artifact "$MAIN_SHA"
  runs_ok

  # gh stub: commits/main (optionally a sequence of heads), the runs listing,
  # a run's artifact listing, and an artifact's zip.
  cat > "$STUB_DIR/gh" <<'EOF'
#!/bin/bash
echo "$*" >> "$GH_LOG"
case "$1 $2" in
  "api repos/acme/arbitron/commits/main")
    if [ -f "$MAIN_SEQ" ]; then
      n=$(( $(cat "$MAIN_CALLS" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$MAIN_CALLS"
      sha="$(sed -n "${n}p" "$MAIN_SEQ")"; [ -n "$sha" ] || sha="$(tail -n1 "$MAIN_SEQ")"
    else sha="$MAIN_SHA"; fi
    echo "{\"sha\":\"$sha\"}" ;;
  "api repos/acme/arbitron/actions/workflows/build.yml/runs"*) cat "$RUNS_JSON" ;;
  "api repos/acme/arbitron/actions/runs/777/artifacts"*) cat "$ARTS_JSON" ;;
  "api repos/acme/arbitron/actions/artifacts/4242/zip") cat "$ART_ZIP" ;;
  *) echo "unexpected gh $*" >&2; exit 9 ;;
esac
EOF
  chmod +x "$STUB_DIR/gh"
  export PATH="$STUB_DIR:$PATH"
  # systemd-analyze verify sees only these fixture units, never the host's.
  export SYSTEMD_UNIT_PATH="$BATS_TEST_TMPDIR/sdunits"; mkdir -p "$SYSTEMD_UNIT_PATH"
  printf '[Unit]\nDescription=fixture\n[Service]\nExecStart=/bin/true\n' > "$SYSTEMD_UNIT_PATH/docker.service"
  for t in sysinit basic shutdown timers network-online; do
    printf '[Unit]\nDescription=fixture\n' > "$SYSTEMD_UNIT_PATH/$t.target"
  done
  "$SCRIPT" init >/dev/null
}

# fake_server [exe target] [listening inode] [argv0 argv1]: rebuild the fake
# /proc. Defaults: the current build's binary, owning the listener.
fake_server() {
  local p="$ARB_DEV_PROC" exe="${1:-$ARB_DEV_ROOT/builds/current/arbitron}" ino="${2:-55555}"
  local a0="${3:-/opt/arbitron/builds/current/arbitron}" a1="${4:-serve}"
  rm -rf "$p"; mkdir -p "$p/100/task/100" "$p/101/fd" "$p/101/net"
  echo "101 " > "$p/100/task/100/children"
  printf '%s\0%s\0--config\0/home/arbitron/.arbitron/config.yaml\0' "$a0" "$a1" > "$p/101/cmdline"
  ln -s "$exe" "$p/101/exe"
  ln -s 'socket:[55555]' "$p/101/fd/7"
  ln -s 'pipe:[123]' "$p/101/fd/1"
  mkdir -p "$p/self/ns" "$p/101/ns"
  ln -s 'net:[4026531840]' "$p/self/ns/net"; ln -s 'net:[4026531840]' "$p/101/ns/net"
  printf '%s\n' "$TCP_HDR" > "$p/101/net/tcp6"
  { printf '%s\n' "$TCP_HDR"; listen_line 00000000 "$ino"; } > "$p/101/net/tcp"
}
TCP_HDR='  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode'
# listen_line <hex address> <inode> [hex port]: one LISTEN row.
listen_line() {
  printf '   0: %s:%s %s:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 %s 1 0 100 0 0 10 0\n' \
    "$1" "${3:-2382}" "$(printf '0%.0s' $(seq ${#1}))" "$2"
}

active() { jq -r "$1" "$ARB_DEV_ROOT/builds/active.json"; }
build_hash() { sha256sum "$ARB_DEV_ROOT/builds/$1/BUILD.json" | cut -d' ' -f1; }

# stage_by_hand <source>: a build at main's commit that pull did not verify,
# current and recorded active as if it had been deployed.
stage_by_hand() {
  local d="$ARB_DEV_ROOT/builds/$MAIN_SHA"; mkdir -p "$d"
  printf '#!/bin/sh\necho old\n' > "$d/arbitron"; chmod +x "$d/arbitron"
  jq -n --arg sha "$MAIN_SHA" --arg src "$1" '{sha: $sha, source: $src, run_id: 777, run_attempt: 2}' > "$d/BUILD.json"
  ln -sfn "$MAIN_SHA" "$ARB_DEV_ROOT/builds/current"
  jq -n --arg sha "$MAIN_SHA" --arg b "$(build_hash "$MAIN_SHA")" '{sha: $sha, build: $b}' > "$ARB_DEV_ROOT/builds/active.json"
}

timer_env() {
  export ARB_DEV_SYSTEMD_DIR="${ARB_DEV_SYSTEMD_DIR:-$BATS_TEST_TMPDIR/units}" SYSTEMCTL_LOG="$BATS_TEST_TMPDIR/systemctl.log"
  printf '#!/bin/bash\necho "$*" >> "$SYSTEMCTL_LOG"\n' > "$STUB_DIR/systemctl"; chmod +x "$STUB_DIR/systemctl"
  export ARB_DEV_SYSTEMCTL="$STUB_DIR/systemctl"
  if command -v systemd-analyze >/dev/null; then
    export SDV_LOG="$BATS_TEST_TMPDIR/sdv.log"
    printf '#!/bin/bash\necho "$*" >> "$SDV_LOG"\nexec systemd-analyze "$@"\n' > "$STUB_DIR/sdwrap"; chmod +x "$STUB_DIR/sdwrap"
    export ARB_DEV_SYSTEMD_ANALYZE="$STUB_DIR/sdwrap"
  fi
}

# make_artifact <sha> [canary exit code] [canary body]: the files build.yml
# uploads (server, CLI, samples, canary set, BUILD.json, SHA256SUMS), zipped as
# the artifact API serves them, plus a matching listing.
make_artifact() {
  rm -rf "$ART"; mkdir -p "$ART" "$BATS_TEST_TMPDIR/src/samples/wf" "$BATS_TEST_TMPDIR/src/canary"
  printf '#!/bin/sh\necho arbitron\n' > "$ART/arbitron"; chmod +x "$ART/arbitron"
  printf '#!/bin/sh\necho arb\n' > "$ART/arb"; chmod +x "$ART/arb"
  echo '{}' > "$BATS_TEST_TMPDIR/src/samples/wf/workflow.json"
  tar -czf "$ART/samples.tar.gz" -C "$BATS_TEST_TMPDIR/src/samples" .
  local rc="${2:-0}" body="${3:-}"
  if [ -z "$body" ]; then
    body="echo '{\"pass\": $( [ "$rc" = 0 ] && echo true || echo false ), \"scenarios\": []}' > \"\$out\""
  fi
  cat > "$BATS_TEST_TMPDIR/src/canary/run.sh" <<EOF
#!/bin/bash
[ -n "\${CANARY_RAN:-}" ] && touch "\$CANARY_RAN"
[ -n "\${CANARY_ARGS:-}" ] && echo "\$*" > "\$CANARY_ARGS"
out=""; while [ \$# -gt 0 ]; do [ "\$1" = --out ] && out="\$2"; shift; done
$body
exit $rc
EOF
  chmod +x "$BATS_TEST_TMPDIR/src/canary/run.sh"
  tar -czf "$ART/canary.tar.gz" -C "$BATS_TEST_TMPDIR/src/canary" .
  jq -n --arg sha "$1" --argjson run "$RUN_ID" --argjson at "$ATTEMPT" \
    '{sha: $sha, run_id: $run, run_attempt: $at, os: "linux", arch: "amd64"}' > "$ART/BUILD.json"
  (cd "$ART" && sha256sum arbitron arb samples.tar.gz canary.tar.gz BUILD.json > SHA256SUMS)
  rezip
}

# rezip: zip $ART as it stands and list it under the run with a true digest.
rezip() {
  rm -f "$ART_ZIP"
  python3 -I - "$ART" "$ART_ZIP" <<'PY'
import os, sys, zipfile
src, dst = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(dst, "w") as z:
    for n in sorted(os.listdir(src)):
        z.write(os.path.join(src, n), n)
PY
  arts_ok
}

arts_ok() {
  jq -n --arg name "arbitron-linux-amd64-$MAIN_SHA-$ATTEMPT" --argjson id "$ART_ID" \
    --arg digest "sha256:$(sha256sum "$ART_ZIP" | cut -d' ' -f1)" \
    '{total_count: 1, artifacts: [{id: $id, name: $name, digest: $digest, expired: false}]}' > "$ARTS_JSON"
}

runs_ok() {
  jq -n --arg sha "$MAIN_SHA" --argjson id "$RUN_ID" --argjson at "$ATTEMPT" \
    '{workflow_runs: [{id: $id, run_attempt: $at, head_sha: $sha, head_branch: "main", event: "push",
    conclusion: "success", path: ".github/workflows/build.yml",
    repository: {full_name: "acme/arbitron"}, head_repository: {full_name: "acme/arbitron"}}]}' > "$RUNS_JSON"
}

downloads() { grep -c '/zip$' "$GH_LOG" || true; }

# refused <expected output fragment>: pull failed, nothing was activated.
refused() {
  [ "$status" -ne 0 ]
  [[ "$output" == *"$1"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/$MAIN_SHA" ]
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
}

@test "pull stages, deploys and canaries the newest main build" {
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  [ -x "$d/arbitron" ]
  [ -x "$d/arb" ]
  cmp -s "$d/arb" "$ART/arb"
  [ "$(stat -c '%a' "$d/arb")" = 755 ]
  [ -f "$d/samples/wf/workflow.json" ]
  [ "$(jq -r .source "$d/BUILD.json")" = "ci:acme/arbitron:run/777/attempt/2" ]
  [ "$(jq -r .artifact.id "$d/BUILD.json")" = 4242 ]
  [ "$(jq -r .artifact.digest "$d/BUILD.json")" = "sha256:$(sha256sum "$ART_ZIP" | cut -d' ' -f1)" ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$MAIN_SHA" ]
  [ "$(active .sha)" = "$MAIN_SHA" ]
  [ "$(active .build)" = "$(build_hash "$MAIN_SHA")" ]
  [ "$(active .artifact.id)" = 4242 ]
  [ "$(active .artifact.digest)" = "sha256:$(sha256sum "$ART_ZIP" | cut -d' ' -f1)" ]
  [ "$(jq -r .pass "$d/canary.json")" = true ]
  [ "$(jq -r .build "$d/canary.json")" = "$(build_hash "$MAIN_SHA")" ]
  [ ! -e "$d/canary-pending" ]
  [ "$(downloads)" -eq 1 ]
}

@test "pull stages the real build.yml artifact with byte-identical server and CLI" {
  repo="$BATS_TEST_DIRNAME/../.."
  MAIN_SHA="$(git -C "$repo" rev-parse HEAD)"
  runs_ok
  script="$(awk '
    $0 == "      - name: Build the server and CLI binaries, samples and canary set" { step = 1; next }
    step && $0 == "        run: |" { body = 1; next }
    body && /^      - name:/ { exit }
    body { sub(/^          /, ""); print }
  ' "$repo/.github/workflows/build.yml")"
  [ -n "$script" ]
  rm -rf "$ART"
  cd "$repo" || return 1
  run env RUNNER_TEMP="$BATS_TEST_TMPDIR" GITHUB_SHA="$MAIN_SHA" GITHUB_RUN_ID="$RUN_ID" GITHUB_RUN_ATTEMPT="$ATTEMPT" bash -c "$script"
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  rezip
  # Exercise fetching and staging without running the production canary against
  # a fake server: a moved main must leave the verified build staged, not active.
  printf '%s\n%s\n' "$MAIN_SHA" "$(printf 'd%.0s' {1..40})" > "$MAIN_SEQ"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
  [[ "$output" == *"moved"* ]]
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  for family in arbitron arb; do
    [ -x "$d/$family" ]
    cmp -s "$d/$family" "$ART/$family"
    [ "$(stat -c '%a' "$d/$family")" = 755 ]
  done
  jq -e --arg sha "$MAIN_SHA" '.sha == $sha and .run_id == 777 and .run_attempt == 2 and .artifact.id == 4242' "$d/BUILD.json" >/dev/null
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
  [ ! -s "$DOCKER_LOG" ]
  [ "$(downloads)" -eq 1 ]
}

@test "pull does nothing when main is deployed, verified and canaried" {
  "$SCRIPT" pull >/dev/null
  : > "$GH_LOG"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"up to date"* ]]
  [ "$(downloads)" -eq 0 ]
  ! grep -q "artifacts" "$GH_LOG"
}

@test "pull repairs an active CI cache whose arb is missing or non-executable" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  for broken in missing non-executable; do
    if [ "$broken" = missing ]; then rm "$d/arb"; else chmod 0644 "$d/arb"; fi
    : > "$GH_LOG"
    run "$SCRIPT" pull
    [ "$status" -eq 0 ] || { echo "$broken: $output"; return 1; }
    [[ "$output" != *"up to date"* ]]
    [ "$(downloads)" -eq 1 ]
    [ -x "$d/arb" ] && [ -x "$d/arbitron" ]
    cmp "$d/arb" "$ART/arb"
    [ "$(active .sha)" = "$MAIN_SHA" ]
    [ "$(active .build)" = "$(build_hash "$MAIN_SHA")" ]
    [ "$(jq -r .pass "$d/canary.json")" = true ]
  done
}

@test "a failed CI cache repair preserves activation and does not deploy" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  cp "$ARB_DEV_ROOT/builds/active.json" "$BATS_TEST_TMPDIR/active.before"
  cp "$d/arbitron" "$BATS_TEST_TMPDIR/server.before"
  rm "$d/arb"
  echo tampered >> "$ART/arb"; rezip
  : > "$DOCKER_LOG"
  : > "$GH_LOG"
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"checksum mismatch"* ]]
  [ "$(downloads)" -eq 1 ]
  cmp "$ARB_DEV_ROOT/builds/active.json" "$BATS_TEST_TMPDIR/active.before"
  cmp "$d/arbitron" "$BATS_TEST_TMPDIR/server.before"
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$MAIN_SHA" ]
  [ ! -e "$d/arb" ] && [ ! -e "$d.partial" ]
  [ ! -s "$DOCKER_LOG" ]
}

@test "pull waits when main has no successful build yet" {
  echo '{"workflow_runs": []}' > "$RUNS_JSON"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"not built yet"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
  [ "$(downloads)" -eq 0 ]
}

@test "pull refuses a run from another repository, event, branch, path or commit" {
  for patch in '.repository.full_name="evil/arbitron"' '.head_repository.full_name="evil/arbitron"' \
      '.event="pull_request"' '.head_branch="feature"' '.path=".github/workflows/other.yml"' \
      '.head_sha="bbbb"' '.conclusion="failure"'; do
    runs_ok; : > "$GH_LOG"
    jq "{workflow_runs: [.workflow_runs[0] | $patch]}" "$RUNS_JSON" > "$RUNS_JSON.new"
    mv "$RUNS_JSON.new" "$RUNS_JSON"
    run "$SCRIPT" pull
    [ "$status" -eq 0 ]
    [[ "$output" == *"not built yet"* ]]
    [ ! -e "$ARB_DEV_ROOT/builds/current" ]
    ! grep -q "artifacts" "$GH_LOG" || false
    [ "$(downloads)" -eq 0 ]
  done
}

@test "pull refuses when the run has no artifact, or two, under the attempt's name" {
  jq '.artifacts[0].name |= sub("-2$"; "-1")' "$ARTS_JSON" > "$ARTS_JSON.new"; mv "$ARTS_JSON.new" "$ARTS_JSON"
  run "$SCRIPT" pull
  refused "artifact"
  [ "$(downloads)" -eq 0 ]
  arts_ok
  jq '.artifacts += [.artifacts[0] | .id = 99]' "$ARTS_JSON" > "$ARTS_JSON.new"; mv "$ARTS_JSON.new" "$ARTS_JSON"
  run "$SCRIPT" pull
  refused "artifact"
  [ "$(downloads)" -eq 0 ]
}

@test "pull refuses an expired artifact or one without a sha256 digest" {
  jq '.artifacts[0].expired = true' "$ARTS_JSON" > "$ARTS_JSON.new"; mv "$ARTS_JSON.new" "$ARTS_JSON"
  run "$SCRIPT" pull
  refused "artifact"
  arts_ok
  jq '.artifacts[0].digest = null' "$ARTS_JSON" > "$ARTS_JSON.new"; mv "$ARTS_JSON.new" "$ARTS_JSON"
  run "$SCRIPT" pull
  refused "digest"
  [ "$(downloads)" -eq 0 ]
}

@test "pull refuses a zip whose digest does not match the listing" {
  jq --arg d "sha256:$(printf '0%.0s' {1..64})" '.artifacts[0].digest = $d' "$ARTS_JSON" > "$ARTS_JSON.new"
  mv "$ARTS_JSON.new" "$ARTS_JSON"
  run "$SCRIPT" pull
  refused "digest"
}

@test "pull refuses an artifact whose checksums do not match" {
  echo tampered >> "$ART/arbitron"; rezip
  run "$SCRIPT" pull
  refused "checksum"
}

@test "pull refuses a malformed checksum list" {
  base="$(cat "$ART/SHA256SUMS")"
  for bad in "$(grep -v BUILD.json <<<"$base")" \
             "$(grep -v '  arb$' <<<"$base")" \
             "$base"$'\n'"$(printf '0%.0s' {1..64})  extra" \
             "$(sed 's/  arbitron$/ *arbitron/' <<<"$base")" \
             "$(sed 's/  arbitron$/  .\/arbitron/' <<<"$base")" \
             "$(sed 's/  arb$/ *arb/' <<<"$base")" \
             "$base"$'\n'"$(grep arbitron\$ <<<"$base")" \
             "$base"$'\n'"$(grep '  arb$' <<<"$base")"; do
    printf '%s\n' "$bad" > "$ART/SHA256SUMS"; rezip
    run "$SCRIPT" pull
    refused "checksum"
  done
}

@test "pull refuses an artifact with files beyond the six it should hold" {
  echo x > "$ART/extra"; rezip
  run "$SCRIPT" pull
  refused "unexpected file"
}

@test "pull refuses an artifact without the arb CLI" {
  rm -f "$ART/arb"; rezip
  run "$SCRIPT" pull
  refused "unexpected file"
}

@test "pull refuses an artifact whose arb does not match its checksum" {
  echo tampered >> "$ART/arb"; rezip
  run "$SCRIPT" pull
  refused "checksum"
}

@test "pull refuses an artifact built from another commit, run or attempt" {
  for patch in '.sha = "cccccccccccccccccccccccccccccccccccccccc"' '.run_id = 778' '.run_attempt = 1'; do
    make_artifact "$MAIN_SHA"
    jq "$patch" "$ART/BUILD.json" > "$ART/BUILD.json.new"; mv "$ART/BUILD.json.new" "$ART/BUILD.json"
    (cd "$ART" && sha256sum arbitron arb samples.tar.gz canary.tar.gz BUILD.json > SHA256SUMS); rezip
    run "$SCRIPT" pull
    refused "artifact BUILD.json does not name commit"
  done
}

@test "pull skips while dev's maintenance flag exists" {
  touch "$ARB_DEV_ROOT/maintenance"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"maintenance"* ]]
  [ ! -s "$GH_LOG" ]
}

@test "pull does not activate a build once main has moved on" {
  printf '%s\n%s\n' "$MAIN_SHA" "$(printf 'd%.0s' {1..40})" > "$MAIN_SEQ"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"moved"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
  [ ! -s "$DOCKER_LOG" ]
}

@test "an unhealthy deploy is retried by the next pull without a new download" {
  rm "$BATS_TEST_TMPDIR/health"; export ARB_DEV_HEALTH_TIMEOUT=1
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"healthy"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/active.json" ]
  touch "$BATS_TEST_TMPDIR/health"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" != *"up to date"* ]]
  [ "$(active .sha)" = "$MAIN_SHA" ]
  [ "$(jq -r .pass "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = true ]
  [ "$(downloads)" -eq 1 ]
}

@test "a local build staged at main's commit is replaced by the CI build" {
  stage_by_hand "local:/somewhere"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  [ "$(jq -r .source "$d/BUILD.json")" = "ci:acme/arbitron:run/777/attempt/2" ]
  cmp -s "$d/arbitron" "$ART/arbitron"
  [ "$(active .build)" = "$(build_hash "$MAIN_SHA")" ]
  [ "$(downloads)" -eq 1 ]
}

@test "a CI build cached before artifact binding is fetched again" {
  for src in "ci:acme/arbitron:run/777" "ci:acme/arbitron:run/777/attempt/2"; do
    rm -rf "$ARB_DEV_ROOT/builds"; mkdir -p "$ARB_DEV_ROOT/builds"; : > "$GH_LOG"
    stage_by_hand "$src"
    run "$SCRIPT" pull
    [ "$status" -eq 0 ]
    [[ "$output" != *"up to date"* ]]
    [ "$(downloads)" -eq 1 ]
    [ "$(jq -r .artifact.id "$ARB_DEV_ROOT/builds/$MAIN_SHA/BUILD.json")" = 4242 ]
  done
}

@test "replacing an active build at the same commit invalidates its activation first" {
  stage_by_hand "local:/somewhere"
  printf '%s\n%s\n' "$MAIN_SHA" "$(printf 'd%.0s' {1..40})" > "$MAIN_SEQ"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"moved"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/active.json" ]
}

@test "a failed restart of the active build is retried by the next pull" {
  "$SCRIPT" pull >/dev/null
  echo c0ffee > "$DOCKER_PS_ID"   # the container is running: deploys restart it
  : > "$DOCKER_LOG"
  touch "$DOCKER_FAIL"
  run "$SCRIPT" deploy "$MAIN_SHA"
  [ "$status" -ne 0 ]
  [ ! -e "$ARB_DEV_ROOT/builds/active.json" ]
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" != *"up to date"* ]]
  [ "$(active .sha)" = "$MAIN_SHA" ]
  [ "$(downloads)" -eq 1 ]
  [ "$(grep -c ' restart arbitron' "$DOCKER_LOG")" -eq 2 ]   # the failed deploy and the retry
  ! grep -q ' up ' "$DOCKER_LOG"
}

@test "a failed compose lookup aborts the deploy before any restart and activates nothing" {
  "$SCRIPT" pull >/dev/null
  : > "$DOCKER_LOG"
  touch "$DOCKER_PS_FAIL"
  run "$SCRIPT" deploy "$MAIN_SHA"
  [ "$status" -ne 0 ]
  [[ "$output" == *"lookup"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/active.json" ]
  ! grep -qE ' (up|restart) ' "$DOCKER_LOG"
}

@test "canary refuses a build without a completed activation of those exact bytes" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  n1="$(ls "$d/canary" | wc -l)"
  rm "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" canary
  [ "$status" -ne 0 ]
  [[ "$output" == *"activation"* ]]
  jq -n --arg sha "$MAIN_SHA" '{sha: $sha, build: "0000"}' > "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" canary
  [ "$status" -ne 0 ]
  [[ "$output" == *"activation"* ]]
  [ "$(ls "$d/canary" | wc -l)" -eq "$n1" ]
}

@test "maintenance on waits for the lock, then blocks stage and deploy" {
  "$SCRIPT" pull >/dev/null
  flock "$ARB_DEV_ROOT/.arbdev.lock" sleep 5 &
  holder=$!
  sleep 0.5
  ARB_DEV_LOCK_WAIT=1 run "$SCRIPT" maintenance on
  kill "$holder" 2>/dev/null || true; wait "$holder" 2>/dev/null || true
  [ "$status" -ne 0 ]
  [ ! -e "$ARB_DEV_ROOT/maintenance" ]
  run "$SCRIPT" maintenance on
  [ "$status" -eq 0 ]
  [ -e "$ARB_DEV_ROOT/maintenance" ]
  : > "$DOCKER_LOG"
  run "$SCRIPT" deploy "$MAIN_SHA"
  [ "$status" -ne 0 ]
  [[ "$output" == *"maintenance"* ]]
  run "$SCRIPT" stage "$MAIN_SHA"
  [ "$status" -ne 0 ]
  [[ "$output" == *"maintenance"* ]]
  [ ! -s "$DOCKER_LOG" ]
  run "$SCRIPT" deploy --force-maintenance "$MAIN_SHA"
  [ "$status" -eq 0 ]
  [ -s "$DOCKER_LOG" ]
  run "$SCRIPT" maintenance off
  [ "$status" -eq 0 ]
  [ ! -e "$ARB_DEV_ROOT/maintenance" ]
}

@test "a canary interrupted after deploy runs on the next pull" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  n1="$(ls "$d/canary" | wc -l)"
  touch "$d/canary-pending"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [ "$(ls "$d/canary" | wc -l)" -eq $((n1 + 1)) ]
  [ ! -e "$d/canary-pending" ]
}

@test "a failing canary fails pull but keeps the deploy and records the result" {
  make_artifact "$MAIN_SHA" 1
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"canary failed"* ]]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$MAIN_SHA" ]
  [ "$(jq -r .pass "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = false ]
  grep -q "canary FAIL" "$ARB_DEV_ROOT/builds/deployed.log"
}

@test "a canary set that exits 0 without a report fails closed" {
  make_artifact "$MAIN_SHA" 0 ':'
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"canary failed"* ]]
  [ "$(jq -r .pass "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = false ]
  ! grep -q "canary pass" "$ARB_DEV_ROOT/builds/deployed.log"
}

@test "a canary report that is not JSON, lacks a boolean pass, or contradicts the exit fails closed" {
  for body in 'echo nope > "$out"' 'echo "{\"pass\": \"yes\"}" > "$out"' 'echo "{\"pass\": false}" > "$out"'; do
    rm -rf "$ARB_DEV_ROOT/builds"; mkdir -p "$ARB_DEV_ROOT/builds"
    make_artifact "$MAIN_SHA" 0 "$body"
    run "$SCRIPT" pull
    [ "$status" -ne 0 ]
    [[ "$output" == *"canary failed"* ]]
    [ "$(jq -r .pass "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = false ]
  done
}

@test "canary reruns the set against the current build and keeps every run" {
  "$SCRIPT" pull >/dev/null
  n1="$(ls "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary" | wc -l)"
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
  n2="$(ls "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary" | wc -l)"
  [ "$n2" -eq $((n1 + 2)) ]
}

@test "canary with no current build is an error" {
  run "$SCRIPT" canary
  [ "$status" -ne 0 ]
}

@test "a manual deploy waits on the lock a pull holds" {
  "$SCRIPT" pull >/dev/null
  : > "$DOCKER_LOG"
  flock "$ARB_DEV_ROOT/.arbdev.lock" sleep 5 &
  holder=$!
  sleep 0.5
  ARB_DEV_LOCK_WAIT=1 run "$SCRIPT" deploy "$MAIN_SHA"
  kill "$holder" 2>/dev/null || true; wait "$holder" 2>/dev/null || true
  [ "$status" -ne 0 ]
  [[ "$output" == *"lock"* ]]
  [ ! -s "$DOCKER_LOG" ]
}

@test "install-timer writes ordered, quoted units and enables both timers" {
  export ARB_DEV_SYSTEMD_DIR="$BATS_TEST_TMPDIR/units dir"
  export ARB_DEV_BASE_URL="http://127.0.0.1:9191" ARB_DEV_HEALTH_URL="http://127.0.0.1:9191/api/v1/health"
  timer_env
  run "$SCRIPT" install-timer
  [ "$status" -eq 0 ]
  u="$ARB_DEV_SYSTEMD_DIR"
  [ -x "$ARB_DEV_ROOT/tooling/arbdev.sh" ]
  [ -f "$ARB_DEV_ROOT/tooling/compose.yaml" ]
  for s in pull "canary --timer"; do
    f="$u/arbitron-dev-${s%% *}.service"
    gen="$ARB_DEV_ROOT/$(readlink "$ARB_DEV_ROOT/tooling")"
    grep -qx "ExecStart=\"$gen/arbdev.sh\" $s" "$f"   # bound to its own generation
    grep -qx "Requires=docker.service" "$f"
    grep -qx "After=docker.service network-online.target" "$f"
    grep -qx "Wants=network-online.target" "$f"
    grep -qx "User=$(id -un)" "$f"
    grep -qx "Environment=\"ARB_DEV_ROOT=$ARB_DEV_ROOT\"" "$f"
    grep -qx "Environment=\"ARB_DEV_BASE_URL=http://127.0.0.1:9191\"" "$f"
    grep -qx "Environment=\"ARB_DEV_HEALTH_URL=http://127.0.0.1:9191/api/v1/health\"" "$f"
  done
  grep -q "OnUnitActiveSec=" "$u/arbitron-dev-pull.timer"
  grep -q "OnCalendar=" "$u/arbitron-dev-canary.timer"
  grep -q "enable --now arbitron-dev-pull.timer arbitron-dev-canary.timer" "$SYSTEMCTL_LOG"
  if [ -n "${SDV_LOG:-}" ]; then grep -q "^verify " "$SDV_LOG"; fi
}

@test "install-timer quotes systemd specials in paths and values" {
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/r%oot x" ARB_DEV_BASE_URL='http://h/a"b\c'
  timer_env
  run "$SCRIPT" install-timer
  [ "$status" -eq 0 ]
  f="$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service"
  grep -qxF "Environment=\"ARB_DEV_ROOT=$BATS_TEST_TMPDIR/r%%oot x\"" "$f"
  grep -qxF "ExecStart=\"$BATS_TEST_TMPDIR/r%%oot x/$(readlink "$ARB_DEV_ROOT/tooling")/arbdev.sh\" pull" "$f"
  grep -qxF 'Environment="ARB_DEV_BASE_URL=http://h/a\"b\\c"' "$f"
}

@test "install-timer rejected by systemd-analyze keeps the installed tooling and units" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  t0="$(readlink "$ARB_DEV_ROOT/tooling")"
  echo "# installed" >> "$ARB_DEV_ROOT/tooling/arbdev.sh"
  cp -R "$ARB_DEV_SYSTEMD_DIR" "$BATS_TEST_TMPDIR/units.before"
  : > "$SYSTEMCTL_LOG"
  printf '#!/bin/bash\necho "bad unit" >&2\nexit 1\n' > "$STUB_DIR/sdverify"; chmod +x "$STUB_DIR/sdverify"
  export ARB_DEV_BASE_URL="http://changed:1" ARB_DEV_SYSTEMD_ANALYZE="$STUB_DIR/sdverify"
  run "$SCRIPT" install-timer
  [ "$status" -ne 0 ]
  [ "$(readlink "$ARB_DEV_ROOT/tooling")" = "$t0" ]
  tail -n1 "$ARB_DEV_ROOT/tooling/arbdev.sh" | grep -qx "# installed"
  diff -r "$BATS_TEST_TMPDIR/units.before" "$ARB_DEV_SYSTEMD_DIR"
  [ ! -s "$SYSTEMCTL_LOG" ]
  [ "$(ls "$ARB_DEV_ROOT/tooling.d" | wc -l)" -eq 1 ]
}

@test "install-timer on a fresh host with a rejecting systemd-analyze installs nothing" {
  timer_env
  printf '#!/bin/bash\nexit 1\n' > "$STUB_DIR/sdverify"; chmod +x "$STUB_DIR/sdverify"
  export ARB_DEV_SYSTEMD_ANALYZE="$STUB_DIR/sdverify"
  run "$SCRIPT" install-timer
  [ "$status" -ne 0 ]
  [ ! -e "$ARB_DEV_ROOT/tooling" ]
  [ ! -e "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service" ]
  [ ! -e "$SYSTEMCTL_LOG" ]
}

@test "install-timer: a failed unit write leaves every unit on a complete, existing generation" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  t0="$(readlink "$ARB_DEV_ROOT/tooling")"
  : > "$SYSTEMCTL_LOG"
  printf '#!/bin/bash\nexit 1\n' > "$STUB_DIR/sudo"; chmod +x "$STUB_DIR/sudo"
  chmod 555 "$ARB_DEV_SYSTEMD_DIR"
  run "$SCRIPT" install-timer
  chmod 755 "$ARB_DEV_SYSTEMD_DIR"
  [ "$status" -ne 0 ]
  [ "$(readlink "$ARB_DEV_ROOT/tooling")" = "$t0" ]
  [ ! -s "$SYSTEMCTL_LOG" ]
  for f in "$ARB_DEV_SYSTEMD_DIR"/*.service; do
    x="$(sed -n 's/^ExecStart="\(.*\)" .*/\1/p' "$f")"
    [ -x "$x" ]
    [ -f "$(dirname "$x")/compose.yaml" ]
  done
}

@test "install-timer: a failed daemon-reload keeps the shared tooling link on the old generation" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  t0="$(readlink "$ARB_DEV_ROOT/tooling")"
  printf '#!/bin/bash\necho "$*" >> "$SYSTEMCTL_LOG"\n[ "$1" = daemon-reload ] && exit 1\nexit 0\n' > "$STUB_DIR/systemctl"
  run "$SCRIPT" install-timer
  [ "$status" -ne 0 ]
  [ "$(readlink "$ARB_DEV_ROOT/tooling")" = "$t0" ]
  [ -x "$ARB_DEV_ROOT/$t0/arbdev.sh" ]
}

@test "install-timer: a failure after one unit was renamed leaves every unit on a complete generation" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  t0="$(readlink "$ARB_DEV_ROOT/tooling")"
  rm -f "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.timer"
  mkdir -p "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.timer/blocker"   # second unit cannot be replaced
  sleep 1
  run "$SCRIPT" install-timer
  [ "$status" -ne 0 ]
  new="$(sed -n 's/^ExecStart="\(.*\)\/arbdev.sh" .*/\1/p' "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service")"
  [ "$new" != "$ARB_DEV_ROOT/$t0" ]          # the first unit was published
  for f in "$ARB_DEV_SYSTEMD_DIR"/*.service; do
    x="$(sed -n 's/^ExecStart="\(.*\)" .*/\1/p' "$f")"
    [ -x "$x" ]; [ -f "$(dirname "$x")/compose.yaml" ]
  done
  [ "$(readlink "$ARB_DEV_ROOT/tooling")" = "$t0" ]
}

@test "install-timer never prunes a generation an invocation is still using" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  t0="$(readlink "$ARB_DEV_ROOT/tooling")"
  # An old-generation invocation holds its generation (as a timer run waiting on the lock would).
  ( exec 8<"$ARB_DEV_ROOT/$t0/.inuse"; flock -s 8; sleep 5 ) &
  holder=$!
  sleep 1
  run "$SCRIPT" install-timer
  [ "$status" -eq 0 ]
  [ -x "$ARB_DEV_ROOT/$t0/arbdev.sh" ]
  [ -f "$ARB_DEV_ROOT/$t0/compose.yaml" ]
  wait "$holder"
  run "$SCRIPT" install-timer          # released now: pruned
  [ "$status" -eq 0 ]
  [ ! -e "$ARB_DEV_ROOT/$t0" ]
}

@test "install-timer refuses to replace a plain (non-symlink) tooling directory" {
  timer_env
  u="$ARB_DEV_SYSTEMD_DIR"; mkdir -p "$u" "$ARB_DEV_ROOT/tooling"
  printf '#!/bin/bash\necho legacy\n' > "$ARB_DEV_ROOT/tooling/arbdev.sh"; chmod +x "$ARB_DEV_ROOT/tooling/arbdev.sh"
  echo "legacy: true" > "$ARB_DEV_ROOT/tooling/compose.yaml"
  printf '[Service]\nExecStart="%s/tooling/arbdev.sh" pull\n' "$ARB_DEV_ROOT" > "$u/arbitron-dev-pull.service"
  cp "$u/arbitron-dev-pull.service" "$BATS_TEST_TMPDIR/unit.before"
  : > "$SYSTEMCTL_LOG"
  run "$SCRIPT" install-timer
  [ "$status" -ne 0 ]
  [[ "$output" == *"by hand"* ]]
  [ -d "$ARB_DEV_ROOT/tooling" ] && [ ! -L "$ARB_DEV_ROOT/tooling" ]
  [ "$("$ARB_DEV_ROOT/tooling/arbdev.sh")" = legacy ]
  cmp "$u/arbitron-dev-pull.service" "$BATS_TEST_TMPDIR/unit.before"
  [ ! -s "$SYSTEMCTL_LOG" ]
}

@test "a failed reload still publishes units that name a complete new generation" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  t0="$(readlink "$ARB_DEV_ROOT/tooling")"
  printf '#!/bin/bash\necho "$*" >> "$SYSTEMCTL_LOG"\n[ "$1" = daemon-reload ] && exit 1\nexit 0\n' > "$STUB_DIR/systemctl"
  sleep 1
  run "$SCRIPT" install-timer
  [ "$status" -ne 0 ]
  x="$(sed -n 's/^ExecStart="\(.*\)" pull$/\1/p' "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service")"
  [ -n "$x" ]
  [[ "$x" == "$ARB_DEV_ROOT/tooling.d/"*"/arbdev.sh" ]]
  [ "$x" != "$ARB_DEV_ROOT/$t0/arbdev.sh" ]
  [ -x "$x" ] && [ -f "$(dirname "$x")/compose.yaml" ]
  [ "$(readlink "$ARB_DEV_ROOT/tooling")" = "$t0" ]
}

@test "install-timer never prunes a generation without an in-use marker (pre-lock installs)" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  mkdir -p "$ARB_DEV_ROOT/tooling.d/old-prelock"
  echo x > "$ARB_DEV_ROOT/tooling.d/old-prelock/compose.yaml"
  run "$SCRIPT" install-timer
  [ "$status" -eq 0 ]
  [ -f "$ARB_DEV_ROOT/tooling.d/old-prelock/compose.yaml" ]
}

@test "an invocation from a generation pruned under it refuses instead of running half-gone tooling" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  g="$ARB_DEV_ROOT/$(readlink "$ARB_DEV_ROOT/tooling")"
  rm "$g/compose.yaml"
  run "$g/arbdev.sh" status
  [ "$status" -ne 0 ]
  [[ "$output" == *"replaced"* ]]
}

@test "an invocation from a generation whose in-use marker is gone refuses" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  g="$ARB_DEV_ROOT/$(readlink "$ARB_DEV_ROOT/tooling")"
  rm "$g/.inuse"
  run "$g/arbdev.sh" status
  [ "$status" -ne 0 ]
  [[ "$output" == *"replaced"* ]]
}

@test "a canary refuses when the container now serves another root's builds" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  n1="$(ls "$d/canary" | wc -l)"
  STUB_MOUNT=/elsewhere/builds run "$SCRIPT" canary
  [ "$status" -ne 0 ]
  [[ "$output" == *"another root"* ]]
  [ "$(ls "$d/canary" | wc -l)" -eq "$n1" ]
}

@test "commands from another root wait on the shared container lock" {
  "$SCRIPT" pull >/dev/null
  : > "$DOCKER_LOG"
  flock "$ARB_DEV_CONTAINER_LOCK" sleep 5 &
  holder=$!
  sleep 0.5
  ARB_DEV_LOCK_WAIT=1 run "$SCRIPT" deploy "$MAIN_SHA"
  kill "$holder" 2>/dev/null || true; wait "$holder" 2>/dev/null || true
  [ "$status" -ne 0 ]
  [[ "$output" == *"lock"* ]]
  [ ! -s "$DOCKER_LOG" ]
}

@test "pull redeploys an active build whose container now serves another root" {
  "$SCRIPT" pull >/dev/null
  echo "$MAIN_SHA" > "$DOCKER_PS_ID"
  : > "$DOCKER_LOG"
  printf '%s\n%s\n%s\n' /elsewhere/builds /elsewhere/builds "$ARB_DEV_ROOT/builds" > "$BATS_TEST_TMPDIR/mounts"
  STUB_MOUNT="$BATS_TEST_TMPDIR/mounts" run "$SCRIPT" pull
  grep -q "up -d --force-recreate arbitron" "$DOCKER_LOG"
}

@test "the container lock path does not depend on the caller's environment" {
  unset ARB_DEV_CONTAINER_LOCK
  a="$(XDG_RUNTIME_DIR=/run/user/x HOME=/nowhere "$SCRIPT" lock-path)"
  b="$(env -u XDG_RUNTIME_DIR -u HOME "$SCRIPT" lock-path)"
  [ -n "$a" ] && [ "$a" = "$b" ]
  [[ "$a" == "$(getent passwd "$(id -u)" | cut -d: -f6)/"* ]]
}

@test "a timer command refuses while the two units name different generations" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  g="$ARB_DEV_ROOT/$(readlink "$ARB_DEV_ROOT/tooling")"
  sed -i 's|tooling.d/[^/]*/arbdev.sh|tooling.d/older/arbdev.sh|' "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-canary.service"
  : > "$DOCKER_LOG"
  run "$g/arbdev.sh" pull
  [ "$status" -eq 75 ]
  [[ "$output" == *"install-timer"* ]]
  [ ! -s "$DOCKER_LOG" ]
}

@test "the generation check runs under the lock the installer holds" {
  timer_env
  "$SCRIPT" install-timer >/dev/null
  g="$ARB_DEV_ROOT/$(readlink "$ARB_DEV_ROOT/tooling")"
  : > "$DOCKER_LOG"
  ( flock 9; sleep 2
    sed -i 's|tooling.d/[^/]*/arbdev.sh|tooling.d/newer/arbdev.sh|' "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-canary.service"
  ) 9> "$ARB_DEV_ROOT/.arbdev.lock" &
  holder=$!
  sleep 0.5
  run "$g/arbdev.sh" pull
  wait "$holder"
  [ "$status" -eq 75 ]
  [ ! -s "$DOCKER_LOG" ]
}

# --- Evidence for promote-prod.sh (docs/designs/2026-12-09-promote-prod.md) ---

reports() { ls "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary" 2>/dev/null | wc -l; }

@test "pull keeps the artifact's checksum list beside the build" {
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  cmp -s "$ARB_DEV_ROOT/builds/$MAIN_SHA/SHA256SUMS" "$ART/SHA256SUMS"
}

@test "each deploy starts a new activation and its canary reports carry it" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  a1="$(active .activation)"
  [[ "$a1" =~ ^[0-9a-f-]{36}$ ]]
  [ "$(jq -r .activation "$d/canary.json")" = "$a1" ]
  [ "$(jq -r .started_by "$d/canary.json")" = post-deploy ]
  # The same bytes deployed again are a new activation.
  "$SCRIPT" deploy "$MAIN_SHA" >/dev/null
  a2="$(active .activation)"
  [[ "$a2" =~ ^[0-9a-f-]{36}$ ]]
  [ "$a2" != "$a1" ]
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
  [ "$(jq -r .activation "$d/canary.json")" = "$a2" ]
  [ "$(jq -r .started_by "$d/canary.json")" = manual ]
}

@test "a failing canary report carries its activation and how it was started" {
  make_artifact "$MAIN_SHA" 0 ':'
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  [ "$(jq -r .pass "$d/canary.json")" = false ]
  [ "$(jq -r .activation "$d/canary.json")" = "$(active .activation)" ]
  [ "$(jq -r .started_by "$d/canary.json")" = post-deploy ]
}

@test "a pending canary rerun by the next pull is post-deploy" {
  "$SCRIPT" pull >/dev/null
  touch "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary-pending"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [ "$(jq -r .started_by "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = post-deploy ]
}

# timer_ctx <unit invocation id>: systemctl show reports the canary unit's
# current invocation.
timer_ctx() {
  export SHOW_LOG="$BATS_TEST_TMPDIR/show.log" UNIT_INV="$1"
  printf '#!/bin/bash\necho "$*" >> "$SHOW_LOG"\n[ "$*" = "show -p InvocationID --value arbitron-dev-canary.service" ] && echo "$UNIT_INV"\n' > "$STUB_DIR/sdshow"
  chmod +x "$STUB_DIR/sdshow"; export ARB_DEV_SYSTEMCTL_SHOW="$STUB_DIR/sdshow"
}

@test "a canary run by the timer's unit says timer" {
  "$SCRIPT" pull >/dev/null
  timer_ctx 0123abcd
  INVOCATION_ID=0123abcd TRIGGER_UNIT=arbitron-dev-canary.timer run "$SCRIPT" canary --timer
  [ "$status" -eq 0 ]
  [ "$(jq -r .started_by "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = timer ]
}

@test "canary --timer outside the timer's unit is refused and runs nothing" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  timer_ctx 0123abcd
  run "$SCRIPT" canary --timer
  refused_endpoint "timer"
  INVOCATION_ID=ffff0000 TRIGGER_UNIT=arbitron-dev-canary.timer run "$SCRIPT" canary --timer
  refused_endpoint "timer"
  # The service started by hand: its own invocation, but no timer trigger.
  INVOCATION_ID=0123abcd run "$SCRIPT" canary --timer
  refused_endpoint "timer"
  INVOCATION_ID=0123abcd TRIGGER_UNIT=other.timer run "$SCRIPT" canary --timer
  refused_endpoint "timer"
  timer_ctx ""
  INVOCATION_ID="" run "$SCRIPT" canary --timer
  refused_endpoint "timer"
}

@test "an unknown canary option is refused" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  run "$SCRIPT" canary --bogus
  refused_endpoint "usage"
}

@test "only the post-deploy run clears a pending canary" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  touch "$d/canary-pending"
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
  [ -e "$d/canary-pending" ]
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [ ! -e "$d/canary-pending" ]
  [ "$(jq -r .started_by "$d/canary.json")" = post-deploy ]
}

@test "a build deployed by older tooling is fetched and activated again before any canary" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  rm -f "$d/SHA256SUMS"
  jq 'del(.activation)' "$ARB_DEV_ROOT/builds/active.json" > "$BATS_TEST_TMPDIR/a" && mv "$BATS_TEST_TMPDIR/a" "$ARB_DEV_ROOT/builds/active.json"
  rm -f "$CANARY_RAN"; n="$(reports)"
  run "$SCRIPT" canary
  refused_endpoint "activation"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [ -f "$d/SHA256SUMS" ]
  [ "$(downloads)" -eq 2 ]
  [[ "$(active .activation)" =~ ^[0-9a-f-]{36}$ ]]
  [ "$(jq -r .activation "$d/canary.json")" = "$(active .activation)" ]
}

@test "a CI build whose kept checksum list does not match its binary is fetched again" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  sed -i 's/^[0-9a-f]\{64\}  arbitron$/'"$(printf '0%.0s' {1..64})"'  arbitron/' "$d/SHA256SUMS"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [ "$(downloads)" -eq 2 ]
  cmp -s "$d/SHA256SUMS" "$ART/SHA256SUMS"
}

@test "a canary refuses when the server is in another network namespace" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  ln -sfn 'net:[4026532999]' "$ARB_DEV_PROC/101/ns/net"
  run "$SCRIPT" canary
  refused_endpoint "namespace"
}

@test "a canary refuses when the server's listener does not serve IPv4 loopback" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  { printf '%s\n' "$TCP_HDR"; listen_line 0A00A8C0 55555; } > "$ARB_DEV_PROC/101/net/tcp"   # a LAN address only
  run "$SCRIPT" canary
  refused_endpoint "port 9090"
}

@test "a canary refuses an owned tcp6 listener beside a foreign tcp one" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  { printf '%s\n' "$TCP_HDR"; listen_line 0100007F 99999; } > "$ARB_DEV_PROC/101/net/tcp"
  { printf '%s\n' "$TCP_HDR"; listen_line 00000000000000000000000000000000 55555; } > "$ARB_DEV_PROC/101/net/tcp6"
  run "$SCRIPT" canary
  refused_endpoint "port 9090"
}

@test "a canary accepts the server's dual-stack tcp6 listener" {
  "$SCRIPT" pull >/dev/null
  printf '%s\n' "$TCP_HDR" > "$ARB_DEV_PROC/101/net/tcp"
  { printf '%s\n' "$TCP_HDR"; listen_line 00000000000000000000000000000000 55555; } > "$ARB_DEV_PROC/101/net/tcp6"
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
}

@test "a listener on a port whose hex reads as the same number is not dev's" {
  export ARB_DEV_PORT=8192 ARB_DEV_BASE_URL=http://127.0.0.1:8192
  "$SCRIPT" init >/dev/null
  "$SCRIPT" pull >/dev/null 2>&1 || true
  { printf '%s\n' "$TCP_HDR"; listen_line 00000000 55555 2000; listen_line 00000000 99999 2E03; } > "$ARB_DEV_PROC/101/net/tcp"
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
}

@test "a port that is not plain decimal is refused before anything runs" {
  for p in 021602 0x2382 70000 0 9090x; do
    ARB_DEV_PORT="$p" run "$SCRIPT" status
    [ "$status" -ne 0 ]
    [[ "$output" == *"ARB_DEV_PORT"* ]]
  done
}

@test "install-timer runs the canary timer as canary --timer" {
  timer_env
  run "$SCRIPT" install-timer
  [ "$status" -eq 0 ]
  grep -qE '^ExecStart=.*/arbdev\.sh" canary --timer$' "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-canary.service"
  grep -qE '^ExecStart=.*/arbdev\.sh" pull$' "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service"
}

@test "the canary set is pointed at dev's own port" {
  "$SCRIPT" pull >/dev/null
  [[ "$(cat "$CANARY_ARGS")" == *"--base-url http://127.0.0.1:9090 "* ]]
}

# refused_endpoint: the canary ran nothing and wrote no report.
refused_endpoint() {
  [ "$status" -ne 0 ]
  [[ "$output" == *"$1"* ]]
  [ ! -e "$CANARY_RAN" ]
  [ "$(reports)" -eq "$n" ]
}

@test "a canary refuses when a stand-in, not dev's server, holds dev's port" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  fake_server "" 99999
  run "$SCRIPT" canary
  refused_endpoint "port 9090"
}

@test "a canary refuses when the server runs another binary than the build" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  printf '#!/bin/sh\necho other\n' > "$BATS_TEST_TMPDIR/other"
  fake_server "$BATS_TEST_TMPDIR/other"
  run "$SCRIPT" canary
  refused_endpoint "binary"
}

@test "a canary refuses when the container runs no arbitron serve" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  fake_server "" "" /bin/sh -c
  run "$SCRIPT" canary
  refused_endpoint "arbitron serve"
  rm -rf "$ARB_DEV_PROC/101"; echo "" > "$ARB_DEV_PROC/100/task/100/children"
  run "$SCRIPT" canary
  refused_endpoint "arbitron serve"
}

@test "a canary refuses a base URL other than dev's own port" {
  "$SCRIPT" pull >/dev/null; rm -f "$CANARY_RAN"; n="$(reports)"
  ARB_DEV_BASE_URL="http://127.0.0.1:9191" run "$SCRIPT" canary
  refused_endpoint "base URL"
}

@test "pull refuses a config without the hold flag before touching the active build" {
  "$SCRIPT" pull >/dev/null
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  rm -f "$d/SHA256SUMS"                  # deployed by older tooling
  sed -i '/holdflagpath/d' "$ARB_DEV_ROOT/home/.arbitron/config.yaml"
  cp "$ARB_DEV_ROOT/builds/active.json" "$BATS_TEST_TMPDIR/active.before"
  n="$(reports)"
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"holdflagpath"* ]]
  cmp -s "$ARB_DEV_ROOT/builds/active.json" "$BATS_TEST_TMPDIR/active.before"
  [ "$(reports)" -eq "$n" ]
  [ "$(downloads)" -eq 1 ]
}
