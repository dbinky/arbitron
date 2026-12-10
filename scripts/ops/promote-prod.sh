#!/usr/bin/env bash
# shellcheck disable=SC2016 # single-quoted jq filters use jq variables, not shell ones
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
# the change-set version has passed its dev rehearsal and the window is
# exclusive (decisions 0052, 0053 deployed). A change set is refused.
# The disposable target exists for the tests, which drive the full prod path
# against a throwaway server.
#
# Design: docs/designs/2026-12-09-promote-prod.md.

PROMOTE_ROOT="${PROMOTE_ROOT:-$HOME/.arbitron/promotions}"
SYSTEMCTL="${PROMOTE_SYSTEMCTL:-systemctl}"
TRANSIENT_UNIT=arbitron-promote.service

die() { echo "promote-prod: $*" >&2; exit 1; }
usage() { die "usage: promote-prod.sh <run|dry-run|recover|watch> --target <prod|dev|disposable:<dir>> [options]"; }

# refuse_prod: this version never acts on prod; checked before the lock and
# before any journal is read.
refuse_prod() {
  die "refusing to act on prod: this version is build-only and waits for (1) the change-set version and its passing dev change-set rehearsal, and (2) an exclusive-window: the database-owner lock (decision 0052) and the promotion-token fence on pause and resume (0053), both implemented and deployed"
}

# --- the journal ---------------------------------------------------------------
# $PROMOTE_DIR/state.json records each operation before it is done: written to
# state.json.tmp, synced, renamed over state.json, and the directory synced. A
# death at any point leaves the previous state or the new one, whole.

# journal_write <json>: replace state.json with <json>, durably. <json> must
# be exactly one JSON object; anything else, and any failing step, dies with
# state.json untouched.
journal_write() {
  local tmp="$PROMOTE_DIR/state.json.tmp"
  [ "$(jq -cs 'length == 1 and (.[0] | type) == "object"' <<< "$1" 2>/dev/null)" = true ] ||
    die "journal: refusing to write a state that is not one JSON object"
  printf '%s\n' "$1" > "$tmp" || die "journal: cannot write $tmp"
  sync "$tmp" || die "journal: cannot sync $tmp"
  mv -f "$tmp" "$PROMOTE_DIR/state.json" || die "journal: cannot rename $tmp"
  sync "$PROMOTE_DIR" || die "journal: cannot sync $PROMOTE_DIR"
}

# journal_cur: the current state, or {} before the first write. A state.json
# that is not exactly one JSON object dies: it is never treated as empty.
journal_cur() {
  local f="$PROMOTE_DIR/state.json"
  if [ ! -e "$f" ]; then echo '{}'; return 0; fi
  jq -cse 'if length == 1 and (.[0] | type) == "object" then .[0] else error("bad") end' "$f" 2>/dev/null ||
    die "journal: $f is not one JSON object; stop for the owner"
}

# journal_next <jq-filter> [jq args...]: the current state passed through the
# filter, on stdout; dies if either step fails.
journal_next() {
  local cur filter="$1"; shift
  cur="$(journal_cur)" || exit 1
  jq -c "$@" "$filter" <<< "$cur" 2>/dev/null || die "journal: cannot update the state"
}

# journal_set <phase> <json-object>: merge <json-object> into the state (deep
# merge; arrays are replaced) and record <phase>.
journal_set() {
  local next
  [ "$(jq -cs 'length == 1 and (.[0] | type) == "object"' <<< "$2" 2>/dev/null)" = true ] ||
    die "journal: '$2' is not one JSON object"
  next="$(journal_next '(. * $patch) + {phase: $phase}' --arg phase "$1" --argjson patch "$2")" || exit 1
  journal_write "$next"
}

# journal_get <jq-path>: one value from the state, raw.
journal_get() {
  local cur
  cur="$(journal_cur)" || exit 1
  jq -r "$1" <<< "$cur"
}

# intent <op> <instance>: record that <op> is about to be sent for <instance>.
intent() {
  local next
  next="$(journal_next '.intents = ((.intents // []) + [{kind: "intent", op: $op, instance: $i, at: $at}])' \
    --arg op "$1" --arg i "$2" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)")" || exit 1
  journal_write "$next"
}

# answer <op> <instance> <http-code> <body-digest>: record the answer to <op>.
answer() {
  local next
  next="$(journal_next '.intents = ((.intents // []) + [{kind: "answer", op: $op, instance: $i, code: ($code | tonumber? // $code), body: $body, at: $at}])' \
    --arg op "$1" --arg i "$2" --arg code "$3" --arg body "$4" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)")" || exit 1
  journal_write "$next"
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
  local b="$1" sha="$2" build act snap
  build="$(sha256sum < "$b/$sha/BUILD.json" | cut -d' ' -f1)" || die "build $sha has no BUILD.json"
  # One snapshot of the activation, checked again once the reports are read:
  # a redeploy in between fails the binding instead of crediting the old pair.
  snap="$(cat "$b/active.json" 2>/dev/null)" || die "dev has no active build (active.json)"
  jq -e --arg sha "$sha" --arg b "$build" '.sha == $sha and .build == $b and (.activation | type == "string" and length > 0)' \
    <<< "$snap" >/dev/null 2>&1 || die "build $sha is not the active build on dev (active.json)"
  act="$(jq -r .activation <<< "$snap")"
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
  [ "$(cat "$b/active.json" 2>/dev/null)" = "$snap" ] || die "dev's activation changed while its canaries were read; run again"
}

# --- the flag --------------------------------------------------------------------

# The hold flag path is resolved exactly as the server resolves it, or not at
# all: anything this script cannot establish dies as "unresolved", which is
# never the same as a flag proven absent (printed as nothing).
#   - config file: --config in ExecStart, else ARBITRON_CONFIG, else
#     $HOME/.arbitron/config.yaml (cmd/arbitron/configpath.go);
#   - then any ARBITRON_<x> variable whose lowercased <x> is
#     queue_holdflagpath overrides the file, even when empty
#     (adapter/config/loader.go);
#   - the unit's environment is Environment=, then each EnvironmentFile= in
#     order overriding it (systemd).
unresolved() { die "cannot establish the server's hold flag path: $*; stop for the owner"; }

