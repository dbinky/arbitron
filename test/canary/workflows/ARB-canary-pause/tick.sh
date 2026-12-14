#!/bin/sh
# Canary step. $1 = step name, $2 = gate token ("-" for none), $3 = the
# instance workspace, $4 = longest wait for the gate in seconds (default
# 600), $5 = the server's REST base URL, $6 = this workflow's name ($5 and
# $6 are needed only with a gate).
#
# With a gate, the step first reports that it is running by uploading
# arrived/<token> to its own workflow folder over the server's REST API
# (local auth), then blocks until the runner releases it by uploading
# gates/<token>. The runner pauses only after it has seen the arrival, so a
# pause is known to land while this step is in flight. The script reads its
# own folder for the gate and writes local files only inside the workspace.
#
# Then it appends the step name to a ledger in the workspace and prints the
# ledger. A step that runs twice shows up as an extra ledger entry.
set -eu
step="$1"
gate="$2"
ws="$3"
limit="${4:-600}"
api="${5:-}"
wf="${6:-}"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
case "$limit" in ''|*[!0-9]*) echo "gate limit is not a whole number: $limit" >&2; exit 2 ;; esac
if [ "$gate" != "-" ]; then
  case "$gate" in ''|*[!A-Za-z0-9-]*) echo "bad gate token: $gate" >&2; exit 2 ;; esac
  case "$api" in http://*|https://*) ;; *) echo "bad API base URL: $api" >&2; exit 2 ;; esac
  case "$wf" in ARB-canary-*) ;; *) echo "bad workflow name: $wf" >&2; exit 2 ;; esac
  case "$wf" in *[!A-Za-z0-9-]*) echo "bad workflow name: $wf" >&2; exit 2 ;; esac
  if ! printf 'arrived\n' | curl -q --noproxy '*' -fsS -X PUT --max-time 15 --data-binary @- \
      "$api/api/v1/workflows/$wf/files/arrived/$gate" >/dev/null; then
    echo "could not report arrival to $api" >&2
    exit 4
  fi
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
printf '{"step":"%s","lines":%s,"ledger":"%s"}\n' "$step" "$lines" "$ledger"
