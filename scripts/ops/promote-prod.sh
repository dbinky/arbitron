#!/usr/bin/env bash
# promote-prod.sh: promote one approved build to prod under the pause
# protocol, or rehearse that promotion on dev.
#
#   promote-prod.sh run      --target <prod|disposable:<dir>> --approve <sha256>
#                            [--first-promotion <sha256>] [--foreground]
#   promote-prod.sh dry-run  --target dev --rehearsal <id> --approve <sha256>
#                            [--foreground]   (only from `arbdev.sh rehearse`)
#   promote-prod.sh recover  --target <prod|disposable:<dir>> [--foreground]
#   promote-prod.sh watch    --target <prod|disposable:<dir>> [--foreground]
#
# This is the first version: the build-only path (design §9b steps 1-7 and
# 9-11). It never acts on prod: `run` and `recover` against prod refuse until
# the change-set version has passed its dev rehearsal and the owner has
# answered the exclusive-window decision request. A change set is refused.
# The disposable target exists for the tests, which drive the full prod path
# against a throwaway server.
#
# Design: docs/designs/2026-12-09-promote-prod.md.

PROMOTE_ROOT="${PROMOTE_ROOT:-$HOME/.arbitron/promotions}"
TRANSIENT_UNIT=arbitron-promote.service

die() { echo "promote-prod: $*" >&2; exit 1; }
usage() { die "usage: promote-prod.sh <run|dry-run|recover|watch> --target <prod|dev|disposable:<dir>> [options]"; }

# refuse_prod: this version never acts on prod; checked before the lock and
# before any journal is read.
refuse_prod() {
  die "refusing to act on prod: this version is build-only and waits for (1) the change-set version and its passing dev change-set rehearsal, and (2) the owner's answer to the exclusive-window decision request"
}

# --- the journal ---------------------------------------------------------------
# $PROMOTE_DIR/state.json records each operation before it is done: written to
# state.json.tmp, synced, renamed over state.json, and the directory synced. A
# death at any point leaves the previous state or the new one, whole.

# journal_write <json>: replace state.json with <json>, durably.
journal_write() {
  local tmp="$PROMOTE_DIR/state.json.tmp"
  printf '%s\n' "$1" > "$tmp"
  sync "$tmp"
  mv -f "$tmp" "$PROMOTE_DIR/state.json"
  sync "$PROMOTE_DIR"
}

# journal_cur: the current state, or {} before the first write.
journal_cur() {
  if [ -f "$PROMOTE_DIR/state.json" ]; then cat "$PROMOTE_DIR/state.json"; else echo '{}'; fi
}

# journal_set <phase> <json-object>: merge <json-object> into the state (deep
# merge; arrays are replaced) and record <phase>. jq refuses to merge
# anything but an object, so a bad patch changes nothing.
journal_set() {
  local next
  next="$(journal_cur | jq -c --arg phase "$1" --argjson patch "$2" \
    '(. * $patch) + {phase: $phase}' 2>/dev/null)" ||
    die "journal: '$2' is not a JSON object"
  journal_write "$next"
}

# journal_get <jq-path>: one value from the state, raw.
journal_get() { journal_cur | jq -r "$1"; }

# intent <op> <instance>: record that <op> is about to be sent for <instance>.
intent() {
  journal_write "$(journal_cur | jq -c --arg op "$1" --arg i "$2" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    '.intents = ((.intents // []) + [{kind: "intent", op: $op, instance: $i, at: $at}])')"
}

# answer <op> <instance> <http-code> <body-digest>: record the answer to <op>.
answer() {
  journal_write "$(journal_cur | jq -c --arg op "$1" --arg i "$2" --arg code "$3" --arg body "$4" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    '.intents = ((.intents // []) + [{kind: "answer", op: $op, instance: $i, code: ($code | tonumber? // $code), body: $body, at: $at}])')"
}

# --- bindings --------------------------------------------------------------------

# bind_tools: the tools the promotion relies on are present, and sqlite3 can
# back up a database it opens read-only through a URI (step 5's backup).
bind_tools() {
  local t probe
  for t in jq curl sqlite3 flock sha256sum; do
    command -v "$t" >/dev/null 2>&1 || die "$t is not on PATH"
  done
  probe="$(mktemp -d)"
  if ! { sqlite3 "$probe/src.db" 'CREATE TABLE t(x); INSERT INTO t VALUES (1);' &&
         sqlite3 "file:$probe/src.db?mode=ro" ".backup $probe/copy.db" &&
         [ "$(sqlite3 "$probe/copy.db" 'PRAGMA integrity_check; SELECT count(*) FROM t;' | tr '\n' ' ')" = "ok 1 " ]; } >/dev/null 2>&1; then
    rm -rf "$probe"
    die "sqlite3 cannot back up a database opened read-only by URI (file:<db>?mode=ro, .backup)"
  fi
  rm -rf "$probe"
}

