#!/usr/bin/env bats
# Tests for `arbdev.sh rehearse`: a promotion dry run against dev, run under
# dev's root lock and the container lock, behind its own maintenance marker.
# Docker, /proc and promote-prod.sh are stubbed.

setup() {
  SCRIPT="$BATS_TEST_DIRNAME/../../deploy/dev/arbdev.sh"
  export ARB_DEV_ROOT="$BATS_TEST_TMPDIR/root"
  export ARB_DEV_HEALTH_TIMEOUT=2
  STUB_DIR="$BATS_TEST_TMPDIR/stub"; mkdir -p "$STUB_DIR"
  export DOCKER_LOG="$BATS_TEST_TMPDIR/docker.log" DOCKER_PS_ID="$BATS_TEST_TMPDIR/docker.psid"
  cat > "$STUB_DIR/docker" <<'STUB'
#!/bin/bash
echo "$*" >> "$DOCKER_LOG"
case "$*" in *State.Pid*) echo "${STUB_PID:-100}"; exit 0 ;; esac
case "$*" in inspect*) echo "$ARB_DEV_ROOT/builds"; exit 0 ;; esac
case " $* " in *" ps -q "*) [ -e "$DOCKER_PS_ID" ] && cat "$DOCKER_PS_ID" ;; esac
exit 0
STUB
  chmod +x "$STUB_DIR/docker"
  export ARB_DEV_DOCKER="$STUB_DIR/docker"
  export ARB_DEV_CONTAINER_LOCK="$BATS_TEST_TMPDIR/container.lock"
  touch "$BATS_TEST_TMPDIR/health"
  export ARB_DEV_HEALTH_URL="file://$BATS_TEST_TMPDIR/health"
  export ARB_DEV_REPO="$BATS_TEST_TMPDIR/norepo"
  export ARB_DEV_PROC="$BATS_TEST_TMPDIR/proc"
  export PATH="$STUB_DIR:$PATH"
  "$SCRIPT" init >/dev/null

  # The current build, active and serving.
  SHA="$(printf 'b%.0s' {1..40})"
  d="$ARB_DEV_ROOT/builds/$SHA"; mkdir -p "$d"
  printf '#!/bin/sh\necho dev\n' > "$d/arbitron"; chmod +x "$d/arbitron"
  echo '{"source":"ci"}' > "$d/BUILD.json"
  ln -sfn "$SHA" "$ARB_DEV_ROOT/builds/current"
  ACT=11111111-2222-3333-4444-555555555555
  jq -n --arg sha "$SHA" --arg b "$(sha256sum < "$d/BUILD.json" | cut -d' ' -f1)" --arg a "$ACT" \
    '{sha: $sha, build: $b, activation: $a}' > "$ARB_DEV_ROOT/builds/active.json"
  DIGEST="$(sha256sum < "$d/arbitron" | cut -d' ' -f1)"
  APPROVE="$(printf 'c%.0s' {1..64})"
  echo abc123 > "$DOCKER_PS_ID"
  fake_server "$d/arbitron"
  M="$ARB_DEV_ROOT/maintenance"
  FLAG="$ARB_DEV_ROOT/home/.arbitron/server-hold"

  # The stub dry run records its arguments, its environment, whether it could
  # take either lock and whether the marker was there; then it does what the
  # test asks (PROMOTE_DO: a shell snippet) and exits PROMOTE_RC.
  export PROMOTE_REC="$BATS_TEST_TMPDIR/promote.rec"
  cat > "$STUB_DIR/promote" <<'STUB'
#!/bin/bash
{
  echo "args: $*"
  echo "env: ARB_DEV_ROOT=$ARB_DEV_ROOT PORT=$PORT HOLD_FLAG=$HOLD_FLAG"
  if flock -n "$ARB_DEV_ROOT/.arbdev.lock" true; then echo "root lock: free"; else echo "root lock: held"; fi
  if flock -n "$ARB_DEV_CONTAINER_LOCK" true; then echo "container lock: free"; else echo "container lock: held"; fi
  echo "marker: $(cat "$ARB_DEV_ROOT/maintenance" 2>/dev/null)"
} >> "$PROMOTE_REC"
eval "${PROMOTE_DO:-}"
exit "${PROMOTE_RC:-0}"
STUB
  chmod +x "$STUB_DIR/promote"
  export ARB_DEV_PROMOTE="$STUB_DIR/promote"
}

# fake_server <exe>: the container's init (100) has one `arbitron serve` (101)
# running <exe>.
fake_server() {
  local p="$ARB_DEV_PROC"
  rm -rf "$p"; mkdir -p "$p/100/task/100" "$p/101"
  echo "101 " > "$p/100/task/100/children"
  printf '/opt/arbitron/builds/current/arbitron\0serve\0' > "$p/101/cmdline"
  ln -s "$1" "$p/101/exe"
}

