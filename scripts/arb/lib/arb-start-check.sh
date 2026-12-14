#!/bin/sh
# arb-start-check.sh: ARB-slice's start binding, run right after init and
# before any doer (docs/designs/2026-12-03-arb-epic.md, "Child inputs"). An
# epic dispatcher checks these before it spawns the slice; the child checks
# them again on the commit it actually started from.
#
#   arb-start-check.sh --init-key <key> --slice-key <key>
#                      --expect-plan-sha256 <sha256|''>
#                      --expect-plan-path <repo-relative path|''>
#                      --expect-ancestors <sha,sha,...|''>
#                      --expect-fresh <true|false|''>
#
# Every flag is required, once; an empty value turns its check off (a
# standalone ARB-slice run passes them all empty), so a check is never skipped
# by leaving a flag out or repeating it. The plan hash and path come together.
#   fresh       with true: init.resumed is false (the attempt branch did not
#               exist when the child cloned).
#   ancestors   every listed id names a commit object itself (never a tag
#               that peels to one) that is an ancestor of init.base_sha (the
#               plans merge and each dependency's merge).
#   plan        all of: the approved plan record of this run (slice-check.sh,
#               named by the slice's plan_sha256, trust.sh arb_load_plan) has
#               the epic's hash and names the expected path in the work tree;
#               and the regular-file blob committed at that literal path in
#               init.base_sha hashes to the epic's hash too. The approved copy
#               alone is not enough: it was read from the filesystem.
#
# PLACEMENT: ARB-slice runs this after init and its first slice-check, and
# before any doer node. At that point no doer has written to the variable
# snapshot, and the run holds exactly one approval record, so the slice's
# plan_sha256 cannot name an earlier approval (RESIDUAL-RISKS.md entry 2 is
# the general case, after doers have run).
#
# TRUSTED (trust.sh): the arguments (manifest, mapped from the parent's
# trusted state), the init output at --init-key and the plan record.
#
# stdout: {verdict: ok|mismatch, checked: [...], mismatches: [{check,
#   detail}]}. Exit 0 for ok and mismatch (the workflow routes on verdict).
# Exit 2: bad input (nothing printed). Exit 1: the trusted state is missing
# or unsafe.
# shellcheck disable=SC2153 # INIT_* and TR are set by trust.sh
set -eu

die() { echo "arb-start-check: $*" >&2; exit 2; }
fail() { echo "arb-start-check: $*" >&2; exit 1; }

HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=/dev/null # trust.sh, a sibling; checked on its own
. "$HERE/trust.sh"

INIT_KEY="" SLICE_KEY="" HAVE_IK="" HAVE_SK=""
EP="" EPATH="" EA="" EF=""
HAVE_EP="" HAVE_EPATH="" HAVE_EA="" HAVE_EF=""
once() { [ -z "$1" ] || die "$2 given twice"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --init-key) [ $# -ge 2 ] || die "$1 needs a key"; once "$HAVE_IK" "$1"; INIT_KEY="$2"; HAVE_IK=1; shift ;;
    --slice-key) [ $# -ge 2 ] || die "$1 needs a key"; once "$HAVE_SK" "$1"; SLICE_KEY="$2"; HAVE_SK=1; shift ;;
    --expect-plan-sha256) [ $# -ge 2 ] || die "$1 needs a value (may be empty)"; once "$HAVE_EP" "$1"; EP="$2"; HAVE_EP=1; shift ;;
    --expect-plan-path) [ $# -ge 2 ] || die "$1 needs a value (may be empty)"; once "$HAVE_EPATH" "$1"; EPATH="$2"; HAVE_EPATH=1; shift ;;
    --expect-ancestors) [ $# -ge 2 ] || die "$1 needs a value (may be empty)"; once "$HAVE_EA" "$1"; EA="$2"; HAVE_EA=1; shift ;;
    --expect-fresh) [ $# -ge 2 ] || die "$1 needs a value (may be empty)"; once "$HAVE_EF" "$1"; EF="$2"; HAVE_EF=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done
[ -n "$INIT_KEY" ] || die "--init-key not given"
[ -n "$SLICE_KEY" ] || die "--slice-key not given"
[ -n "$HAVE_EP" ] || die "--expect-plan-sha256 not given (pass '' to turn the check off)"
[ -n "$HAVE_EPATH" ] || die "--expect-plan-path not given (pass '' to turn the check off)"
[ -n "$HAVE_EA" ] || die "--expect-ancestors not given (pass '' to turn the check off)"
[ -n "$HAVE_EF" ] || die "--expect-fresh not given (pass '' to turn the check off)"

# Whole-value checks: a line-oriented grep would pass one good line of many.
if [ -n "$EP" ]; then
  case "$EP" in *[!0-9a-f]*) die "--expect-plan-sha256 must be 64 lowercase hex digits" ;; esac
  [ "${#EP}" -eq 64 ] || die "--expect-plan-sha256 must be 64 lowercase hex digits"
