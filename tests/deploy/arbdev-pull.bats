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
  printf '#!/bin/bash\necho "$*" >> "$DOCKER_LOG"\nexit 0\n' > "$STUB_DIR/docker"
  chmod +x "$STUB_DIR/docker"
  export ARB_DEV_DOCKER="$STUB_DIR/docker"
  touch "$BATS_TEST_TMPDIR/health"
  export ARB_DEV_HEALTH_URL="file://$BATS_TEST_TMPDIR/health"
  export ARB_DEV_REPO="$BATS_TEST_TMPDIR/norepo"   # pull needs no checkout

  MAIN_SHA="$(printf 'a%.0s' {1..40})"
  export MAIN_SHA RUN_ID=777
  export RUNS_JSON="$BATS_TEST_TMPDIR/runs.json" ART="$BATS_TEST_TMPDIR/artifact"
  make_artifact "$MAIN_SHA"
  runs_ok

  # gh stub: commits/main, the runs listing, and run download.
  cat > "$STUB_DIR/gh" <<'EOF'
#!/bin/bash
echo "$*" >> "$GH_LOG"
case "$1 $2" in
  "api repos/acme/arbitron/commits/main") echo "{\"sha\":\"$MAIN_SHA\"}" ;;
  "api repos/acme/arbitron/actions/workflows/build.yml/runs"*) cat "$RUNS_JSON" ;;
  "run download")
    while [ $# -gt 0 ]; do [ "$1" = -D ] && dest="$2"; shift; done
    mkdir -p "$dest"; cp -R "$ART/." "$dest/" ;;
  *) echo "unexpected gh $*" >&2; exit 9 ;;
esac
EOF
  chmod +x "$STUB_DIR/gh"
  export PATH="$STUB_DIR:$PATH"
  "$SCRIPT" init >/dev/null
}

# make_artifact <sha> [canary exit code]: a CI artifact as build.yml uploads it.
make_artifact() {
  rm -rf "$ART"; mkdir -p "$ART" "$BATS_TEST_TMPDIR/src/samples/wf" "$BATS_TEST_TMPDIR/src/canary"
  printf '#!/bin/sh\necho arbitron\n' > "$ART/arbitron"; chmod +x "$ART/arbitron"
  echo '{}' > "$BATS_TEST_TMPDIR/src/samples/wf/workflow.json"
  tar -czf "$ART/samples.tar.gz" -C "$BATS_TEST_TMPDIR/src/samples" .
  cat > "$BATS_TEST_TMPDIR/src/canary/run.sh" <<EOF
#!/bin/bash
out=""; while [ \$# -gt 0 ]; do [ "\$1" = --out ] && out="\$2"; shift; done
echo '{"pass": $( [ "${2:-0}" = 0 ] && echo true || echo false ), "scenarios": []}' > "\$out"
exit ${2:-0}
EOF
  chmod +x "$BATS_TEST_TMPDIR/src/canary/run.sh"
  tar -czf "$ART/canary.tar.gz" -C "$BATS_TEST_TMPDIR/src/canary" .
  jq -n --arg sha "$1" '{sha: $sha, run_id: 777}' > "$ART/BUILD.json"
  (cd "$ART" && sha256sum arbitron samples.tar.gz canary.tar.gz BUILD.json > SHA256SUMS)
}

runs_ok() {
  jq -n --arg sha "$MAIN_SHA" '{workflow_runs: [{id: 777, head_sha: $sha, head_branch: "main", event: "push",
    conclusion: "success", path: ".github/workflows/build.yml",
    repository: {full_name: "acme/arbitron"}, head_repository: {full_name: "acme/arbitron"}}]}' > "$RUNS_JSON"
}

