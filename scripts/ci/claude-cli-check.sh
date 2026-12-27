#!/bin/sh
# Proves that the claude on PATH is the version deploy/dev/Dockerfile pins and
# can validate a plugin with an empty home and no credentials. Run from the
# repository root. When EXPECT_CLI_PREFIX is set, claude must be the one
# installed there.
set -eu

dockerfile=deploy/dev/Dockerfile
fixture=tests/ci/fixtures/minimal-plugin

fail() {
  printf 'claude-cli-check: %s\n' "$*" >&2
  exit 1
}

pin="$(sed -n 's/^ARG CLAUDE_CODE_VERSION=//p' "$dockerfile")"
# Count the lines in the file: $(...) drops a trailing empty value from pin.
[ "$(grep -c '^ARG CLAUDE_CODE_VERSION=' "$dockerfile")" -eq 1 ] &&
  printf '%s\n' "$pin" | awk '
  BEGIN {
    # SemVer 2.0.0: no leading zero in a number, no empty identifier.
    num = "(0|[1-9][0-9]*)"
    pre = "(" num "|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
    build = "[0-9A-Za-z-]+"
    semver = "^" num "[.]" num "[.]" num \
      "(-" pre "([.]" pre ")*)?([+]" build "([.]" build ")*)?$"
  }
  $0 ~ semver { ok++ }
  END { exit !(NR == 1 && ok == 1) }
' || fail "$dockerfile must hold exactly one 'ARG CLAUDE_CODE_VERSION=<semver>' line"

cli="$(command -v claude)" ||
  fail "claude CLI not on PATH; install @anthropic-ai/claude-code@$pin"
if [ -n "${EXPECT_CLI_PREFIX:-}" ] && [ "$cli" != "$EXPECT_CLI_PREFIX/bin/claude" ]; then
  fail "expected claude at $EXPECT_CLI_PREFIX/bin/claude, but PATH resolves $cli"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/version-home" "$tmp/validate-home"

version="$(env -i PATH="$PATH" HOME="$tmp/version-home" claude --version)" ||
  fail "claude --version failed: $version"
[ "${version%% *}" = "$pin" ] ||
  fail "claude is version ${version%% *}, but $dockerfile pins $pin"

status=0
report="$(env -i PATH="$PATH" HOME="$tmp/validate-home" \
  timeout 120 claude plugin validate --json "$fixture")" || status=$?
[ "$status" -eq 0 ] ||
  fail "plugin validate exited $status (124 is a timeout): $report"
printf '%s\n' "$report" |
  jq -es 'length == 1 and .[0].success == true and .[0].provides.skills == ["ci-fixture:hello"]' >/dev/null ||
  fail "unexpected plugin validate report: $report"

printf 'claude-cli-check: ok %s\n' "$pin"