# env_pick <kind> <assignments>: the last value in <assignments> of
# ARBITRON_CONFIG (<kind> config), of a hold flag variable (<kind> flag), or of
# HOME (<kind> home). Prints "set:<value>", or nothing when it is never set.
# Only the one form both systemd and this script read the same way counts:
# optional leading whitespace, NAME=VALUE, VALUE with no quote, backslash,
# dollar, backtick or space. Any other line that mentions a relevant name
# (`export NAME=`, `NAME = V`, quoting) is unresolved, never skipped.
env_pick() {
  local kind="$1" line name val out=""
  while IFS= read -r line; do
    line="${line#"${line%%[![:space:]]*}"}"
    case "$line" in "#"*|";"*|"") continue ;; esac
    if [[ "$line" =~ ^([A-Za-z_][A-Za-z0-9_]*)=([^[:space:]\"\'\\\$\`]*)[[:space:]]*$ ]]; then
      name="${BASH_REMATCH[1]}"; val="${BASH_REMATCH[2]}"
    else
      if grep -qiE 'holdflagpath|arbitron_config' <<< "$line" || grep -qE '(^|[^A-Za-z0-9_])HOME[[:space:]]*=' <<< "$line"; then
        unresolved "a relevant assignment is in a form this script does not read as systemd does: ${line%%=*}"
      fi
      continue
    fi
    case "$kind" in
      config) [ "$name" = ARBITRON_CONFIG ] || continue ;;
      home) [ "$name" = HOME ] || continue ;;
      flag) [[ "$name" == ARBITRON_* ]] && [ "$(tr '[:upper:]' '[:lower:]' <<< "${name#ARBITRON_}")" = queue_holdflagpath ] || continue ;;
    esac
    out="set:$val"
  done <<< "$2"
  printf '%s' "$out"
}

# unit_environment <show>: the unit's environment, one assignment per line:
# Environment= first, then each EnvironmentFile= in order.
unit_environment() {
  local show="$1" env line f ign body
  env="$(sed -n 's/^Environment=//p' <<< "$show")"
  case "$env" in *'"'*|*"'"*|*\\*) grep -qiE 'ARBITRON_|HOME=' <<< "$env" && unresolved "the unit's Environment= quotes or escapes a relevant value" ;; esac
  tr ' ' '\n' <<< "$env"
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    f="${line%% (ignore_errors=*}"; ign="${line##*ignore_errors=}"; ign="${ign%)}"
    case "$f" in *[\*\?\[]*) unresolved "the unit's environment file $f is a glob" ;; /*) ;; *) unresolved "the unit's environment file $f is not absolute" ;; esac
    if [ ! -e "$f" ] && [ "$ign" = yes ]; then continue; fi
    [ -f "$f" ] && [ -r "$f" ] || unresolved "cannot read the unit's environment file $f"
    body="$(cat -- "$f")" || unresolved "cannot read the unit's environment file $f"
    grep -q '\\$' <<< "$body" && unresolved "the environment file $f continues a line"
    printf '%s\n' "$body"
  done <<< "$(sed -n 's/^EnvironmentFiles=//p' <<< "$show")"
}

# yaml_queue_flag <config>: queue.holdflagpath from <config>, printed as
# "set:<value>", or nothing when the file proves it unset. The only form
# accepted is one block `queue:` section with one line `  holdflagpath: V`
# (V plain, or quoted with no escape); any other mention of holdflagpath, in
# any case, outside a comment line, or a second or flow-style queue key, is
# unresolved.
yaml_queue_flag() {
  local c="$1" body n_q n_any line v
  [ -f "$c" ] && [ -r "$c" ] || unresolved "cannot read the config $c as a file"
  # Read once, with its status checked; everything below parses that copy,
  # so a read error can never look like an absent setting.
  body="$(cat -- "$c")" || unresolved "cannot read the config $c"
  n_q="$(grep -ciE '^["\x27]?queue["\x27]?[[:space:]]*:' <<< "$body" || true)"
  [ "$n_q" -le 1 ] || unresolved "$c has more than one queue key"
  if [ "$n_q" = 1 ] && ! grep -qE '^queue:[[:space:]]*(#.*)?$' <<< "$body"; then unresolved "$c's queue key is not a plain block section"; fi
  n_any="$(grep -viE '^[[:space:]]*#' <<< "$body" | grep -ci 'holdflagpath' || true)"
  [ "$n_any" -gt 0 ] || return 0
  [ "$n_any" = 1 ] || unresolved "$c mentions holdflagpath more than once"
  line="$(awk '/^queue:[ \t]*(#.*)?$/ { q = 1; next } /^[^ \t#]/ { q = 0 } q && /^  holdflagpath:/' <<< "$body")"
  [ -n "$line" ] || unresolved "$c mentions holdflagpath outside the one queue.holdflagpath line"
  # A plain scalar may continue on more-indented lines; refuse that form.
  awk 'f { if ($0 ~ /^[ \t]*(#.*)?$/) next; if ($0 ~ /^(   |\t)/) bad = 1; exit }
       /^  holdflagpath:/ { f = 1 } END { exit !bad }' <<< "$body" && unresolved "$c continues queue.holdflagpath on another line"
  line="${line#  holdflagpath:}"; line="${line#"${line%%[![:space:]]*}"}"
  if [[ "$line" =~ ^\"([^\"\\]*)\"[[:space:]]*(#.*)?$ ]] || [[ "$line" =~ ^\'([^\']*)\'[[:space:]]*(#.*)?$ ]]; then
    v="${BASH_REMATCH[1]}"
  elif [[ "$line" =~ ^([^[:space:]\"\'\#\&\*\!\|\>\{\[][^[:space:]]*)([[:space:]]+#.*)?[[:space:]]*$ ]]; then
    v="${BASH_REMATCH[1]}"
  else
    unresolved "$c's queue.holdflagpath value is in a form this script does not parse"
  fi
  printf 'set:%s' "$v"
}

# flag_path_for_unit <unit> <server-digest>: the hold flag path the unit's
# server uses. Prints it; prints nothing when the server has none; dies
# (unresolved) when that cannot be established.
#   - A running unit (MainPID > 0) is read from its process: /proc/<pid>/exe
#     must hash to <server-digest>, and its own cmdline and environ (what it
#     started with, byte for byte) select the flag variable or the config.
#     Only the config's contents come from disk, and that file (the path and,
#     through a link, its target) must predate the process's start.
#   - A stopped unit is read from what systemd will start it with next: its
#     ExecStart program (hashing to <server-digest>), environment and config.
flag_path_for_unit() {
  local show pid
  [[ "${2:-}" =~ ^[0-9a-f]{64}$ ]] || unresolved "no server digest to bind unit $1's program to"
  show="$("$SYSTEMCTL" show "$1" -p Environment -p EnvironmentFiles -p UnsetEnvironment -p PassEnvironment -p ExecStart -p User \
    -p MainPID -p ExecMainStartTimestamp -p NeedDaemonReload)" ||
    unresolved "cannot read unit $1"
  pid="$(sed -n 's/^MainPID=//p' <<< "$show")"
  [[ "$pid" =~ ^[0-9]+$ ]] || unresolved "cannot read unit $1's main process"
  if [ "$pid" != 0 ]; then flag_path_running "$show" "$pid" "$2"; else flag_path_stopped "$1" "$show" "$2"; fi
}

# flag_path_running <show> <pid> <server-digest>: see flag_path_for_unit.
flag_path_running() {
  local show="$1" pid="$2" P="${PROMOTE_PROC:-/proc}" args envs e n cfg="" flag="" nflag=0 home="" conf="" ts start target
  [ "$(sha256sum < "$P/$pid/exe" 2>/dev/null | cut -d' ' -f1)" = "$3" ] ||
    unresolved "the running server (pid $pid) is not the expected server binary"
  mapfile -d '' -t args < "$P/$pid/cmdline" || unresolved "cannot read the running server's arguments"
  mapfile -d '' -t envs < "$P/$pid/environ" || unresolved "cannot read the running server's environment"
  case "${#args[@]}" in
    2) ;;
    3) [[ "${args[2]}" == --config=* ]] && cfg="${args[2]#--config=}" && [ -n "$cfg" ] ;;
    4) [ "${args[2]}" = --config ] && cfg="${args[3]}" && [ -n "$cfg" ] ;;
  esac
  [ "${args[1]:-}" = serve ] && { [ "${#args[@]}" = 2 ] || [ -n "$cfg" ]; } ||
    unresolved "the running server was not started as 'arbitron serve [--config <path>]'"
  for e in "${envs[@]}"; do
    n="${e%%=*}"
    if [[ "$n" == ARBITRON_* ]] && [ "$(tr '[:upper:]' '[:lower:]' <<< "${n#ARBITRON_}")" = queue_holdflagpath ]; then
      flag="${e#*=}"; nflag=$((nflag + 1))
    fi
    [ "$n" = ARBITRON_CONFIG ] && conf="${e#*=}"
    [ "$n" = HOME ] && home="${e#*=}"
  done
  [ "$nflag" -le 1 ] || unresolved "the running server's environment sets the hold flag more than once"
  # A newline would be lost when the caller captures the answer.
  case "$flag$conf$home${args[*]}" in *$'\n'*) unresolved "the running server's settings contain a newline" ;; esac
  if [ "$nflag" = 1 ]; then [ -z "$flag" ] || printf '%s\n' "$flag"; return 0; fi
  [ -n "$cfg" ] || cfg="$conf"
  if [ -z "$cfg" ]; then
    [[ "$home" == /* ]] || unresolved "the running server's HOME is not an absolute path"
    cfg="$home/.arbitron/config.yaml"
  fi
  [[ "$cfg" == /* ]] || unresolved "the config path $cfg is relative to the server's working directory"
  ts="$(sed -n 's/^ExecMainStartTimestamp=//p' <<< "$show")"
  # date -d "" is midnight today, and n/a means systemd has no record.
  case "$ts" in ""|n/a) unresolved "cannot read when the running server started" ;; esac
  start="$(date -d "$ts" +%s 2>/dev/null)" || unresolved "cannot read when the running server started"
  # Only the last component may be a link (checked by time below): a parent
  # link switched since the start would select another file unseen.
  [ "$(readlink -f -- "$(dirname -- "$cfg")")" = "$(dirname -- "$cfg")" ] ||
    unresolved "the config path $cfg passes through a link or a .. in its directory; name the real directory"
  # The server sees the path in its own mount namespace (a unit's bind
  # mount can put another file there): both views must be the same file.
  [ "$(stat -L -c '%d:%i' -- "$P/$pid/root$cfg" 2>/dev/null)" = "$(stat -L -c '%d:%i' -- "$cfg" 2>/dev/null)" ] ||
    unresolved "the running server sees another file (or none) at $cfg"
  conf="$(yaml_queue_flag "$cfg")" || exit 1
  target="$(readlink -f -- "$cfg")" || unresolved "cannot resolve the config path $cfg"
  file_predates "$cfg" "$start" lstat || exit 1
  file_predates "$target" "$start" stat || exit 1
  if [ -n "$conf" ]; then conf="${conf#set:}"; [ -z "$conf" ] || printf '%s\n' "$conf"; fi
}

# file_predates <file> <epoch> <lstat|stat>: <file>'s mtime and ctime (of the
# link itself, or of what it names) are before <epoch>, by whole seconds.
file_predates() {
  local m t
  if [ "$3" = lstat ]; then m="$(stat -c '%Y %Z' -- "$1")"; else m="$(stat -L -c '%Y %Z' -- "$1")"; fi ||
    unresolved "cannot read $1"
  for t in $m; do
    if [ "$t" -gt "$2" ]; then unresolved "$1 changed after the running server started; it may not be what the server uses"; fi
    if [ "$t" = "$2" ]; then unresolved "$1 changed in the same second the running server started; restart the server once more so the order is certain"; fi
  done
}

# flag_path_stopped <unit> <show> <server-digest>: see flag_path_for_unit.
flag_path_stopped() {
  local show="$2" envs v cfg home user argv exe args
  ! grep -qx 'NeedDaemonReload=yes' <<< "$show" || unresolved "unit $1 changed on disk since systemd loaded it (daemon-reload pending)"
  if grep -E '^UnsetEnvironment=' <<< "$show" | grep -qiE 'ARBITRON_|HOME'; then unresolved "the unit unsets a relevant variable"; fi
  if grep -E '^PassEnvironment=' <<< "$show" | grep -qiE 'ARBITRON_|HOME'; then unresolved "the unit inherits a relevant variable from the manager"; fi
  # ExecStart first: only the program `<abs>/arbitron` (systemd's path=, the
  # one it runs) with arguments `serve [--config <path>]` is understood; a
  # wrapper (env, sh -c, a script) could set anything.
  [ "$(grep -c '^ExecStart=' <<< "$show")" = 1 ] || unresolved "unit $1 does not have exactly one ExecStart"
  argv="$(sed -n 's/^ExecStart=.* argv\[\]=\([^;]*\) ;.*/\1/p' <<< "$show")"
  exe="$(sed -n 's/^ExecStart={ path=\([^ ;]*\) ;.*/\1/p' <<< "$show")"
  [ -n "$argv" ] && [ -n "$exe" ] || unresolved "cannot read unit $1's ExecStart"
  case "$argv" in *'$'*) unresolved "unit $1's ExecStart expands variables into its arguments" ;; esac
  read -r -a args <<< "$argv"
  cfg=""
  case "${#args[@]}" in
    2) ;;
    3) [[ "${args[2]}" == --config=/* ]] && cfg="${args[2]#--config=}" ;;
    4) [ "${args[2]}" = --config ] && cfg="${args[3]}" ;;
  esac
  [[ "$exe" == /*/arbitron ]] && [ "${args[1]:-}" = serve ] &&
    { [ "${#args[@]}" = 2 ] || [ -n "$cfg" ]; } ||
    unresolved "unit $1's ExecStart is not a direct '<path>/arbitron serve [--config <path>]'"
  [ -f "$exe" ] && [ "$(sha256sum < "$exe" | cut -d' ' -f1)" = "$3" ] ||
    unresolved "unit $1 runs $exe, which is not the expected server binary"
  envs="$(unit_environment "$show")" || exit 1
  v="$(env_pick flag "$envs")" || exit 1
  if [ -n "$v" ]; then v="${v#set:}"; [ -z "$v" ] || printf '%s\n' "$v"; return 0; fi
  if [ -z "$cfg" ]; then
    v="$(env_pick config "$envs")" || exit 1
    cfg="${v#set:}"
  fi
  case "$cfg" in ""|/*) ;; *) unresolved "the config path $cfg is relative to the service's working directory" ;; esac
  if [ -z "$cfg" ]; then
    v="$(env_pick home "$envs")" || exit 1
    home="${v#set:}"
    if [ -z "$home" ]; then
      user="$(sed -n 's/^User=//p' <<< "$show")"
      home="$(getent passwd "${user:-root}" | cut -d: -f6)"
    fi
    [[ "$home" == /* ]] || unresolved "cannot establish the unit's home directory"
    cfg="$home/.arbitron/config.yaml"
  fi
  v="$(yaml_queue_flag "$cfg")" || exit 1
  if [ -n "$v" ]; then v="${v#set:}"; [ -z "$v" ] || printf '%s\n' "$v"; fi
}

# check_flag_path <path> <expected>: <path> is absolute, has no literal ~, and
# is exactly <expected> (the path the dispatcher and orchestrators watch).
check_flag_path() {
  case "$1" in
    *"~"*) die "the hold flag path '$1' has a literal ~; it must be absolute" ;;
    /*) ;;
    *) die "the hold flag path '$1' is not absolute" ;;
  esac
  [ "$1" = "$2" ] || die "the hold flag path $1 is not $2, the path the orchestrators watch"
}

# flag_create <path> <promotion-id> <build> <reason>: record the flag, then
# create it exclusively (never replacing a file, directory or link at the
# path), then record that it exists. A journal that already records a flag
# refuses: a retry must never overwrite the digest of a flag it may own.
flag_create() {
  local path="$1" body tmp dg phase
  [ "$(journal_get '.flag // empty')" = "" ] || die "this promotion's journal already records a hold flag; stop for the owner"
  if [ -e "$path" ] || [ -L "$path" ]; then die "a hold flag already exists at $path; never replacing it"; fi
  body="$(jq -cn --arg by "${USER:-$(id -un)}" --arg reason "$4" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    --arg build "$3" --arg id "$2" '{by: $by, reason: $reason, started_at: $at, build: $build, promotion_id: $id}')"
  dg="$(printf '%s\n' "$body" | sha256sum | cut -d' ' -f1)"
  phase="$(journal_get '.phase // "hold"')" || exit 1
  journal_set "$phase" "$(jq -cn --arg p "$path" --arg id "$2" --arg d "$dg" \
    '{flag: {path: $p, promotion_id: $id, digest: $d, created: false}}')"
  tmp="$(mktemp "$(dirname "$path")/.flag.XXXXXX")" || die "cannot create a temporary flag beside $path"
  printf '%s\n' "$body" > "$tmp" && sync "$tmp" || { rm -f "$tmp"; die "cannot write the temporary flag"; }
  if ! ln -T "$tmp" "$path" 2>/dev/null; then
    rm -f "$tmp"
    die "a hold flag already exists at $path; never replacing it"
  fi
  rm -f "$tmp"
  sync "$(dirname "$path")" || die "cannot sync $(dirname "$path")"
  journal_set "$phase" '{"flag": {"created": true}}'
}

# flag_remove_own <path> <promotion-id>: remove the flag only when <path> is
# the one this promotion's journal recorded, it is a regular file carrying
# <promotion-id> and exactly the bytes this promotion wrote (read through one
# open descriptor), and the path still names that same file (device and
# inode) just before it is unlinked. A flag replaced by hand in the last
# instant between that check and the unlink is the residual window the
# exclusive-use decision covers.
flag_remove_own() {
  local path="$1" fd meta snap dg id
  [ "$path" = "$(journal_get '.flag.path // empty')" ] || die "$path is not the hold flag this promotion recorded; leaving it"
  [ -f "$path" ] && [ ! -L "$path" ] || die "no hold flag at $path to remove (or it is not a regular file)"
  exec {fd}< "$path" || die "cannot open the hold flag $path"
  # Identity plus size and change time, from the open file; the raw bytes
  # copied once and both the digest and the id read from that copy.
  meta="$(stat -L -c '%d:%i:%s:%Z.%z' "/proc/self/fd/$fd")"
  snap="$(mktemp)" || { exec {fd}<&-; die "cannot snapshot the hold flag"; }
  cat <&"$fd" > "$snap" || { rm -f "$snap"; exec {fd}<&-; die "cannot read the hold flag $path"; }
  dg="$(sha256sum < "$snap" | cut -d' ' -f1)"
  id="$(jq -r .promotion_id < "$snap" 2>/dev/null)"
  rm -f "$snap"
  if [ "$id" != "$2" ]; then
    exec {fd}<&-; die "the hold flag at $path is not this promotion's ($2); leaving it"
  fi
  if [ "$dg" != "$(journal_get .flag.digest)" ]; then
    exec {fd}<&-; die "the hold flag at $path changed since this promotion wrote it; leaving it"
  fi
  if [ "$(stat -c '%d:%i:%s:%Z.%z' "$path" 2>/dev/null)" != "$meta" ]; then
    exec {fd}<&-; die "the hold flag at $path was replaced or written while it was checked; leaving it"
  fi
  if ! rm -- "$path"; then
    exec {fd}<&-; die "cannot remove the hold flag $path"
  fi
  exec {fd}<&-
  sync "$(dirname "$path")" || die "cannot sync $(dirname "$path")"
}

# --- dev (dry-run only) -------------------------------------------------------------
# Dev's address is never taken from a setting. It is derived from the
# listening socket of the dev container's own `arbitron serve` (read through
# /proc), whose binary must hash to the approved digest. dev_bind records
# that server (DEV_PID, DEV_PORT, DEV_DIGEST), and every request goes through
# dev_req, which checks before and after it that the container's server is
# still that process, still runs the approved bytes and alone holds the port.

DOCKER="${PROMOTE_DOCKER:-docker}"
PROC="${ARB_PROC:-/proc}"
DEV_HOME=/home/arbitron
DEV_CONFIG="$DEV_HOME/.arbitron/config.yaml"
DEV_PID="" DEV_PORT="" DEV_DIGEST=""
# The dev container, by name until the preconditions bind its immutable id;
# from then on every inspect, stop and start names that id.
DEV_CTR=arbitron-dev

# dev_server_pid: the one `arbitron serve` among the children of the dev
# container's init.
dev_server_pid() {
  local init kids k a0 a1 found=""
  init="$("$DOCKER" inspect -f '{{.State.Pid}}' "$DEV_CTR" 2>/dev/null)" || die "cannot read the dev container's process"
  [[ "$init" =~ ^[1-9][0-9]*$ ]] || die "the dev container is not running"
  kids="$(cat "$PROC/$init"/task/*/children 2>/dev/null || true)"
  for k in $kids; do
    { IFS= read -r -d '' a0 && IFS= read -r -d '' a1; } < "$PROC/$k/cmdline" 2>/dev/null || continue
    if [ "$(basename "$a0")" = arbitron ] && [ "$a1" = serve ]; then
      [ -z "$found" ] || die "more than one arbitron serve in the dev container"
      found="$k"
    fi
  done
  [ -n "$found" ] || die "no arbitron serve process in the dev container"
  echo "$found"
}