@test "pull stages, deploys and canaries the newest main build" {
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  d="$ARB_DEV_ROOT/builds/$MAIN_SHA"
  [ -x "$d/arbitron" ]
  [ -f "$d/samples/wf/workflow.json" ]
  [ "$(jq -r .source "$d/BUILD.json")" = "ci:acme/arbitron:run/777" ]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$MAIN_SHA" ]
  [ "$(jq -r .pass "$d/canary.json")" = true ]
  ls "$d"/canary/*.json >/dev/null
}

@test "pull does nothing when the current build is main" {
  "$SCRIPT" pull >/dev/null
  : > "$GH_LOG"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"up to date"* ]]
  ! grep -q "run download" "$GH_LOG"
}

@test "pull waits when main has no successful build yet" {
  echo '{"workflow_runs": []}' > "$RUNS_JSON"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"not built yet"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
}

@test "pull refuses a run from another repository, event or branch" {
  for patch in '.head_repository.full_name="evil/arbitron"' '.event="pull_request"' '.head_branch="feature"' '.path=".github/workflows/other.yml"' '.head_sha="bbbb"'; do
    jq --arg sha "$MAIN_SHA" "{workflow_runs: [.workflow_runs[0] | $patch]}" <(runs_ok; cat "$RUNS_JSON") > "$RUNS_JSON.new"
    mv "$RUNS_JSON.new" "$RUNS_JSON"
    run "$SCRIPT" pull
    [ "$status" -ne 0 ] || [[ "$output" == *"not built yet"* ]]
    [ ! -e "$ARB_DEV_ROOT/builds/current" ]
    runs_ok
  done
}

@test "pull refuses an artifact whose checksums do not match" {
  echo tampered >> "$ART/arbitron"
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"checksum"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/$MAIN_SHA" ]
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
}

@test "pull refuses an artifact built from another commit" {
  make_artifact "$(printf 'c%.0s' {1..40})"
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"commit"* ]]
  [ ! -e "$ARB_DEV_ROOT/builds/current" ]
}

@test "pull skips while dev's maintenance flag exists" {
  touch "$ARB_DEV_ROOT/maintenance"
  run "$SCRIPT" pull
  [ "$status" -eq 0 ]
  [[ "$output" == *"maintenance"* ]]
  [ ! -s "$GH_LOG" ]
}

@test "a failing canary fails pull but keeps the deploy and records the result" {
  make_artifact "$MAIN_SHA" 1
  run "$SCRIPT" pull
  [ "$status" -ne 0 ]
  [[ "$output" == *"canary"* ]]
  [ "$(readlink "$ARB_DEV_ROOT/builds/current")" = "$MAIN_SHA" ]
  [ "$(jq -r .pass "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary.json")" = false ]
}

@test "canary reruns the set against the current build and keeps every run" {
  "$SCRIPT" pull >/dev/null
  n1="$(ls "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary" | wc -l)"
  sleep 1
  run "$SCRIPT" canary
  [ "$status" -eq 0 ]
  n2="$(ls "$ARB_DEV_ROOT/builds/$MAIN_SHA/canary" | wc -l)"
  [ "$n2" -eq $((n1 + 1)) ]
}

@test "canary with no current build is an error" {
  run "$SCRIPT" canary
  [ "$status" -ne 0 ]
}

@test "install-timer installs the tooling and enables both timers" {
  export ARB_DEV_SYSTEMD_DIR="$BATS_TEST_TMPDIR/units" SYSTEMCTL_LOG="$BATS_TEST_TMPDIR/systemctl.log"
  printf '#!/bin/bash\necho "$*" >> "$SYSTEMCTL_LOG"\n' > "$STUB_DIR/systemctl"; chmod +x "$STUB_DIR/systemctl"
  export ARB_DEV_SYSTEMCTL="$STUB_DIR/systemctl"
  run "$SCRIPT" install-timer
  [ "$status" -eq 0 ]
  [ -x "$ARB_DEV_ROOT/tooling/arbdev.sh" ]
  [ -f "$ARB_DEV_ROOT/tooling/compose.yaml" ]
  grep -q "ExecStart=$ARB_DEV_ROOT/tooling/arbdev.sh pull" "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service"
  grep -q "ExecStart=$ARB_DEV_ROOT/tooling/arbdev.sh canary" "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-canary.service"
  grep -q "User=$(id -un)" "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.service"
  grep -q "OnUnitActiveSec=" "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-pull.timer"
  grep -q "OnCalendar=" "$ARB_DEV_SYSTEMD_DIR/arbitron-dev-canary.timer"
  grep -q "enable --now arbitron-dev-pull.timer arbitron-dev-canary.timer" "$SYSTEMCTL_LOG"
}
