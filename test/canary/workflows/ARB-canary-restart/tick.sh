#!/bin/sh
# Canary step. $1 = step name, $2 = seconds to sleep, $3 = the instance
# workspace. Sleeps, then appends "<step>" to a ledger in the workspace and
# prints how many lines the ledger holds. A step that runs twice shows up as
# an extra ledger line.
set -eu
step="$1"
secs="$2"
ws="$3"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
case "$secs" in ''|*[!0-9]*) echo "seconds is not a whole number: $secs" >&2; exit 2 ;; esac
if [ "$secs" -gt 0 ]; then
  sleep "$secs"
fi
printf '%s\n' "$step" >> "$ws/canary-ledger.txt"
lines=$(wc -l < "$ws/canary-ledger.txt" | tr -d ' ')
printf '{"step":"%s","lines":%s}\n' "$step" "$lines"
