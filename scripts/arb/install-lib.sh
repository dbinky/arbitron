#!/bin/sh
# install-lib.sh: installs scripts/arb/lib/* into the run owner's PRIVATE
# library as @lib/arb/<file>, on the Arbitron server at --base-url.
#
#   install-lib.sh --base-url <http(s)://host[:port]> [--dry-run] [--lib-dir <dir>]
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
# Exit 0: every file written (or listed). Exit 1: curl missing, the server
# refused, or a write failed (it stops at the first failure). Exit 2: usage.
set -eu

die() { echo "install-lib: $*" >&2; exit 2; }
fail() { echo "install-lib: $*" >&2; exit 1; }

BASE_URL=""
DRY=false
LIB_DIR="$(cd "$(dirname "$0")" && pwd)/lib"
while [ $# -gt 0 ]; do
  case "$1" in
    --base-url) [ $# -ge 2 ] || die "--base-url needs a URL"; BASE_URL="$2"; shift ;;
    --dry-run) DRY=true ;;
    --lib-dir) [ $# -ge 2 ] || die "--lib-dir needs a directory"; LIB_DIR="$2"; shift ;;
    *) die "unknown argument: $1 (usage: install-lib.sh --base-url URL [--dry-run])" ;;
  esac
  shift
done

[ -n "$BASE_URL" ] || die "--base-url is required"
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

if [ "$DRY" = true ]; then
  while IFS= read -r n; do echo "would write @lib/arb/$n (private) to $URL"; done < "$TMP/files"
  echo "dry run: $(wc -l < "$TMP/files" | tr -d ' ') file(s), nothing sent"
  exit 0
fi

command -v curl >/dev/null 2>&1 || fail "curl not found"

# Headers live in a private file so a token never reaches argv.
umask 077
{
  printf 'Content-Type: application/json\n'
  printf 'Accept: application/json, text/event-stream\n'
  if [ -n "${ARBITRON_TOKEN:-}" ]; then printf 'Authorization: Bearer %s\n' "$ARBITRON_TOKEN"; fi
} > "$TMP/headers"

SESSION=""
# post <body-file>: POST to the MCP endpoint; sets CODE, writes $TMP/resp.
post() {
  if [ -n "$SESSION" ]; then
    CODE="$(curl -s --max-time 60 -X POST -H "@$TMP/headers" -H "Mcp-Session-Id: $SESSION" \
      -D "$TMP/resp.headers" -o "$TMP/resp" -w '%{http_code}' --data-binary "@$1" "$URL")" || CODE=000
  else
    CODE="$(curl -s --max-time 60 -X POST -H "@$TMP/headers" \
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