# dev_server_is <pid> <digest>: <pid> shares this host's network namespace
# and its executable hashes to <digest> (the approved bytes, not whatever is
# staged now).
dev_server_is() {
  local ns
  ns="$(readlink "$PROC/$1/ns/net" 2>/dev/null)" && [ "$ns" = "$(readlink "$PROC/self/ns/net" 2>/dev/null)" ] ||
    die "the dev server is not in this host's network namespace"
  [ "$(sha256sum < "$PROC/$1/exe" 2>/dev/null | cut -d' ' -f1)" = "$2" ] ||
    die "the dev server's binary is not the approved build ($2)"
}

# dev_listen_port <pid>: the TCP port <pid> listens on that takes IPv4
# loopback (0.0.0.0, 127.0.0.1 or ::), held by no other socket. With PORT
# set (the rehearsal passes dev's port) it must be one of those; otherwise
# there must be exactly one.
dev_listen_port() {
  local f l inodes=" " ports p
  for f in "$PROC/$1"/fd/*; do
    l="$(readlink "$f" 2>/dev/null)" || continue
    case "$l" in "socket:["*"]") l="${l#socket:[}"; inodes+="${l%]} " ;; esac
  done
  ports="$(awk -v ino="$inodes" '
    FNR > 1 && $4 == "0A" { n = split($2, a, ":"); p = a[n]
      if (index(ino, " " $10 " ") == 0) other[p] = 1
      else if (a[1] == "00000000" || a[1] == "0100007F" || a[1] == "00000000000000000000000000000000") lo[p] = 1 }
    END { for (p in lo) if (!(p in other)) print p }' "$PROC/$1/net/tcp" "$PROC/$1/net/tcp6" 2>/dev/null)" ||
    die "cannot read the dev server's sockets"
  if [ -n "${PORT:-}" ]; then
    [[ "$PORT" =~ ^[1-9][0-9]{0,4}$ ]] || die "PORT '$PORT' is not a port"
    p="$(printf '%04X' "$PORT")"
    grep -qx "$p" <<< "$ports" || die "port $PORT is not held (only) by the dev container's arbitron serve"
    echo "$PORT"; return 0
  fi
  [ "$(grep -c . <<< "$ports")" = 1 ] || die "the dev server does not listen on exactly one loopback port held only by it"
  printf '%d\n' "0x$ports"
}

# dev_verify: the container's server is still DEV_PID, runs DEV_DIGEST and
# alone holds DEV_PORT.
dev_verify() {
  [ -n "$DEV_PID" ] || die "no dev server bound"
  [ "$( (dev_server_pid) 2>/dev/null)" = "$DEV_PID" ] || die "the dev server changed; not sending to it"
  dev_server_is "$DEV_PID" "$DEV_DIGEST"
  [ "$( (dev_listen_port "$DEV_PID") 2>/dev/null)" = "$DEV_PORT" ] || die "dev's port $DEV_PORT is no longer held only by its server"
}

# dev_api <method> <url> [body]: one request; prints "<http-code> <body>"
# (000 when there is no answer). Never through a proxy or a curl config.
dev_api() {
  local out code
  out="$(mktemp)"
  code="$(curl -q --noproxy '*' -sS -m 10 -o "$out" -w '%{http_code}' -X "$1" \
    ${3+-H 'Content-Type: application/json' --data-binary "$3"} "$2" 2>/dev/null)" || code="${code:-000}"
  printf '%s %s' "$code" "$(cat "$out")"; rm -f "$out"
}

# dev_req <method> <path> [body]: dev_api to the bound server, verified
# before and after.
dev_req() {
  local r
  dev_verify
  r="$(dev_api "$1" "http://127.0.0.1:$DEV_PORT$2" "${@:3}")"
  dev_verify
  printf '%s' "$r"
}

# dev_bind <sha> <digest>: find the dev container's server, require it to
# run <digest> and listen alone on one loopback port, record it, and require
# its health to report build <sha>'s version. Run it directly (not in a
# command substitution) so the binding stays; again after every start.
dev_bind() {
  local r v pid port
  pid="$(dev_server_pid)" || exit 1
  dev_server_is "$pid" "$2"
  port="$(dev_listen_port "$pid")" || exit 1
  DEV_PID="$pid" DEV_PORT="$port" DEV_DIGEST="$2"
  r="$(dev_req GET /api/v1/health)" || exit 1
  v="$(jq -r '.version // empty' <<< "${r#* }" 2>/dev/null)"
  [ "${r%% *}" = 200 ] || die "dev's server did not answer its health (${r%% *})"
  [ "$v" = "main-${1:0:12}" ] || die "dev's server reports version '$v', not build $1's (main-${1:0:12})"
}

# dev_endpoint <sha> <digest>: dev_bind, printing the endpoint.
dev_endpoint() { dev_bind "$1" "$2"; echo "http://127.0.0.1:$DEV_PORT"; }


# dev_container_ok: the dev container runs the image arbdev.sh picks (the
# local layer when <root>/local-image/Dockerfile exists), with its builds and
# home mounts bound to this root's.
dev_container_ok() {
  local want img src d
  if [ -f "$ARB_DEV_ROOT/local-image/Dockerfile" ]; then want=arbitron-dev-tools:local; else want=arbitron-dev-tools:latest; fi
  img="$("$DOCKER" inspect -f '{{.Config.Image}}' "$DEV_CTR" 2>/dev/null)" || die "cannot inspect the dev container"
  [ "$img" = "$want" ] || die "the dev container runs image '$img', not $want"
  for d in /opt/arbitron/builds:builds "$DEV_HOME:home"; do
    src="$("$DOCKER" inspect -f "{{range .Mounts}}{{if eq .Destination \"${d%%:*}\"}}{{.Source}}{{end}}{{end}}" "$DEV_CTR" 2>/dev/null)" ||
      die "cannot inspect the dev container's mounts"
    [ -n "$src" ] && { [ "$src" = "$ARB_DEV_ROOT/${d#*:}" ] || [ "$src" = "$(cd "$ARB_DEV_ROOT/${d#*:}" && pwd -P)" ]; } ||
      die "the dev container's ${d%%:*} mount is '$src', not this root's ${d#*:}"
  done
}

# yaml_db_path <config>: database.path from dev's config, strictly: one plain
# block `database:` section, one `  path:` line in it, a quoted or plain
# scalar. Anything else dies.
yaml_db_path() {
  local c="$1" body line
  body="$(cat -- "$c" 2>/dev/null)" || die "cannot read dev's config $c"
  [ "$(grep -ciE '^["\x27]?database["\x27]?[[:space:]]*:' <<< "$body" || true)" = 1 ] &&
    grep -qE '^database:[[:space:]]*(#.*)?$' <<< "$body" || die "$c has no single plain database: section"
  line="$(awk '/^database:[ \t]*(#.*)?$/ { d = 1; next } /^[^ \t#]/ { d = 0 } d && /^[ \t]+[^ \t#]/' <<< "$body")"
  [ "$(grep -c . <<< "$line")" = 1 ] && [[ "$line" == "  path:"* ]] || die "$c's database: section is not exactly one path line"
  line="${line#  path:}"; line="${line#"${line%%[![:space:]]*}"}"
  if [[ "$line" =~ ^\"([^\"\\]*)\"[[:space:]]*(#.*)?$ ]] || [[ "$line" =~ ^\'([^\']*)\'[[:space:]]*(#.*)?$ ]] ||
     [[ "$line" =~ ^([^[:space:]\"\'\#\&\*\!\|\>\{\[][^[:space:]]*)([[:space:]]+#.*)?[[:space:]]*$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  else
    die "$c's database.path is in a form this script does not parse"
  fi
}

# dev_database <pid>: the database the dev server <pid> uses. Its config is
# dev's own: `arbitron serve` with no arguments or exactly `--config
# $DEV_CONFIG` (as the image's entrypoint runs it), HOME the home mount, and
# no ARBITRON_CONFIG or ARBITRON_DATABASE* in its environment. The path in
# that config lies in the home mount; the file the server holds open on one
# of its descriptors is that host file (device and inode, read through the
# descriptor itself), and the path names it in the server's own view too.
# Prints {path, host, id} as JSON.
dev_database() {
  local pid="$1" args=() a env path host here there f held=""
  while IFS= read -r -d '' a; do args+=("$a"); done < "$PROC/$pid/cmdline" || true
  [ "${#args[@]}" -ge 2 ] || die "cannot read the dev server's command line"
  case "${#args[@]}:${args[*]:2}" in
    2:) ;;
    4:"--config $DEV_CONFIG") [ "${args[3]}" = "$DEV_CONFIG" ] || die "the dev server's --config is not $DEV_CONFIG" ;;
    3:"--config=$DEV_CONFIG") ;;
    *) die "the dev server is not a plain 'arbitron serve' with dev's config (${args[*]})" ;;
  esac
  env="$(tr '\0' '\n' < "$PROC/$pid/environ" 2>/dev/null)" || die "cannot read the dev server's environment"
  ! grep -qiE '^ARBITRON_(CONFIG|DATABASE)' <<< "$env" && grep -qx "HOME=$DEV_HOME" <<< "$env" &&
    [ "$(grep -c '^HOME=' <<< "$env")" = 1 ] || die "the dev server's environment chooses its own config, database or home"
  path="$(yaml_db_path "$ARB_DEV_ROOT/home/.arbitron/config.yaml")" || exit 1
  case "$path" in "$DEV_HOME"/*) ;; *) die "dev's database.path '$path' is not in the home mount ($DEV_HOME)" ;; esac
  case "$path/" in */../*|*/./*|*//*) die "dev's database.path '$path' is not a plain path" ;; esac
  host="$ARB_DEV_ROOT/home${path#"$DEV_HOME"}"
  here="$(stat -L -c %d:%i -- "$host" 2>/dev/null)" || die "cannot find dev's database at $host"
  for f in "$PROC/$pid"/fd/*; do [ "$(stat -L -c %d:%i -- "$f" 2>/dev/null)" = "$here" ] && held=1; done
  [ -n "$held" ] || die "the dev server does not hold $host open (replaced, or moved aside)"
  there="$(stat -L -c %d:%i -- "$PROC/$pid/root$path" 2>/dev/null)" && [ "$here" = "$there" ] ||
    die "the dev server's $path is another file than $host"
  jq -cn --arg p "$path" --arg h "$host" --arg i "$here" '{path: $p, host: $h, id: $i}'
}

# dev_nonterminal: the ids of dev's instances in a non-terminal state, read
# to the last page (dismissed ones included). Dies unless every page is a
# list of instances.
dev_nonterminal() {
  local off=0 r n
  while :; do
    r="$(dev_req GET "/api/v1/instances?includeDismissed=true&limit=100&offset=$off")" || exit 1
    [ "${r%% *}" = 200 ] || die "cannot list dev's instances (${r%% *})"
    n="$(jq -e 'if type == "array" and all(.[]; (.id | type == "string") and (.state | type == "string")) then length else error("bad") end' <<< "${r#* }" 2>/dev/null)" ||
      die "dev's instance list is not a list of instances"
    jq -r '.[] | select(.state | IN("completed", "failed", "cancelled") | not) | "\(.id) (\(.state))"' <<< "${r#* }"
    [ "$n" -ge 100 ] || return 0
    off=$((off + 100))
  done
}

# flag_absent <path>: no file, link or directory at <path>; a lookup that
# fails for any other reason dies (it is never taken as absent).
flag_absent() {
  local out
  if out="$(stat -c %F -- "$1" 2>&1)"; then die "a server flag already exists at $1; dev is held by someone else"; fi
  [[ "$out" == *"No such file or directory"* ]] || die "cannot look up the server flag $1"
}

PROBE_WF=ARB-promote-probe
# The probe's script: the script executor parses stdout as JSON.
PROBE_SCRIPT='#!/bin/sh
echo "{}"'

# dev_install_probe: ARB-promote-probe, a one-script-node workflow the
# rehearsal triggers while held, exists on dev with exactly its script:
# created when absent, its script (re)written when missing or different,
# never triggered here. A workflow of another shape refuses.
dev_install_probe() {
  local r code m
  r="$(dev_req GET "/api/v1/workflows/$PROBE_WF")" || exit 1; code="${r%% *}"
  case "$code" in
    200)
      jq -e '(.nodes | length) == 1 and .nodes[0].id == "probe" and .nodes[0].type == "script" and .nodes[0].config.scriptFile == "probe.sh"' <<< "${r#* }" >/dev/null 2>&1 ||
        die "dev's $PROBE_WF is not the one-script-node probe; fix or delete it by hand" ;;
    404)
      m='{"name":"ARB-promote-probe","description":"promote-prod.sh dry run: triggered while held, it must stay queued and complete once released. No LLM calls.","author":"promote-prod","inputs":[],"nodes":[{"id":"probe","type":"script","entrypoint":true,"label":"Probe","config":{"scriptFile":"probe.sh","timeoutSeconds":60}}],"edges":[]}'
      r="$(dev_req POST /api/v1/workflows "$m")" || exit 1
      [ "${r%% *}" = 201 ] || die "cannot create $PROBE_WF on dev (${r%% *})" ;;
    *) die "cannot look up $PROBE_WF on dev ($code)" ;;
  esac
  r="$(dev_req GET "/api/v1/workflows/$PROBE_WF/files/probe.sh")" || exit 1
  if [ "${r%% *}" != 200 ] || [ "${r#* }" != "$PROBE_SCRIPT" ]; then
    r="$(dev_req PUT "/api/v1/workflows/$PROBE_WF/files/probe.sh" "$PROBE_SCRIPT")" || exit 1
    [ "${r%% *}" = 200 ] || die "cannot write $PROBE_WF's script on dev (${r%% *})"
  fi
}

# dev_preconditions <rehearsal-id> <approved-digest>: before anything is held
# or stopped. This root's marker names the rehearsal; the build binds (its
# artifact and its canaries); the container, its server and endpoint are
# dev's own; no server flag; the database is bound by device and inode; no
# non-terminal instance; the probe workflow is in place. Records it all in
# the journal; prints the sha. Leaves dev bound (DEV_*).
dev_preconditions() {
  local id="$1" m="$ARB_DEV_ROOT/maintenance" sha dg db nt
  jq -e --arg id "$id" --arg r "$ARB_DEV_ROOT" '.rehearsal == $id and .root == $r' "$m" >/dev/null 2>&1 ||
    die "$m does not name rehearsal $id of this root (a foreign marker); nothing done"
  sha="$(jq -r .sha "$m")"
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || die "$m names no build"
  dg="$(bind_artifact "$ARB_DEV_ROOT/builds" "$sha" "$2")" || exit 1
  bind_canaries "$ARB_DEV_ROOT/builds" "$sha"
  DEV_CTR="$("$DOCKER" inspect -f '{{.Id}}' arbitron-dev 2>/dev/null)" && [[ "$DEV_CTR" =~ ^[0-9a-f]{64}$ ]] ||
    die "cannot read the dev container's id"
  dev_container_ok
  dev_bind "$sha" "$dg"
  flag_absent "$(dev_flag)"
  db="$(dev_database "$DEV_PID")" || exit 1
  nt="$(dev_nonterminal)" || exit 1
  [ -z "$nt" ] || die "dev has non-terminal instances the rehearsal did not create: $(tr '\n' ' ' <<< "$nt")"
  dev_install_probe
  journal_set precheck "$(jq -cn --arg id "$id" --arg sha "$sha" --arg dg "$dg" --argjson port "$DEV_PORT" --argjson db "$db" \
    --arg ctr "$DEV_CTR" '{rehearsal: $id, sha: $sha, digest: $dg, port: $port, db: $db, container: $ctr}')"
  echo "$sha"
}

# Drain spacing and patience (design: two clean sweeps at least 10 s apart by
# the clock, never by trusting sleep; 10 minutes to settle).
SWEEP_GAP=10
SWEEP_TIMEOUT=600
SWEEP_RETRY=5

dev_flag() { echo "$ARB_DEV_ROOT/home/.arbitron/server-hold"; }

# hold_report: dev's hold report, refused unless it is the full shape
# (server.go GetHold): held, configured and quiet booleans, walkers and
# turns lists, quiet_seconds a number, last_instance_update a string or null.
hold_report() {
  local r c
  r="$(dev_req GET /api/v1/system/hold)" || exit 1
  [ "${r%% *}" = 200 ] || { echo "no hold report (${r%% *})"; return 1; }
  jq -ce '(.held | type) == "boolean" and (.configured | type) == "boolean" and (.quiet | type) == "boolean" and
          (.walkers | type) == "array" and (.turns | type) == "array" and (.quiet_seconds | type) == "number" and
          has("last_instance_update") and
          (.last_instance_update == null or (.last_instance_update | type == "string" and
            test("\\A[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])\\z")))' <<< "${r#* }" >/dev/null 2>&1 ||
    { echo "a malformed hold report"; return 1; }
  # A well-spelled clock must also be a real date and time (no February 31).
  c="$(jq -r '.last_instance_update // empty' <<< "${r#* }")"
  [ -z "$c" ] || date -u -d "$c" >/dev/null 2>&1 || { echo "a malformed hold report (its clock is not a real time)"; return 1; }
  printf '%s' "${r#* }"
}

# dev_sweep: one observe-only sweep (it sends no pause or resume). The hold
# report is read before and after the instance list, and both must be held,
# configured, empty and quiet with the same last instance update, so an
# instance created while the list was read is never missed. Returns 0 when
# clean (also with no children of the server); 2, printing them, when an
# instance is non-terminal; 1, printing why, otherwise.
dev_sweep() {
  local a b nt kids
  a="$(hold_report)" || { echo "$a"; return 1; }
  nt="$( (dev_nonterminal) 2>&1)" || { echo "$nt"; return 1; }
  [ -z "$nt" ] || { echo "$nt"; return 2; }
  b="$(hold_report)" || { echo "$b"; return 1; }
  for r in "$a" "$b"; do
    jq -e '.held == true and .configured == true and .walkers == [] and .turns == [] and .quiet == true and .quiet_seconds >= 10' <<< "$r" >/dev/null ||
      { echo "the hold report is not held, configured, empty and quiet"; return 1; }
  done
  [ "$(jq -c .last_instance_update <<< "$a")" = "$(jq -c .last_instance_update <<< "$b")" ] ||
    { echo "an instance changed while the list was read"; return 1; }
  kids="$(cat "$PROC/$DEV_PID"/task/*/children 2>/dev/null)" || { echo "cannot read the server's child processes"; return 1; }
  [ -z "${kids//[[:space:]]/}" ] || { echo "the server has child processes ($kids)"; return 1; }
}

