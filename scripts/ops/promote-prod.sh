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
set -euo pipefail

PROMOTE_ROOT="${PROMOTE_ROOT:-$HOME/.arbitron/promotions}"
TRANSIENT_UNIT=arbitron-promote.service

die() { echo "promote-prod: $*" >&2; exit 1; }
usage() { die "usage: promote-prod.sh <run|dry-run|recover|watch> --target <prod|dev|disposable:<dir>> [options]"; }

# refuse_prod: this version never acts on prod; checked before the lock and
# before any journal is read.
refuse_prod() {
  die "refusing to act on prod: this version is build-only and waits for (1) the change-set version and its passing dev change-set rehearsal, and (2) the owner's answer to the exclusive-window decision request"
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

if [ "${PROMOTE_SOURCE_ONLY:-0}" != 1 ]; then main "$@"; fi
