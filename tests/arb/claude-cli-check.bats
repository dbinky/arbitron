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
  stub claude "$(home_guard)
case \"\$1\" in
  --version) echo '$1 (Claude Code)' ;;
  plugin) ${2:-echo \'$REPORT\'} ;;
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