# dev_abort <id> <reason>: remove this rehearsal's flag (never anyone
# else's), sending no pause or resume, and die with <reason>.
dev_abort() {
  ( flag_remove_own "$(dev_flag)" "$1" ) || die "$2; and the flag could not be removed: stop for the owner"
  die "$2; the hold was released and nothing was stopped"
}

# dev_drain <id>: observe until two clean sweeps start at least SWEEP_GAP
# seconds apart by `date +%s`. A non-terminal instance aborts at once;
# anything else unclean is retried until SWEEP_TIMEOUT, then aborts; a
# server that changes aborts. Records the two sweep times.
dev_drain() {
  local start now t1="" why rc
  start="$(date +%s)"
  while :; do
    now="$(date +%s)"
    ( dev_verify ) 2>/dev/null || dev_abort "$1" "the dev server changed during the drain"
    rc=0; why="$(dev_sweep)" || rc=$?
    case "$rc" in
      0)
        if [ -n "$t1" ] && [ $((now - t1)) -ge "$SWEEP_GAP" ]; then
          journal_set drain "$(jq -cn --argjson a "$t1" --argjson b "$now" '{drain: {clean_at: [$a, $b]}}')"
          return 0
        fi
        [ -n "$t1" ] || t1="$now"
        sleep $((SWEEP_GAP - (now - t1) > 0 ? SWEEP_GAP - (now - t1) : 1)) ;;
      2) dev_abort "$1" "an instance started between the precheck and the hold: $(tr '\n' ' ' <<< "$why")" ;;
      *)
        t1=""
        [ $((now - start)) -lt "$SWEEP_TIMEOUT" ] || dev_abort "$1" "dev did not settle in $((SWEEP_TIMEOUT / 60)) minutes: $why"
        sleep "$SWEEP_RETRY" ;;
    esac
  done
}

