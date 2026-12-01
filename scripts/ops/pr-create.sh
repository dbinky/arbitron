#!/bin/bash
# pr-create.sh --title <t> --body-file <f> [gh pr create args...]
# Scan a PR's title and body with the redaction check (denylist required),
# then create it with gh. Creating a PR publishes its text, so the check runs
# first; the books CI job is only the backstop.
set -euo pipefail
CHECK="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/redaction-check.sh"
title="" body="" rest=()
while [ $# -gt 0 ]; do
  case "$1" in
    --title) title="${2:-}"; shift 2 ;;
    --body-file) body="${2:-}"; shift 2 ;;
    *) rest+=("$1"); shift ;;
  esac
done
if [ -z "$title" ] || [ -z "$body" ] || [ ! -r "$body" ]; then
  echo "usage: pr-create.sh --title <t> --body-file <f> [gh pr create args...]" >&2; exit 2
fi
{ printf '%s\n' "$title"; cat "$body"; } | "$CHECK" --require-denylist --stdin pr-text >&2 || {
  echo "pr-create: refused by the redaction check; the PR was not created" >&2; exit 1; }
exec gh pr create --title "$title" --body-file "$body" ${rest[@]+"${rest[@]}"}
