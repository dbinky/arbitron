#!/bin/sh
# Canary loop step. $1 = current count, $2 = the instance workspace.
# Appends one line per pass to a file in the workspace and prints the new
# count and the number of lines recorded so far.
set -eu
count="$1"
ws="$2"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
case "$count" in ''|*[!0-9]*) echo "count is not a whole number: $count" >&2; exit 2 ;; esac
next=$((count + 1))
printf 'pass %s\n' "$next" >> "$ws/canary-passes.txt"
lines=$(wc -l < "$ws/canary-passes.txt" | tr -d ' ')
printf '{"count":%s,"lines":%s}\n' "$next" "$lines"