# sqlite_ro <path>: a read-only SQLite URI for <path>, with the characters
# SQLite's URI parser would read (% ? #) and spaces percent-encoded.
sqlite_ro() {
  local p="$1"
  p="${p//%/%25}"; p="${p//\?/%3F}"; p="${p//#/%23}"; p="${p// /%20}"
  printf 'file:%s?mode=ro' "$p"
}

# dev_backup: back up the stopped dev database bound by the preconditions
# (same device and inode, checked before and after), read-only, then check
# the copy's integrity and that it has the source's migration set and
# instance count. Records them.
dev_backup() {
  local host id src m_src m_copy n_src n_copy
  host="$(journal_get .db.host)"; id="$(journal_get .db.id)"
  [ -e "$host" ] || die "the database $host is missing after the stop; nothing backed up"
  [ "$(stat -L -c %d:%i -- "$host")" = "$id" ] || die "the database at $host is not the file bound before the hold (replaced); nothing backed up"
  [ ! -e "$PROMOTE_DIR/backup.db" ] || die "a backup already exists in $PROMOTE_DIR"
  # An absolute source: the backup runs from another directory.
  case "$host" in /*) ;; *) host="${PWD%/}/$host" ;; esac
  src="$(sqlite_ro "$host")"
  # Run from the rehearsal's directory, so no host path enters SQLite's
  # dot-command parser.
  ( cd "$PROMOTE_DIR" && sqlite3 "$src" '.backup backup.db' ) || die "the backup of $host failed"
  [ "$(sqlite3 "$PROMOTE_DIR/backup.db" 'PRAGMA integrity_check')" = ok ] || die "the backup copy fails its integrity check"
  m_src="$(sqlite3 "$src" 'SELECT version FROM schema_migrations ORDER BY version' | paste -sd, -)" &&
    m_copy="$(sqlite3 "$PROMOTE_DIR/backup.db" 'SELECT version FROM schema_migrations ORDER BY version' | paste -sd, -)" &&
    n_src="$(sqlite3 "$src" 'SELECT count(*) FROM instances')" &&
    n_copy="$(sqlite3 "$PROMOTE_DIR/backup.db" 'SELECT count(*) FROM instances')" || die "cannot compare the backup with its source"
  # The source is still the bound file after the copy and every comparison.
  [ "$(stat -L -c %d:%i -- "$host")" = "$id" ] || die "the database at $host was replaced during the backup"
  [ "$m_src" = "$m_copy" ] && [ "$n_src" = "$n_copy" ] || die "the backup differs from its source (migrations or instance count)"
  journal_set backup "$(jq -cn --arg p "$PROMOTE_DIR/backup.db" --arg m "$m_copy" --argjson n "$n_copy" \
    '{backup: {path: $p, migrations: ($m | if . == "" then [] else split(",") | map(tonumber) end), instances: $n}}')"
}

# dry_run_steps <id>: after dev_preconditions (dev bound): hold dev (our
# flag, created exclusively), drain by observation only, stop the
# container, back up.
dry_run_steps() {
  local id="$1" sha init
  sha="$(journal_get .sha)"
  flag_create "$(dev_flag)" "$id" "$sha" "dev rehearsal $id"
  dev_drain "$id"
  journal_set stop '{"stop": {"sent": true}}'
  "$DOCKER" stop "$DEV_CTR" >/dev/null || die "docker stop failed; dev stays held"
  init="$("$DOCKER" inspect -f '{{.State.Pid}}' "$DEV_CTR" 2>/dev/null)" || die "cannot read the dev container after the stop"
  [ "$init" = 0 ] || die "the dev container did not stop; dev stays held"
  journal_set stopped '{"stop": {"done": true}}'
  dev_backup
}

HEALTH_WAIT=120
PROBE_WAIT=120

# dev_wait_bind <sha> <digest>: dev_bind, retried until it passes or
# HEALTH_WAIT seconds (by the clock) have gone.
dev_wait_bind() {
  local start
  start="$(date +%s)"
  until ( dev_bind "$1" "$2" ) 2>/dev/null; do
    [ $(( $(date +%s) - start )) -lt "$HEALTH_WAIT" ] || { dev_bind "$1" "$2"; die "dev did not become healthy"; }
    sleep 2
  done
  dev_bind "$1" "$2"
}

# hold_is <true|false>: dev's hold report is well formed, configured, and
# says held: <value>.
hold_is() {
  local r
  r="$(hold_report)" || return 1
  jq -e --argjson h "$1" '.held == $h and .configured == true' <<< "$r" >/dev/null
}

# rehearsal_record <id> <json-patch>: merge into rehearsals/<id>.json,
# written whole and renamed.
rehearsal_record() {
  local f="$ARB_DEV_ROOT/rehearsals/$1.json" cur
  mkdir -p "$ARB_DEV_ROOT/rehearsals"
  cur="$(cat "$f" 2>/dev/null || echo '{}')"
  jq -c --argjson p "$2" '. * $p' <<< "$cur" > "$f.tmp" && sync "$f.tmp" && mv -f "$f.tmp" "$f" || die "cannot write $f"
}

# dry_run_finish <id>: after the backup. Start dev (still held by our flag),
# bind its server again (the approved bytes, on the earlier port), and
# check, in order: held and configured; a valid fenced write refused with
# MAINTENANCE_HOLD; a trigger of the probe that stays queued. Record the
# build and migration set, release (remove our flag), confirm released, and
# pass only once the probe instance is seen completed, within the wait,
# with exactly one execution of its script node, succeeded. Prints a
# redacted summary.
dry_run_finish() {
  local id="$1" sha dg r code body probe start st n act t
  sha="$(journal_get .sha)"; dg="$(journal_get .digest)"
  journal_set start '{"start": {"sent": true}}'
  DEV_CTR="$(journal_get .container)"
  "$DOCKER" start "$DEV_CTR" >/dev/null || die "docker start failed; dev stays held"
  # The same container, still this root's image and mounts, before any request.
  dev_container_ok
  dev_wait_bind "$sha" "$dg"
  [ "$DEV_PORT" = "$(journal_get .port)" ] || die "dev came back on port $DEV_PORT, not its earlier endpoint; dev stays held"
  hold_is true || die "dev did not start held and configured; dev stays held"
  r="$(dev_req PUT "/api/v1/workflows/@lib/files/promote-probe.txt" "probe $id")" || exit 1; code="${r%% *}"; body="${r#* }"
  case "$code" in
    2??) die "a fenced write succeeded while held; dev stays held" ;;
    503) [ "$(jq -r '.code // empty' <<< "$body" 2>/dev/null)" = MAINTENANCE_HOLD ] ||
           die "the fenced write was refused with 503 but not MAINTENANCE_HOLD; dev stays held" ;;
    *) die "the fenced write was refused with $code, not 503 MAINTENANCE_HOLD; dev stays held" ;;
  esac
  r="$(dev_req POST "/api/v1/workflows/$PROBE_WF/trigger" '{}')" || exit 1; code="${r%% *}"; body="${r#* }"
  probe="$(jq -r 'select(.state == "queued") | .instanceId // empty' <<< "$body" 2>/dev/null)"
  [ "$code" = 202 ] && [[ "$probe" =~ ^[0-9a-f-]{36}$ ]] || die "a trigger while held did not stay queued ($code); dev stays held"
  r="$(dev_req GET "/api/v1/instances/$probe")" || exit 1
  [ "${r%% *}" = 200 ] && [ "$(jq -r .state <<< "${r#* }" 2>/dev/null)" = queued ] ||
    die "the probe instance $probe did not stay queued while held; dev stays held"
  journal_set released "$(jq -cn --arg p "$probe" '{probe: $p}')"
  rehearsal_record "$id" "$(jq -cn --arg id "$id" --arg sha "$sha" --arg dg "$dg" --arg p "$probe" \
    --argjson m "$(journal_get '.backup.migrations')" \
    '{rehearsal: $id, sha: $sha, digest: $dg, migrations: $m, probe: $p, pass: false}')"
  flag_remove_own "$(dev_flag)" "$id"
  hold_is false || die "dev did not release after the flag was removed"
  start="$(date +%s)"
  while :; do
    r="$(dev_req GET "/api/v1/instances/$probe")" || exit 1; t="$(date +%s)"
    st=""
    [ "${r%% *}" = 200 ] && [ "$(jq -r '.id // empty' <<< "${r#* }" 2>/dev/null)" = "$probe" ] &&
      st="$(jq -r '.state // empty' <<< "${r#* }" 2>/dev/null)"
    [ $((t - start)) -le "$PROBE_WAIT" ] || die "the probe instance $probe did not complete in ${PROBE_WAIT}s (last: ${st:-no answer})"
    case "$st" in
      completed) break ;;
      failed|cancelled) die "the probe instance $probe ended $st" ;;
    esac
    sleep 2
  done
  r="$(dev_req GET "/api/v1/instances/$probe/trace")" || exit 1
  n="$(jq -c '[.[] | select(.nodeId == "probe")] | map(.status)' <<< "${r#* }" 2>/dev/null)"
  [ "${r%% *}" = 200 ] && [ "$n" = '["succeeded"]' ] ||
    die "the probe instance $probe completed without exactly one succeeded execution of its script node"
  act="$(jq -r .activation "$ARB_DEV_ROOT/builds/active.json")"
  rehearsal_record "$id" "$(jq -cn --arg a "$act" --arg at "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{pass: true, activation: $a, completed_at: $at}')"
  journal_set passed '{}'
  printf 'Dev rehearsal %s of build %s (digest %s): held, drained by observation, stopped and backed up (%s migrations, %s instances); restarted held: a fenced write was refused with MAINTENANCE_HOLD and a trigger stayed queued; released, and the queued probe completed. Pass.\n' \
    "$id" "${sha:0:12}" "${dg:0:12}" "$(journal_get '.backup.migrations | length')" "$(journal_get .backup.instances)"
}

# dev_container_lock: the per-user container lock arbdev.sh takes (from the
# account's home in the password database; ARB_DEV_CONTAINER_LOCK for tests).
dev_container_lock() {
  local h
  if [ -n "${ARB_DEV_CONTAINER_LOCK:-}" ]; then echo "$ARB_DEV_CONTAINER_LOCK"; return 0; fi
  h="$(getent passwd "$(id -u)" | cut -d: -f6)"
  case "$h" in /?*) echo "$h/.arbitron-dev.container.lock" ;; *) die "no home directory for uid $(id -u)" ;; esac
}

# held_on <fd> <path>: descriptor <fd> is open on <path>, and <path>'s lock
# is held (a fresh descriptor cannot take it): the rehearsal's wrapper holds
# it, and we inherited it.
held_on() {
  local fd
  local a b
  a="$(stat -L -c %d:%i "/proc/$$/fd/$1" 2>/dev/null)" && b="$(stat -L -c %d:%i -- "$2" 2>/dev/null)" && [ "$a" = "$b" ] || return 1
  exec {fd}> "$2" || return 1
  if flock -n "$fd"; then exec {fd}>&-; return 1; fi
  exec {fd}>&-
}

# rehearsal_contract <id>: called as `arbdev.sh rehearse` calls it: this
# root's marker names the rehearsal and our parent as its wrapper, and dev's
# root lock and the container lock are open, held, on descriptors 9 and 7.
rehearsal_contract() {
  jq -e --arg id "$1" --arg r "$ARB_DEV_ROOT" --argjson pp "$PPID" \
    '.rehearsal == $id and .root == $r and .wrapper_pid == $pp' "$ARB_DEV_ROOT/maintenance" >/dev/null 2>&1 ||
    die "this root's marker does not name rehearsal $1 with our parent as its wrapper; run me from arbdev.sh rehearse"
  held_on 9 "$ARB_DEV_ROOT/.arbdev.lock" || die "dev's root lock is not held on descriptor 9; run me from arbdev.sh rehearse"
  held_on 7 "$(dev_container_lock)" || die "the container lock is not held on descriptor 7; run me from arbdev.sh rehearse"
}

# take_lock: one run, dry-run or recover at a time, never waiting. It uses
# descriptor 6: a dev rehearsal passes dev's locks in on 9 and 7.
take_lock() {
  mkdir -p "$PROMOTE_ROOT"
  exec 6> "$PROMOTE_ROOT/.promote.lock"
  flock -n 6 || die "another promotion holds $PROMOTE_ROOT/.promote.lock"
}

# in_transient_unit: this process runs inside the transient unit
# $TRANSIENT_UNIT (systemd-run), so a closed terminal cannot strand a stopped
# server: our cgroup is that unit's, and systemd reports the unit transient
# with our invocation id (a persistent unit of the same name is not enough).
in_transient_unit() {
  local show
  [[ "${INVOCATION_ID:-}" =~ ^[0-9a-f]{32}$ ]] || return 1
  [ "$(sed -n 's#^0::.*/##p' "${PROMOTE_CGROUP:-/proc/self/cgroup}" 2>/dev/null)" = "$TRANSIENT_UNIT" ] || return 1
  show="$("$SYSTEMCTL" show "$TRANSIENT_UNIT" -p Transient -p InvocationID 2>/dev/null)" || return 1
  grep -qx 'Transient=yes' <<< "$show" && grep -qx "InvocationID=$INVOCATION_ID" <<< "$show"
}

