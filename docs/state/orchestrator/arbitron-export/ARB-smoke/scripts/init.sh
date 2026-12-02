#!/bin/sh
# ARB-smoke init: shallow-clone repo into <workspace>/repo on a local scratch
# branch (never pushed) and mint a nonce the profile must echo back.
# stdin: {workspace, repo, profile}. stdout: {work_dir, branch, nonce, base_sha}.
set -eu
IN="$(cat)"
WS="$(printf '%s' "$IN" | jq -r '.workspace // ""')"
REPO="$(printf '%s' "$IN" | jq -r '.repo // ""')"
PROFILE="$(printf '%s' "$IN" | jq -r '.profile // ""')"
[ -n "$WS" ] && [ -d "$WS" ] || { echo "init: workspace missing" >&2; exit 1; }
printf '%s' "$REPO" | grep -Eq '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$' || { echo "init: repo must be owner/name" >&2; exit 1; }
printf '%s' "$PROFILE" | grep -Eq '^[a-z-]+$' || { echo "init: bad profile" >&2; exit 1; }
WD="$WS/repo"
rm -rf "$WD"
git clone -q --depth 1 "https://github.com/$REPO.git" "$WD"
NONCE="$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
BRANCH="arb/smoke-$PROFILE-$(date -u +%Y%m%d%H%M%S)"
git -C "$WD" checkout -q -b "$BRANCH"
jq -n --arg w "$WD" --arg b "$BRANCH" --arg n "$NONCE" --arg s "$(git -C "$WD" rev-parse HEAD)" \
  '{work_dir: $w, branch: $b, nonce: $n, base_sha: $s}'
