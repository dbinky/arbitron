#!/bin/sh
# install-lib.sh: installs scripts/arb/lib/* into the run owner's PRIVATE
# library as @lib/arb/<file>, on the Arbitron server at --base-url.
#
#   install-lib.sh --base-url <http(s)://host[:port]> [--dry-run] [--lib-dir <dir>]
#                  [--source-repo <dir>] [--from-ref <ref>]
#
# FIRST it installs the tools the ARB scripts trust into the trusted root
# (${ARB_TRUSTED_ROOT:-$HOME/.arbitron/arb}/bin, outside every workspace),
# each taken from <ref> (default refs/heads/main; replace refs never apply) of the source repo (default: the repo
# this script is in), never from the checked-out files:
#   bin/redaction-check.sh   scripts/ops/redaction-check.sh (finalize-pr.sh)
#   bin/tamper-gate.sh       samples/_lib/tamper-gate.sh (tamper-gate.sh's
#                            default shared gate)
#   bin/docs-paths.sh        scripts/ops/docs-paths.sh (the docs-only
#                            classifier CI uses; epic-dispatch.sh)
# and, when --base-url is loopback (http://127.0.0.1|[::1]:<port>,
# no path), records <base-url>/api/v1 as the trusted root's api-url: the
# server the ARB scripts read (trust.sh arb_api_url). Any other base URL
# leaves api-url as it was.
# A ref without them fails before anything is sent.
#
# Library files are written through the REST file routes, which serve the
# exact workflow name @lib: one
#   PUT <base-url>/api/v1/workflows/@lib/files/arb/<file>?scope=private
# per file, the file's raw bytes as the body. The scope is always sent
# explicitly as private; this script never writes the shared library (that is
# admin-only, audited, and reaches prod only through promotion).
#
# Auth: ARBITRON_TOKEN, if set, is sent as "Authorization: Bearer ..." from a
# private header file (never on the command line). Local mode needs none.
#
# --dry-run lists what would be written and sends nothing.
# --lib-dir overrides the source directory (default: lib/ next to this script).
# The library is flat: a subdirectory or a file name outside [A-Za-z0-9._-]
# is refused before anything is sent.
#
# Exit 0: every file written (or listed). Exit 1: a trusted tool missing at
# the ref, curl missing, the server refused, or a write failed (it stops at
# the first failure). Exit 2: usage.
set -eu

die() { echo "install-lib: $*" >&2; exit 2; }
fail() { echo "install-lib: $*" >&2; exit 1; }

BASE_URL=""
DRY=false
LIB_DIR="$(cd "$(dirname "$0")" && pwd)/lib"
SRC_REPO="$(cd "$(dirname "$0")/../.." && pwd)"
FROM_REF=refs/heads/main
REF_GIVEN=false
while [ $# -gt 0 ]; do
  case "$1" in
    --base-url) [ $# -ge 2 ] || die "--base-url needs a URL"; BASE_URL="$2"; shift ;;
    --dry-run) DRY=true ;;
    --lib-dir) [ $# -ge 2 ] || die "--lib-dir needs a directory"; LIB_DIR="$2"; shift ;;
    --source-repo) [ $# -ge 2 ] || die "--source-repo needs a directory"; SRC_REPO="$2"; shift ;;
    --from-ref) [ $# -ge 2 ] || die "--from-ref needs a ref"; FROM_REF="$2"; REF_GIVEN=true; shift ;;
    *) die "unknown argument: $1 (usage: install-lib.sh --base-url URL [--dry-run])" ;;
  esac
  shift
done

[ -n "$BASE_URL" ] || die "--base-url is required"
ARG_URL="$BASE_URL"
# shellcheck source=SCRIPTDIR/lib/trust.sh
. "$(cd "$(dirname "$0")" && pwd)/lib/trust.sh"
printf '%s' "$BASE_URL" | grep -qE '^https?://[^/[:space:]]+(/[^[:space:]]*)?$' ||
  die "--base-url must be http(s)://host[:port][/path] without spaces: $BASE_URL"