# dry_run <rehearsal-id> <approved-digest>: the dev rehearsal, inside
# `arbdev.sh rehearse` (which holds dev's locks and markers): its own journal,
# the tools, the preconditions, the steps and the finish.
dry_run() {
  [[ "$1" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] || die "--rehearsal must be the rehearsal's id (a uuid)"
  [ -n "${ARB_DEV_ROOT:-}" ] && [ -d "$ARB_DEV_ROOT" ] || die "ARB_DEV_ROOT is not dev's root; run me from arbdev.sh rehearse"
  rehearsal_contract "$1"
  # The journal lives where `arbdev.sh rehearse --recover` reads it.
  export PROMOTE_DIR="$ARB_DEV_ROOT/rehearsals/$1"
  [ ! -e "$PROMOTE_DIR" ] || die "rehearsal $1 already has a journal at $PROMOTE_DIR; never reused"
  mkdir -p "$PROMOTE_DIR"
  bind_tools
  dev_preconditions "$1" "$2" > /dev/null
  dry_run_steps "$1"
  dry_run_finish "$1"
}

main() {
  [ $# -ge 1 ] || usage
  local cmd="$1"; shift
  case "$cmd" in run|dry-run|recover|watch) ;; *) usage ;; esac
  local target="" approve="" first="" rehearsal="" foreground=0 seen=" " opt
  while [ $# -gt 0 ]; do
    opt="$1"
    case "$opt" in --target|--approve|--first-promotion|--change-set|--rehearsal|--foreground) ;; *) usage ;; esac
    # Any prod target refuses at once, before anything else is looked at.
    if [ "$opt" = --target ] && [ "${2:-}" = prod ]; then refuse_prod; fi
    case "$seen" in *" $opt "*) die "$opt given more than once" ;; esac
    seen="$seen$opt "
    case "$opt" in
      --foreground) foreground=1; shift; continue ;;
      --change-set) die "a change set was given; this version promotes builds only (change set steps are the next version)" ;;
    esac
    [ $# -ge 2 ] || die "$opt needs a value"
    case "$opt" in
      --target) target="$2" ;;
      --approve) approve="$2" ;;
      --first-promotion) first="$2" ;;
      --rehearsal) rehearsal="$2" ;;
    esac
    shift 2
  done
  case "$target" in
    dev) [ "$cmd" = dry-run ] || die "target dev takes only dry-run" ;;
    disposable:/?*) [ "$cmd" != dry-run ] || die "dry-run takes only target dev" ;;
    *) die "unknown target '$target' (prod, dev or disposable:<absolute dir>)" ;;
  esac
  if [ "$foreground" != 1 ] && ! in_transient_unit; then
    die "run me inside the transient unit: systemd-run --unit=${TRANSIENT_UNIT%.service} ... (or --foreground, for tests and dev only)"
  fi
  take_lock
  if [ "$cmd" = dry-run ]; then
    dry_run "$rehearsal" "$approve"
    return 0
  fi
  : "$first"
  die "$cmd: not implemented yet"
}

# Executed, not sourced (the tests source it for its functions).
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  set -euo pipefail
  main "$@"
fi
