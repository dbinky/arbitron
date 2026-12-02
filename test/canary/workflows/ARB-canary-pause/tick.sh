#!/bin/sh
# Canary step. $1 = step name, $2 = gate token ("-" for none), $3 = the
# instance workspace, $4 = longest wait for the gate in seconds (default 600).
#
# With a gate, the step blocks until the runner releases it by uploading
# gates/<token> into this workflow's folder (the script's own directory),
# so the runner decides exactly when the step can finish. The script only
# reads that folder; it writes only inside the workspace.
#
# Then it appends the step name to a ledger in the workspace and prints the
# ledger and arrived_at, the epoch second the script started (server clock),
# which the runner compares with the server's pause time. A step that runs twice shows up as an extra ledger entry.
set -eu
arrived_at=$(date +%s)
step="$1"
gate="$2"
ws="$3"
limit="${4:-600}"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
case "$limit" in ''|*[!0-9]*) echo "gate limit is not a whole number: $limit" >&2; exit 2 ;; esac
if [ "$gate" != "-" ]; then
  case "$gate" in ''|*[!A-Za-z0-9-]*) echo "bad gate token: $gate" >&2; exit 2 ;; esac
  release="$(dirname "$0")/gates/$gate"
  waited=0
  while [ ! -f "$release" ]; do
    if [ "$waited" -ge "$limit" ]; then
      echo "gate $gate not released after ${limit}s" >&2
      exit 3
    fi
    sleep 1
    waited=$((waited + 1))
  done
fi
printf '%s\n' "$step" >> "$ws/canary-ledger.txt"
lines=$(wc -l < "$ws/canary-ledger.txt" | tr -d ' ')
ledger=$(paste -sd, "$ws/canary-ledger.txt")
printf '{"step":"%s","lines":%s,"ledger":"%s","arrived_at":%s}\n' "$step" "$lines" "$ledger" "$arrived_at"
