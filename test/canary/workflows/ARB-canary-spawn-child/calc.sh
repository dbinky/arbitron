#!/bin/sh
# Canary child step. $1 = factor (a whole number), $2 = the child's
# workspace, $3 = gate token ("-" for none).
#
# With a gate, the step blocks until the runner uploads gates/<token> into
# this workflow's folder (the script's own directory; read only), so the
# runner can prove the parent finished while this child was still running.
# Writes only inside the workspace.
set -eu
factor="$1"
ws="$2"
gate="${3:--}"
case "$ws" in /*) ;; *) echo "workspace must be an absolute path" >&2; exit 2 ;; esac
case "$factor" in ''|*[!0-9]*) echo "factor is not a whole number: $factor" >&2; exit 2 ;; esac
if [ "$gate" != "-" ]; then
  case "$gate" in *[!A-Za-z0-9-]*) echo "bad gate token: $gate" >&2; exit 2 ;; esac
  release="$(dirname "$0")/gates/$gate"
  waited=0
  while [ ! -f "$release" ]; do
    if [ "$waited" -ge 600 ]; then
      echo "gate $gate not released after 600s" >&2
      exit 3
    fi
    sleep 1
    waited=$((waited + 1))
  done
fi
printf '%s\n' "$factor" > "$ws/canary-factor.txt"
printf '{"doubled":%s}\n' "$((factor * 2))"
