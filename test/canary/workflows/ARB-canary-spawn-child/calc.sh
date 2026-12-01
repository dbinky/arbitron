#!/bin/sh
# Canary child step. $1 = factor (a whole number), $2 = the child's workspace.
set -eu
factor="$1"
ws="$2"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
case "$factor" in ''|*[!0-9]*) echo "factor is not a whole number: $factor" >&2; exit 2 ;; esac
printf '%s\n' "$factor" > "$ws/canary-factor.txt"
printf '{"doubled":%s}\n' "$((factor * 2))"
