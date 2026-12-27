# Tests for scripts/ci/claude-cli-check.sh. The real claude CLI is never used:
# every case runs the script against a stub, or with no claude at all.

load helpers

VALIDATE="plugin validate --json tests/ci/fixtures/minimal-plugin"
REPORT='{"success": true, "provides": {"skills": ["ci-fixture:hello"]}}'

setup() {
  arb_setup
}

prepare() {
  REPO="$(cd "$BATS_TEST_DIRNAME/../.." && pwd)"
  PIN="$(sed -n 's/^ARG CLAUDE_CODE_VERSION=//p' "$REPO/deploy/dev/Dockerfile")"
  isolate_path
  export HOME="$T/caller-home"
  mkdir -p "$HOME"
  : > "$HOME/marker"
  unset EXPECT_CLI_PREFIX
  cd "$REPO" || return
  # shellcheck disable=SC2016
  stub timeout 'shift; exec "$@"'
}

# home_guard: the opening lines of every claude stub. The caller's home is
# written into the text, because the isolated environment carries none of the
# caller's variables.
home_guard() {
  cat <<GUARD
[ -n "\${HOME:-}" ] && [ -d "\$HOME" ] || exit 3
[ -z "\$(ls -A "\$HOME")" ] || exit 3
[ "\$HOME" != "$T/caller-home" ] || exit 3
printf 'home-ok %s\n' "\$1" >> "$T/homes.log"
GUARD
}

# claude_stub <version> [<plugin validate body>]
claude_stub() {
  local body="echo '$REPORT'"
  stub claude "$(home_guard)
case \"\$1\" in
  --version) echo '$1 (Claude Code)' ;;
  plugin) ${2:-$body} ;;
  *) exit 2 ;;
esac"
}

# clean_env_stub: the root test's stub, which also refuses any ANTHROPIC_ or
# CLAUDE_ variable.
clean_env_stub() {
  stub claude "$(home_guard)
if env | grep -qE '^(ANTHROPIC_|CLAUDE_)'; then exit 3; fi
case \"\$1\" in
  --version) echo '$PIN (Claude Code)' ;;
  plugin) echo '$REPORT' ;;
  *) exit 2 ;;
esac"
}

check() { run sh "$REPO/scripts/ci/claude-cli-check.sh"; }

@test "a pinned claude that validates the fixture passes with credentials stripped" {
  prepare
  clean_env_stub
  export ANTHROPIC_API_KEY=x
  export CLAUDE_CODE_OAUTH_TOKEN=x
  run sh "$REPO/scripts/ci/claude-cli-check.sh"
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "claude-cli-check: ok $PIN" ]
  calls claude | grep -qxF "$VALIDATE"
  [ "$(cat "$T/homes.log")" = "$(printf 'home-ok --version\nhome-ok plugin')" ]
  [ -e "$T/caller-home/marker" ]
  calls timeout | grep -qxF "120 claude $VALIDATE"
}

@test "claude missing names the pinned version" {
  prepare
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"$PIN"* ]]
}

@test "a claude of another version fails naming both versions" {
  prepare
  claude_stub 0.0.0
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"$PIN"* ]]
  [[ "$output" == *"0.0.0"* ]]
}

@test "a failing plugin validate fails the check" {
  prepare
  claude_stub "$PIN" "echo '$REPORT'; exit 1"
  check
  [ "$status" -ne 0 ]
  calls claude | grep -qxF "$VALIDATE"
}

@test "a wrong skill inventory fails the check" {
  prepare
  claude_stub "$PIN" "echo '{\"success\": true, \"provides\": {\"skills\": []}}'"
  check
  [ "$status" -ne 0 ]
  calls claude | grep -qxF "$VALIDATE"
}

@test "output that is not JSON fails the check" {
  prepare
  claude_stub "$PIN" "echo 'not json'"
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"not json"* ]]
}

@test "a validator that times out fails the check" {
  prepare
  claude_stub "$PIN"
  # The version probe runs without timeout, so only the validator is affected.
  stub timeout 'exit 124'
  check
  [ "$status" -ne 0 ]
  calls timeout | grep -qxF "120 claude $VALIDATE"
  ! calls claude | grep -q 'plugin validate'
}

@test "a claude outside the expected prefix fails naming both paths" {
  prepare
  clean_env_stub
  export EXPECT_CLI_PREFIX="$T/job-cli"
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"$T/job-cli/bin/claude"* ]]
  [[ "$output" == *"$T/stubs/claude"* ]]
  [ -z "$(calls claude)" ]
}

@test "a claude inside the expected prefix passes" {
  prepare
  clean_env_stub
  mkdir -p "$T/job-cli/bin"
  cp "$T/stubs/claude" "$T/job-cli/bin/claude"
  export PATH="$T/job-cli/bin:$PATH"
  export EXPECT_CLI_PREFIX="$T/job-cli"
  check
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "claude-cli-check: ok $PIN" ]
}

# pinned_repo <Dockerfile line>...: leave the caller in a directory whose
# deploy/dev/Dockerfile holds exactly these lines. With no line, there is no
# Dockerfile.
pinned_repo() {
  mkdir -p "$T/repo/deploy/dev"
  [ "$#" -eq 0 ] || printf '%s\n' "$@" > "$T/repo/deploy/dev/Dockerfile"
  cd "$T/repo" || return
}

