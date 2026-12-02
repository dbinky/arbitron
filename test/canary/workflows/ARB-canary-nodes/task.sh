#!/bin/sh
# Canary parallel_group task. $1 = token from the parent, $2 = the task's own
# workspace. Writes only inside that workspace; prints the node output as JSON.
set -eu
token="$1"
ws="$2"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
printf '%s\n' "$token" > "$ws/canary-task-b.txt"
printf '{"b_val":"%s-b"}\n' "$token"
