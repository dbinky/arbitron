#!/bin/sh
# Canary seed step. $1 = branch to take, $2 = the instance workspace.
# Writes only inside the workspace; prints the node output as JSON.
set -eu
path="$1"
ws="$2"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
printf 'seeded %s\n' "$path" > "$ws/canary-seed.txt"
printf '{"token":"canary-token-7","path":"%s","marker":"canary-seed.txt"}\n' "$path"