# bind_artifact <builds-dir> <sha> <approved-digest>: the server binary of
# build <sha> hashes to its one line in the build's kept SHA256SUMS and to the
# digest the owner approved. Prints the digest.
bind_artifact() {
  local d="$1/$2" approved="$3" dg
  [[ "$approved" =~ ^[0-9a-f]{64}$ ]] || die "the approved digest must be a lowercase sha256 (64 hex)"
  [ -f "$d/arbitron" ] || die "build $2 has no server binary"
  [ -f "$d/SHA256SUMS" ] || die "build $2 has no kept SHA256SUMS"
  dg="$(sha256sum < "$d/arbitron" | cut -d' ' -f1)"
  [ "$(grep -c '  arbitron$' "$d/SHA256SUMS")" = 1 ] && grep -qxF "$dg  arbitron" "$d/SHA256SUMS" ||
    die "build $2's server binary does not match its one line in the kept SHA256SUMS"
  [ "$dg" = "$approved" ] || die "build $2's server binary ($dg) is not the approved build ($approved)"
  echo "$dg"
}

# bind_canaries <builds-dir> <sha>: build <sha> is the active build (its
# active.json names it and its BUILD.json unchanged), and its canary reports
# include a passing post-deploy run and a passing timer run, strictly later
# by the second, both of the current activation and naming that sha and
# build. Report names start with their UTC time (YYYYMMDDTHHMMSSZ).
bind_canaries() {
  local b="$1" sha="$2" build act
  build="$(sha256sum < "$b/$sha/BUILD.json" | cut -d' ' -f1)" || die "build $sha has no BUILD.json"
  jq -e --arg sha "$sha" --arg b "$build" '.sha == $sha and .build == $b and (.activation | type == "string" and length > 0)' \
    "$b/active.json" >/dev/null 2>&1 || die "build $sha is not the active build on dev (active.json)"
  act="$(jq -r .activation "$b/active.json")"
  local f t first_post="" pass by
  for f in "$b/$sha"/canary/*.json; do
    [ -f "$f" ] || continue
    t="$(basename "$f")"; t="${t:0:16}"
    [[ "$t" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || continue
    jq -e --arg sha "$sha" --arg b "$build" --arg act "$act" \
      '.pass == true and .sha == $sha and .build == $b and .activation == $act' "$f" >/dev/null 2>&1 || continue
    by="$(jq -r .started_by "$f")"
    if [ "$by" = post-deploy ] && { [ -z "$first_post" ] || [[ "$t" < "$first_post" ]]; }; then first_post="$t"; fi
  done
  [ -n "$first_post" ] || die "build $sha has no passing post-deploy canary of its current activation"
  pass=""
  for f in "$b/$sha"/canary/*.json; do
    [ -f "$f" ] || continue
    t="$(basename "$f")"; t="${t:0:16}"
    [[ "$t" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] && [[ "$t" > "$first_post" ]] || continue
    jq -e --arg sha "$sha" --arg b "$build" --arg act "$act" \
      '.pass == true and .sha == $sha and .build == $b and .activation == $act and .started_by == "timer"' "$f" >/dev/null 2>&1 && pass=1
  done
  [ -n "$pass" ] || die "build $sha has no passing timer canary of its current activation after its post-deploy canary"
}

# take_lock: one run, dry-run or recover at a time, never waiting.
take_lock() {
  mkdir -p "$PROMOTE_ROOT"
  exec 9> "$PROMOTE_ROOT/.promote.lock"
  flock -n 9 || die "another promotion holds $PROMOTE_ROOT/.promote.lock"
}

# in_transient_unit: this process runs inside the transient unit
# $TRANSIENT_UNIT (systemd-run), so a closed terminal cannot strand a stopped
# server.
in_transient_unit() {
  [ -n "${INVOCATION_ID:-}" ] || return 1
  grep -qE "/${TRANSIENT_UNIT//./\\.}\$" /proc/self/cgroup 2>/dev/null
}

main() {
  [ $# -ge 1 ] || usage
  local cmd="$1"; shift
  case "$cmd" in run|dry-run|recover|watch) ;; *) usage ;; esac
  local target="" approve="" first="" change_set="" rehearsal="" foreground=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --target) target="${2:-}"; shift 2 ;;
      --approve) approve="${2:-}"; shift 2 ;;
      --first-promotion) first="${2:-}"; shift 2 ;;
      --change-set) change_set="${2:-}"; shift 2 ;;
      --rehearsal) rehearsal="${2:-}"; shift 2 ;;
      --foreground) foreground=1; shift ;;
      *) usage ;;
    esac
  done
  case "$target" in
    prod) refuse_prod ;;
    dev) [ "$cmd" = dry-run ] || die "target dev takes only dry-run" ;;
    disposable:/?*) [ "$cmd" != dry-run ] || die "dry-run takes only target dev" ;;
    *) die "unknown target '$target' (prod, dev or disposable:<absolute dir>)" ;;
  esac
  [ -z "$change_set" ] || die "a change set was given; this version promotes builds only (change set steps are the next version)"
  if [ "$foreground" != 1 ] && ! in_transient_unit; then
    die "run me inside the transient unit: systemd-run --unit=${TRANSIENT_UNIT%.service} ... (or --foreground, for tests and dev only)"
  fi
  take_lock
  : "$approve" "$first" "$rehearsal"
  die "$cmd: not implemented yet"
}

if [ "${PROMOTE_SOURCE_ONLY:-0}" != 1 ]; then
  set -euo pipefail
  main "$@"
fi