while :; do case "$BASE_URL" in */) BASE_URL="${BASE_URL%/}" ;; *) break ;; esac; done
FILES_URL="$BASE_URL/api/v1/workflows/@lib/files"

[ -d "$LIB_DIR" ] || die "lib dir not found: $LIB_DIR"
TMP="$(mktemp -d)"
trap 'trap "" HUP INT TERM; rm -rf "$TMP"' EXIT
trap 'exit 1' HUP INT TERM

: > "$TMP/files"
for f in "$LIB_DIR"/* "$LIB_DIR"/.[!.]*; do
  [ -e "$f" ] || continue
  n="$(basename "$f")"
  [ -f "$f" ] || die "the library is flat; not a regular file: $n"
  case "$n" in
    *[!A-Za-z0-9._-]*|.*) die "unsafe library file name: $n" ;;
  esac
  printf '%s\n' "$n" >> "$TMP/files"
done
sort -o "$TMP/files" "$TMP/files"
[ -s "$TMP/files" ] || fail "nothing to install in $LIB_DIR"

case "$FROM_REF" in ''|-*) die "--from-ref must not be empty or begin with '-'" ;; esac
TRUSTED="${ARB_TRUSTED_ROOT:-${HOME:-}/.arbitron/arb}"
case "$TRUSTED" in /?*) ;; *) die "the trusted root must be an absolute path: $TRUSTED" ;; esac
TOOLS="redaction-check.sh=scripts/ops/redaction-check.sh tamper-gate.sh=samples/_lib/tamper-gate.sh docs-paths.sh=scripts/ops/docs-paths.sh"
API_URL=""
# Judged on the argument as given (before any slash is trimmed): exactly
# http://<loopback>:<port>, one line, port 1-65535.
if arb_loopback_api "$ARG_URL/api/v1"; then
  API_URL="$ARG_URL/api/v1"
fi
srcgit() { GIT_NO_REPLACE_OBJECTS=1 git -C "$SRC_REPO" -c core.hooksPath=/dev/null -c core.fsmonitor=false "$@"; }
# The ref is resolved to one commit, once: every tool comes from that commit,
# and each must be a regular file there (a directory or link is refused).
# The default is looked up exactly (show-ref --verify: refs/heads/main itself,
# never a tag that git's revision lookup might also find); an explicit
# --from-ref is the operator's revision.
if [ "$REF_GIVEN" = true ]; then
  SRC_COMMIT="$(srcgit rev-parse --verify -q "$FROM_REF^{commit}")" || fail "$FROM_REF is not a commit in $SRC_REPO"
else
  _h="$(srcgit show-ref --verify --hash refs/heads/main 2>/dev/null)" || fail "$SRC_REPO has no branch refs/heads/main"
  SRC_COMMIT="$(srcgit rev-parse --verify -q "$_h^{commit}")" || fail "refs/heads/main is not a commit in $SRC_REPO"
fi
for t in $TOOLS; do
  _mode="$(srcgit ls-tree "$SRC_COMMIT" -- "${t#*=}" | awk '{print $1 " " $2}')"
  case "$_mode" in
    "100644 blob"|"100755 blob") ;;
    "") fail "$FROM_REF has no ${t#*=} in $SRC_REPO" ;;
    *) fail "$FROM_REF:${t#*=} is not a regular file" ;;
  esac
done

if [ "$DRY" = true ]; then
  for t in $TOOLS; do echo "would install ${t%%=*} from $FROM_REF:${t#*=} to $TRUSTED/bin"; done
  if [ -n "$API_URL" ]; then echo "would write api-url $API_URL to $TRUSTED"; else echo "api-url not written: --base-url is not a loopback http://host:port"; fi
  while IFS= read -r n; do echo "would write @lib/arb/$n (private) via PUT $FILES_URL/arb/$n?scope=private"; done < "$TMP/files"
  echo "dry run: $(wc -l < "$TMP/files" | tr -d ' ') file(s), nothing sent"
  exit 0
fi

command -v curl >/dev/null 2>&1 || fail "curl not found"

# The trusted tools, from the ref (never the working tree), each replaced
# atomically.
mkdir -p "$TRUSTED/bin" || fail "cannot create $TRUSTED/bin"
chmod 700 "$TRUSTED" 2>/dev/null || true
for t in $TOOLS; do
  srcgit cat-file blob "$SRC_COMMIT:${t#*=}" > "$TRUSTED/bin/.${t%%=*}.tmp.$$" || fail "cannot read $FROM_REF:${t#*=}"
  chmod 755 "$TRUSTED/bin/.${t%%=*}.tmp.$$"
  mv -fT "$TRUSTED/bin/.${t%%=*}.tmp.$$" "$TRUSTED/bin/${t%%=*}" || fail "cannot install $TRUSTED/bin/${t%%=*}"
  echo "installed ${t%%=*} from $FROM_REF:${t#*=} into $TRUSTED/bin"
done

# Headers live in a private file so a token never reaches argv.
umask 077
{
  printf 'Content-Type: application/octet-stream\n'
  printf 'Accept: application/json\n'
  if [ -n "${ARBITRON_TOKEN:-}" ]; then printf 'Authorization: Bearer %s\n' "$ARBITRON_TOKEN"; fi
} > "$TMP/headers"

# put <file>: PUT the raw bytes of $LIB_DIR/<file> to the private @lib as
# arb/<file>; sets CODE, writes $TMP/resp. curl never reads a curlrc (-q),
# never follows a redirect, and every request is bounded (--max-time 60). For
# an install that records api-url, it also uses no proxy and http only, so the
# uploads reach the very loopback server whose address is recorded.
NOPROXY=""; PROTO="=http,https"
if [ -n "$API_URL" ]; then NOPROXY="*"; PROTO="=http"; fi
put() {
  CODE="$(curl -q -s ${NOPROXY:+--noproxy} ${NOPROXY:+"$NOPROXY"} --proto "$PROTO" --max-redirs 0 --max-time 60 -X PUT -H "@$TMP/headers" \
    -o "$TMP/resp" -w '%{http_code}' --data-binary "@$LIB_DIR/$1" "$FILES_URL/arb/$1?scope=private")" || CODE=000
}

n_ok=0
while IFS= read -r n; do
  : > "$TMP/resp"
  put "$n"
  if [ "$CODE" != 200 ] || ! jq -e --arg p "arb/$n" '
        type == "object" and .status == "written"
        and ((has("scope") | not) or .scope == "private")
        and ((has("path") | not) or .path == $p)' "$TMP/resp" >/dev/null 2>&1; then
    msg="$(jq -r '(.error | if type == "object" then .message else . end) // empty' "$TMP/resp" 2>/dev/null | head -c 300)"
    fail "write of arb/$n failed: HTTP $CODE${msg:+: $msg}"
  fi
  echo "wrote @lib/arb/$n (private)"
  n_ok=$((n_ok + 1))
done < "$TMP/files"

echo "installed $n_ok file(s) into the private @lib/arb/ at $BASE_URL"

# The API address last: only a server the library reached is ever recorded.
if [ -n "$API_URL" ]; then
  printf '%s\n' "$API_URL" > "$TRUSTED/.api-url.tmp.$$" || fail "cannot write $TRUSTED/api-url"
  mv -fT "$TRUSTED/.api-url.tmp.$$" "$TRUSTED/api-url" || { rm -f "$TRUSTED/.api-url.tmp.$$"; fail "cannot write $TRUSTED/api-url"; }
  echo "recorded api-url $API_URL in $TRUSTED"
else
  echo "api-url not written: --base-url is not a loopback http://host:port"
fi