@test "rehearse refuses when a dev marker exists" {
  printf 'held by hand\n' > "$M"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"maintenance exists: dev is already held"* ]]
  [ "$(cat "$M")" = "held by hand" ]
  [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses a malformed approval or a missing one, touching nothing" {
  run "$SCRIPT" rehearse --approve ABC
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
  run "$SCRIPT" rehearse
  [ "$status" -ne 0 ]; [[ "$output" == *"usage"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse refuses unless the current build is the active one" {
  rm "$ARB_DEV_ROOT/builds/active.json"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"not the active build"* ]]
  [ ! -e "$M" ]; [ ! -e "$PROMOTE_REC" ]
}

@test "rehearse holds the dev lock and the container lock while the dry run runs" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  grep -qx "root lock: held" "$PROMOTE_REC"
  grep -qx "container lock: held" "$PROMOTE_REC"
}

@test "the dry run gets the rehearsal id, the approval, dev's root, port and flag, and runs in the foreground" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  marker="$(sed -n 's/^marker: //p' "$PROMOTE_REC")"
  id="$(jq -r .rehearsal <<< "$marker")"
  [[ "$id" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]
  grep -qx "args: dry-run --target dev --rehearsal $id --approve $APPROVE --foreground" "$PROMOTE_REC"
  grep -qx "env: ARB_DEV_ROOT=$ARB_DEV_ROOT PORT=9090 HOLD_FLAG=/home/arbitron/.arbitron/server-hold" "$PROMOTE_REC"
}

@test "the marker names the rehearsal, the build, its digest, the activation and the wrapper" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]
  marker="$(sed -n 's/^marker: //p' "$PROMOTE_REC")"
  jq -e --arg sha "$SHA" --arg dg "$DIGEST" --arg a "$ACT" \
    '.sha == $sha and .digest == $dg and .activation == $a and (.wrapper_pid | type == "number")
     and (.started_at | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}Z$"))' <<< "$marker"
}

@test "a passing dry run clears the marker" {
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -eq 0 ]; [ ! -e "$M" ]
}

@test "a failure leaving the container stopped keeps the marker, so pull does nothing" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"--recover"* ]]
  [ -e "$M" ]
  run "$SCRIPT" pull
  [[ "$output" == *"maintenance exists; skipping"* ]]
}

@test "a failure leaving the server flag keeps the marker" {
  PROMOTE_RC=3 PROMOTE_DO='printf x > "$ARB_DEV_ROOT/home/.arbitron/server-hold"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
}

@test "a failure leaving another build serving, or another build current, keeps the marker" {
  o="$BATS_TEST_TMPDIR/other"; printf 'other\n' > "$o"
  PROMOTE_RC=3 PROMOTE_DO="ln -sfn '$o' '$ARB_DEV_PROC/101/exe'" run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
  rm -f "$M"; fake_server "$ARB_DEV_ROOT/builds/$SHA/arbitron"
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$ARB_DEV_ROOT/builds/active.json"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [ -e "$M" ]
}

@test "a failure with the expected build serving and no flag clears the marker, and still fails" {
  PROMOTE_RC=3 run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"failed"* ]]
  [ ! -e "$M" ]
  [ -e "$PROMOTE_REC" ]
}

@test "a marker replaced during the dry run is left alone" {
  PROMOTE_DO='printf "{\"rehearsal\":\"someone-else\"}" > "$ARB_DEV_ROOT/maintenance"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"no longer"* ]]
  [ "$(jq -r .rehearsal "$M")" = someone-else ]
}

@test "maintenance off will not clear a rehearsal's marker" {
  PROMOTE_RC=3 PROMOTE_DO='rm -f "$DOCKER_PS_ID"' run "$SCRIPT" rehearse --approve "$APPROVE"
  [ -e "$M" ]
  run "$SCRIPT" maintenance off
  [ "$status" -ne 0 ]; [[ "$output" == *"--recover"* ]]
  [ -e "$M" ]
}

@test "a marker that appears just before ours is linked in is not replaced" {
  # mktemp (the step before the link) lets another holder in.
  printf '#!/bin/bash\nprintf "raced\\n" > "$ARB_DEV_ROOT/maintenance"\nexec /usr/bin/mktemp "$@"\n' > "$BATS_TEST_TMPDIR/stub/mktemp"
  chmod +x "$BATS_TEST_TMPDIR/stub/mktemp"
  run "$SCRIPT" rehearse --approve "$APPROVE"
  [ "$status" -ne 0 ]; [[ "$output" == *"appeared"* ]]
  [ "$(cat "$M")" = raced ]
  [ ! -e "$PROMOTE_REC" ]
  [ -z "$(ls -A "$ARB_DEV_ROOT" | grep '^\.maintenance\.')" ]
}