# rejects_pin <Dockerfile line>...: the check fails naming the file, before it
# runs any claude.
rejects_pin() {
  pinned_repo "$@"
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"deploy/dev/Dockerfile"* ]]
  [ -z "$(calls claude)" ]
}

@test "a missing Dockerfile fails naming the file" {
  prepare
  clean_env_stub
  rejects_pin
}

@test "a Dockerfile without the pin fails naming the file" {
  prepare
  clean_env_stub
  rejects_pin "FROM scratch"
}

@test "a pin that is not one semver fails naming the file" {
  prepare
  clean_env_stub
  local v
  for v in "" latest 2.1 "$PIN " "$PIN"$'\r' "\"$PIN\"" \
    01.2.3 1.02.3 1.2.03 1.2.3-01 1.2.3-rc.01 1.2.3-a..b 1.2.3- 1.2.3+ 1.2.3+foo..bar; do
    rejects_pin "ARG CLAUDE_CODE_VERSION=$v"
  done
}

@test "a second pin line fails naming the file, even an empty one" {
  prepare
  clean_env_stub
  local first="ARG CLAUDE_CODE_VERSION=$PIN"
  rejects_pin "$first" "$first"
  rejects_pin "ARG CLAUDE_CODE_VERSION=" "$first"
  rejects_pin "$first" "ARG CLAUDE_CODE_VERSION="
}

@test "a pin with prerelease and build parts is accepted" {
  prepare
  claude_stub 9.8.7-rc.1+build.5
  pinned_repo "ARG CLAUDE_CODE_VERSION=9.8.7-rc.1+build.5"
  check
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "claude-cli-check: ok 9.8.7-rc.1+build.5" ]
}

@test "a failing version probe fails the check before validating" {
  prepare
  stub claude "echo '$PIN (Claude Code)'; exit 1"
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"--version failed"* ]]
  ! calls claude | grep -q 'plugin validate'
}

@test "a version probe that prints nothing fails the check" {
  prepare
  stub claude ':'
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"$PIN"* ]]
  ! calls claude | grep -q 'plugin validate'
}

@test "a report other than the expected one fails and is quoted" {
  prepare
  local body
  for body in \
    '' \
    '{"success": false, "provides": {"skills": ["ci-fixture:hello"]}}' \
    '{"success": "true", "provides": {"skills": ["ci-fixture:hello"]}}' \
    '{"success": true}' \
    '{"success": true, "provides": {"skills": ["ci-fixture:hello", "x:y"]}}' \
    "[$REPORT]" \
    "$REPORT $REPORT" \
    "$REPORT trailing"; do
    claude_stub "$PIN" "printf '%s\\n' '$body'"
    check
    [ "$status" -ne 0 ]
    [[ "$output" == *"unexpected plugin validate report: $body"* ]]
  done
}

@test "a missing jq fails the check" {
  prepare
  claude_stub "$PIN"
  rm "$T/bin/jq"
  check
  [ "$status" -ne 0 ]
  [[ "$output" != *"claude-cli-check: ok"* ]]
}

@test "a failing mktemp fails the check before running claude" {
  prepare
  clean_env_stub
  stub mktemp 'exit 1'
  check
  [ "$status" -ne 0 ]
  [ -z "$(calls claude)" ]
}

@test "the temporary homes are removed on success and on failure" {
  prepare
  export TMPDIR="$T/tmp"
  mkdir "$TMPDIR"
  clean_env_stub
  check
  [ "$status" -eq 0 ]
  [ -z "$(ls -A "$TMPDIR")" ]
  claude_stub "$PIN" 'exit 1'
  check
  [ "$status" -ne 0 ]
  [ -z "$(ls -A "$TMPDIR")" ]
}

@test "an empty expected prefix is ignored" {
  prepare
  clean_env_stub
  export EXPECT_CLI_PREFIX=
  check
  [ "$status" -eq 0 ]
}

@test "no variable of the caller reaches either claude call" {
  prepare
  export XDG_CONFIG_HOME="$T/caller-home" NODE_OPTIONS=--no-warnings
  stub claude "$(home_guard)
if env | grep -qE '^(XDG_CONFIG_HOME|NODE_OPTIONS)='; then exit 3; fi
case \"\$1\" in
  --version) echo '$PIN (Claude Code)' ;;
  plugin) echo '$REPORT' ;;
esac"
  check
  [ "$status" -eq 0 ]
}

@test "warnings on stderr do not spoil the version or the report" {
  prepare
  stub claude "echo 'warning: noise' >&2
case \"\$1\" in
  --version) echo '$PIN (Claude Code)' ;;
  plugin) echo '$REPORT' ;;
esac"
  check
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "claude-cli-check: ok $PIN" ]
}

@test "a claude under the expected prefix but outside its bin fails" {
  prepare
  clean_env_stub
  mkdir -p "$T/job-cli/lib"
  cp "$T/stubs/claude" "$T/job-cli/lib/claude"
  export PATH="$T/job-cli/lib:$PATH"
  export EXPECT_CLI_PREFIX="$T/job-cli"
  check
  [ "$status" -ne 0 ]
  [[ "$output" == *"$T/job-cli/lib/claude"* ]]
  [ -z "$(calls claude)" ]
}