fi
if { [ -n "$EP" ] && [ -z "$EPATH" ]; } || { [ -z "$EP" ] && [ -n "$EPATH" ]; }; then
  die "--expect-plan-sha256 and --expect-plan-path are both set or both empty"
fi
if [ -n "$EPATH" ]; then
  # A plain repo-relative path of printable characters: no absolute path,
  # no empty, "." or ".." component, no backslash.
  # Byte by byte (tr, not grep: grep never sees a newline, its record
  # separator). Command substitution strips only wc's own output.
  [ "$(printf '%s' "$EPATH" | LC_ALL=C tr -d ' -~' | wc -c)" -eq 0 ] ||
    die "--expect-plan-path holds a control or non-ASCII character"
  case "$EPATH" in /*|*\\*) die "--expect-plan-path must be a plain relative path" ;; esac
  case "/$EPATH/" in *//*|*/./*|*/../*) die "--expect-plan-path must be a plain relative path" ;; esac
fi
ANCESTORS=""
if [ -n "$EA" ]; then
  case "$EA" in *[!0-9a-f,]*) die "--expect-ancestors must be full commit ids, comma-separated" ;; esac
  case ",$EA," in *,,*) die "--expect-ancestors has an empty entry" ;; esac
  ANCESTORS="$(printf '%s' "$EA" | tr ',' ' ')"
  for _a in $ANCESTORS; do
    [ "${#_a}" -eq 40 ] || [ "${#_a}" -eq 64 ] || die "--expect-ancestors entry is not a full commit id: $_a"
  done
fi
case "$EF" in ''|true|false) ;; *) die "--expect-fresh must be true, false or empty" ;; esac

IN="$(tr '\000' '\001')"
printf '%s' "$IN" | jq -se 'length == 1 and (.[0] | type) == "object"' >/dev/null 2>&1 ||
  die "stdin is not exactly one JSON object"

arb_trusted_root || fail "$ARB_ERR"
arb_load_init "$IN" "$INIT_KEY" || fail "$ARB_ERR"
TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

export GIT_LITERAL_PATHSPECS=1
SYNCED=""
sync_once() { [ -n "$SYNCED" ] || { arb_sync || fail "$ARB_ERR"; SYNCED=1; }; }

# base_is_commit: the init base is itself a commit (never a tag peeled to
# one) in the trusted repo; anything else is trusted state gone wrong.
base_is_commit() {
  case "$(objinfo "$INIT_BASE")" in
    "commit "*) ;;
    *) fail "the init base $INIT_BASE is not a commit in the trusted repo" ;;
  esac
}

# objinfo <id>: "<type> <size>" of exactly that object, never peeled, or
# "missing". Fails closed (exit 1) when git cannot answer or answers for
# another object.
objinfo() {
  # Captured to a file: command substitution would strip trailing newlines
  # and hide a blank record or a missing terminator.
  printf '%s\n' "$1" | tg cat-file --batch-check='%(objectname) %(objecttype) %(objectsize)' > "$TMP/oi" 2>/dev/null ||
    fail "cannot look up $1 in the trusted repo"
  # No NUL either: the shell would drop it while loading the reply.
  [ "$(wc -l < "$TMP/oi")" -eq 1 ] && [ "$(tail -c 1 "$TMP/oi" | od -An -c | tr -d ' ')" = '\n' ] &&
    [ "$(tr -cd '\000' < "$TMP/oi" | wc -c)" -eq 0 ] ||
    fail "unexpected answer looking up $1 in the trusted repo"
  _oi="$(cat "$TMP/oi")"
  # Exactly one record for exactly this id: "missing", or a known type and a
  # decimal size. Anything else (extra fields or records, another id, an
  # unknown type, no size) is not an answer.
  [ "$_oi" = "$(printf '%s' "$_oi" | head -n 1)" ] || fail "unexpected answer looking up $1 in the trusted repo"
  [ "$_oi" = "$1 missing" ] && { echo missing; return 0; }
  _rest="${_oi#"$1 "}"
  [ "$_rest" != "$_oi" ] || fail "unexpected answer looking up $1 in the trusted repo"
  _type="${_rest%% *}" _size="${_rest#* }"
  case "$_type" in commit|tree|blob|tag) ;; *) fail "unexpected answer looking up $1 in the trusted repo" ;; esac
  case "$_size" in ''|*[!0-9]*) fail "unexpected answer looking up $1 in the trusted repo" ;; esac
  echo "$_type $_size"
}

CHECKED="" MIS="[]"
mismatch() { MIS="$(printf '%s' "$MIS" | jq -c --arg c "$1" --arg d "$2" '. + [{check: $c, detail: $d}]')"; }

if [ "$EF" = true ]; then
  CHECKED="$CHECKED fresh"
  # Only an explicit false is fresh: a missing or odd flag is not. A lookup
  # or jq that fails is never read as "not fresh".
  _io="$(arb_getpath "$IN" "$INIT_KEY")" || fail "cannot read the init output"
  _rc=0
  printf '%s' "$_io" | jq -e '.resumed == false' >/dev/null 2>&1 || _rc=$?
  case "$_rc" in
    0) ;;
    1) mismatch fresh "the attempt branch already existed when the child started (init.resumed is not false)" ;;
    *) fail "cannot read init.resumed" ;;
  esac
fi

if [ -n "$ANCESTORS" ]; then
  CHECKED="$CHECKED ancestors"
  sync_once
  base_is_commit
  # The repository's id width, from the commit arb_sync already verified.
  OIDLEN="${#ARB_HEAD}"
  case "$OIDLEN" in 40|64) ;; *) fail "the trusted repo's HEAD is not a full commit id" ;; esac
  MISSING=""
  for _a in $ANCESTORS; do
    # The id must itself be a commit: cat-file -t never peels a tag.
    if [ "${#_a}" -ne "$OIDLEN" ]; then
      MISSING="$MISSING $_a"
      continue
    fi
    # --batch-check names a missing object explicitly ("<id> missing") and
    # fails only when git itself cannot answer; its type is never peeled.
    _t="$(objinfo "$_a")"
    case "$_t" in
      "commit "*) ;;
      missing|"tag "*|"tree "*|"blob "*) MISSING="$MISSING $_a"; continue ;;
      *) fail "unexpected answer looking up $_a in the trusted repo" ;;
    esac
    # 0 is an ancestor, 1 is not; anything else is a history git could not
    # read, which is never reported as a mismatch.
    _rc=0
    tg merge-base --is-ancestor "$_a" "$INIT_BASE" 2>/dev/null || _rc=$?
    case "$_rc" in
      0) ;;
      1) MISSING="$MISSING $_a" ;;
      *) fail "cannot read the history between $_a and the base $INIT_BASE" ;;
    esac
  done
  [ -z "$MISSING" ] || mismatch ancestors "not on the history of the base $INIT_BASE:$MISSING"
fi

if [ -n "$EP" ]; then
  CHECKED="$CHECKED plan"
  _sl="$(arb_getpath "$IN" "$SLICE_KEY")" || fail "cannot read the slice output"
  arb_load_plan "$_sl" "$TMP" || fail "$ARB_ERR"
  sync_once
  base_is_commit
  PLANWHY=""
  if [ "$PLAN_SHA" != "$EP" ]; then
    PLANWHY="the approved plan is $PLAN_SHA, the epic approved $EP"
  else
    # jq -e: 0 true, 1 false; anything else is an error, never a mismatch.
    _rc=0
    jq -e --arg p "$INIT_WORK/$EPATH" '.plan_file == $p' "$TMP/plan.json" >/dev/null 2>&1 || _rc=$?
    case "$_rc" in
      0) ;;
      1) PLANWHY="the approval record is not for $EPATH" ;;
      *) fail "cannot read the approval record" ;;
    esac
  fi
  if [ -n "$PLANWHY" ]; then
    :
  else
    # Exactly one entry at the literal path, a regular file, its blob
    # size-checked before it is read.
    tg ls-tree -z --full-tree "$INIT_BASE" -- "$EPATH" > "$TMP/entry.z" 2>/dev/null ||
      fail "cannot read the tree of the base $INIT_BASE"
    # Empty is an absent path. Otherwise exactly one record: one NUL, at the
    # end, and no newline (the expected path is printable, so a listing of it
    # holds none).
    ENTRY=""
    if [ -s "$TMP/entry.z" ]; then
      [ "$(tr -cd '\000' < "$TMP/entry.z" | wc -c)" -eq 1 ] &&
        [ "$(tail -c 1 "$TMP/entry.z" | od -An -tx1 | tr -d ' ')" = 00 ] &&
        [ "$(wc -l < "$TMP/entry.z")" -eq 0 ] ||
        fail "unexpected tree listing at $EPATH in the base"
      ENTRY="$(tr -d '\000' < "$TMP/entry.z")"
    fi
    # "<mode> <type> <id>\t<path>": a nonempty entry without that exact
    # shape is not a listing git should give, and fails closed.
    OID=""
    if [ -n "$ENTRY" ]; then
      case "$ENTRY" in *"	"*) ;; *) fail "unexpected tree listing at $EPATH in the base" ;; esac
      _hdr="${ENTRY%%	*}" _path="${ENTRY#*	}"
      _mode="${_hdr%% *}" _r="${_hdr#* }"
      _type="${_r%% *}" _id="${_r#* }"
      case "$_id" in *[!0-9a-f]*|'') fail "unexpected tree listing at $EPATH in the base" ;; esac
      [ "${#_id}" -eq "${#ARB_HEAD}" ] || fail "unexpected tree listing at $EPATH in the base"
      [ "$_path" = "$EPATH" ] || fail "unexpected tree listing at $EPATH in the base"
      # A known git entry: a file is read; a symlink, directory or submodule
      # at the path is a routed mismatch; any other header is malformed.
      case "$_mode $_type" in
        "100644 blob"|"100755 blob") OID="$_id" ;;
        "120000 blob"|"040000 tree"|"160000 commit") ;;
        *) fail "unexpected tree listing at $EPATH in the base" ;;
      esac
    fi
    if [ -z "$OID" ]; then
      PLANWHY="no regular file at $EPATH in the base $INIT_BASE"
    else
      # The entry's own object, never peeled: a tag here is not a file.
      _info="$(objinfo "$OID")"
      case "$_info" in
        "blob "*) SIZE="${_info#blob }"
                  case "$SIZE" in ''|*[!0-9]*) fail "git reported no size for the plan at the base" ;; esac ;;
        missing) fail "the plan's blob at the base is missing from the trusted repo" ;;
        *) PLANWHY="the entry at $EPATH in the base names a ${_info%% *}, not a file" ;;
      esac
    fi
    if [ -n "$PLANWHY" ]; then
      :
    elif [ "${#SIZE}" -gt 7 ] || [ "$SIZE" -gt 2097152 ]; then
      # Over seven digits is over the cap, and never reaches shell arithmetic.
      PLANWHY="the plan at $EPATH in the base is over 2 MiB"
    else
      tg cat-file blob "$OID" > "$TMP/base-plan.md" || fail "cannot read the plan at the base"
      _bh="$(arb_sha256 < "$TMP/base-plan.md")" || fail "cannot hash the plan at the base"
      # The digest is checked, not trusted: a failed hasher in a pipe can
      # still return success with nothing on stdout.
      case "$_bh" in *[!0-9a-f]*|'') fail "cannot hash the plan at the base" ;; esac
      [ "${#_bh}" -eq 64 ] || fail "cannot hash the plan at the base"
      [ "$_bh" = "$EP" ] || PLANWHY="the plan committed at $EPATH in the base hashes to $_bh, the epic approved $EP"
    fi
  fi
  [ -z "$PLANWHY" ] || mismatch plan "$PLANWHY"
fi

jq -n --arg checked "$CHECKED" --argjson mis "$MIS" '
  {verdict: (if ($mis | length) == 0 then "ok" else "mismatch" end),
   checked: ($checked | split(" ") | map(select(length > 0))),
   mismatches: $mis}'
