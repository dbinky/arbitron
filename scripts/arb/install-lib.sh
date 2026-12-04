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
# The REST file routes (/api/v1/workflows/{name}/files/...) do not serve
# @lib: they treat "@lib" as a plain, missing workflow name. Library files are
# written through the MCP endpoint (<base-url>/mcp, Streamable HTTP) with the
# workflow_write_file tool: name "@lib", path "arb/<file>", scope "private".
# The scope is always sent explicitly as private; this script never writes the
# shared library (that is admin-only, audited, and reaches prod only through
# promotion).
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
URL="$BASE_URL/mcp"

[ -d "$LIB_DIR" ] || die "lib dir not found: $LIB_DIR"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT HUP INT TERM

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
  while IFS= read -r n; do echo "would write @lib/arb/$n (private) to $URL"; done < "$TMP/files"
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
  printf 'Content-Type: application/json\n'
  printf 'Accept: application/json, text/event-stream\n'
  if [ -n "${ARBITRON_TOKEN:-}" ]; then printf 'Authorization: Bearer %s\n' "$ARBITRON_TOKEN"; fi
} > "$TMP/headers"

SESSION=""
# post <body-file>: POST to the MCP endpoint; sets CODE, writes $TMP/resp.
# curl never reads a curlrc (-q) or follows a redirect. For an install that
# records api-url, it also uses no proxy and http only, so the uploads reach
# the very loopback server whose address is recorded.
NOPROXY=""; PROTO="=http,https"
if [ -n "$API_URL" ]; then NOPROXY="*"; PROTO="=http"; fi
post() {
  if [ -n "$SESSION" ]; then
    CODE="$(curl -q -s ${NOPROXY:+--noproxy} ${NOPROXY:+"$NOPROXY"} --proto "$PROTO" --max-redirs 0 --max-time 60 -X POST -H "@$TMP/headers" -H "Mcp-Session-Id: $SESSION" \
      -D "$TMP/resp.headers" -o "$TMP/resp" -w '%{http_code}' --data-binary "@$1" "$URL")" || CODE=000
  else
    CODE="$(curl -q -s ${NOPROXY:+--noproxy} ${NOPROXY:+"$NOPROXY"} --proto "$PROTO" --max-redirs 0 --max-time 60 -X POST -H "@$TMP/headers" \
      -D "$TMP/resp.headers" -o "$TMP/resp" -w '%{http_code}' --data-binary "@$1" "$URL")" || CODE=000
  fi
}

# reply: the JSON-RPC response in $TMP/resp, plain JSON or an event stream.
reply() {
  if jq -e 'type == "object"' "$TMP/resp" >/dev/null 2>&1; then
    jq -c . "$TMP/resp"
  else
    sed -n 's/^data: \{0,1\}//p' "$TMP/resp" | jq -c 'select(type == "object" and has("id"))' 2>/dev/null | tail -n 1
  fi
}

jq -nc '{jsonrpc: "2.0", id: 1, method: "initialize",
         params: {protocolVersion: "2025-03-26", capabilities: {},
                  clientInfo: {name: "arb-install-lib", version: "1"}}}' > "$TMP/req"
post "$TMP/req"
[ "$CODE" = 200 ] || fail "initialize failed: HTTP $CODE from $URL"
reply | jq -e '.result' >/dev/null 2>&1 || fail "initialize returned no result"
SESSION="$(tr -d '\r' < "$TMP/resp.headers" | awk 'tolower($1) == "mcp-session-id:" { print $2 }' | tail -n 1)"
[ -n "$SESSION" ] || fail "the server returned no Mcp-Session-Id"

jq -nc '{jsonrpc: "2.0", method: "notifications/initialized"}' > "$TMP/req"
post "$TMP/req"
case "$CODE" in 200|202|204) ;; *) fail "notifications/initialized failed: HTTP $CODE" ;; esac

id=2
n_ok=0
while IFS= read -r n; do
  jq -nc --argjson id "$id" --arg p "arb/$n" --rawfile c "$LIB_DIR/$n" \
    '{jsonrpc: "2.0", id: $id, method: "tools/call",
      params: {name: "workflow_write_file",
               arguments: {name: "@lib", path: $p, content: $c, scope: "private"}}}' > "$TMP/req"
  post "$TMP/req"
  [ "$CODE" = 200 ] || fail "write of arb/$n failed: HTTP $CODE"
  R="$(reply)"
  if ! printf '%s' "$R" | jq -e --arg p "arb/$n" '
        (.result.isError // false) == false
        and ((.result.content[0].text // "") | (try fromjson catch {}) | .scope == "private" and .path == $p)' \
        >/dev/null 2>&1; then
    msg="$(printf '%s' "$R" | jq -r '.error.message // .result.content[0].text // "no result"' 2>/dev/null | head -c 300)"
    fail "write of arb/$n failed: $msg"
  fi
  echo "wrote @lib/arb/$n (private)"
  n_ok=$((n_ok + 1))
  id=$((id + 1))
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
