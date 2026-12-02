#!/bin/bash
# pr-create.sh --title <t> --body-file <f> [--base b] [--head h] [--draft]
# Scan a PR's title and body with the redaction check (denylist required),
# then create it with gh. Creating a PR publishes its text, so the check runs
# first; the books CI job is only the backstop. gh gets a private copy of the
# scanned body, and no flag that could add text (--body, --fill, a template,
# labels) passes through.
set -euo pipefail
CHECK="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/redaction-check.sh"
title="" body="" rest=()
while [ $# -gt 0 ]; do
  case "$1" in
    --title) title="${2:-}"; shift 2 ;;
    --body-file) body="${2:-}"; shift 2 ;;
    --base|--head) [ -n "${2:-}" ] || { echo "pr-create: $1 needs a value" >&2; exit 2; }
      rest+=("$1" "$2"); shift 2 ;;
    --draft) rest+=("$1"); shift ;;
    *) echo "pr-create: $1 is not allowed (only --base, --head, --draft)" >&2; exit 2 ;;
  esac
done
if [ -z "$title" ] || [ -z "$body" ] || [ ! -r "$body" ]; then
  echo "usage: pr-create.sh --title <t> --body-file <f> [--base b] [--head h] [--draft]" >&2; exit 2
fi
copy="$(mktemp)"
trap 'rm -f "$copy"' EXIT
cat -- "$body" > "$copy"
{ printf '%s\n' "$title"; cat "$copy"; } | "$CHECK" --require-denylist --stdin pr-text >&2 || {
  echo "pr-create: refused by the redaction check; the PR was not created" >&2; exit 1; }
gh pr create --title "$title" --body-file "$copy" ${rest[@]+"${rest[@]}"}
